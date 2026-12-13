// Package webhook implements the single shared LINE webhook endpoint
// POST /api/v1/webhooks/line for every village's LINE OA.
//
// Order of work, all before responding 200 OK:
//  1. read the raw body (size-limited)
//  2. read only "destination" and load that channel (bot user id -> village)
//  3. verify x-line-signature with that channel's secret over the raw body
//  4. per event: insert webhook_event_id (UNIQUE) to drop LINE redeliveries, then enqueue
//
// Slow work (content download, QR scan, EasySlip, replies) happens in the worker.
package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iYok2000/gybyte/apps/api/internal/line"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

type Handler struct {
	db       *pgxpool.Pool
	tenants  *tenant.Repo
	queue    *tasks.Enqueuer
	contexts *matching.ContextStore
	log      *slog.Logger
	maxBody  int64
}

func NewHandler(db *pgxpool.Pool, tenants *tenant.Repo, q *tasks.Enqueuer, cs *matching.ContextStore, log *slog.Logger, maxBody int64) *Handler {
	return &Handler{db: db, tenants: tenants, queue: q, contexts: cs, log: log, maxBody: maxBody}
}

func (h *Handler) Handle(c *gin.Context) {
	ctx := c.Request.Context()
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, h.maxBody+1))
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if int64(len(body)) > h.maxBody {
		c.AbortWithStatus(http.StatusRequestEntityTooLarge)
		return
	}

	var head struct {
		Destination string `json:"destination"`
	}
	if err := json.Unmarshal(body, &head); err != nil || head.Destination == "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	ch, err := h.tenants.ChannelByBotUserID(ctx, head.Destination)
	if errors.Is(err, tenant.ErrNotFound) {
		h.log.Warn("webhook: unknown destination", "destination", head.Destination)
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if err != nil {
		h.log.Error("webhook: load channel", "err", err)
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	if !line.VerifySignature(ch.Secret, body, c.GetHeader("x-line-signature")) {
		h.log.Warn("webhook: bad signature", "channel", ch.ID)
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	if !ch.Active {
		c.Status(http.StatusOK)
		return
	}

	var env line.Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	for _, ev := range env.Events {
		if err := h.handleEvent(ctx, ch, ev); err != nil {
			h.log.Error("webhook: event", "err", err, "webhook_event_id", ev.WebhookEventID)
			// 500 makes LINE redeliver (when redelivery is enabled). Events already
			// recorded are deduplicated on the next attempt.
			c.AbortWithStatus(http.StatusInternalServerError)
			return
		}
	}
	c.Status(http.StatusOK)
}

type outcome struct {
	status string // queued | ignored
	reason string
}

func (h *Handler) handleEvent(ctx context.Context, ch *tenant.Channel, ev line.Event) error {
	if ev.WebhookEventID == "" || ev.Mode == "standby" {
		return nil
	}
	inserted, err := h.record(ctx, ch, ev)
	if err != nil {
		return err
	}
	if !inserted {
		return nil // redelivery of an event we already accepted
	}

	out, err := h.route(ctx, ch, ev)
	if err != nil {
		// Roll back the dedupe row so a redelivery can be processed.
		_, _ = h.db.Exec(context.WithoutCancel(ctx), `DELETE FROM webhook_events WHERE webhook_event_id = $1`, ev.WebhookEventID)
		return err
	}
	if out.status == "ignored" {
		_, err = h.db.Exec(ctx, `UPDATE webhook_events SET status = 'ignored', status_reason = $2, processed_at = now()
			WHERE webhook_event_id = $1`, ev.WebhookEventID, out.reason)
	}
	return err
}

func (h *Handler) record(ctx context.Context, ch *tenant.Channel, ev line.Event) (bool, error) {
	var msgType, msgID *string
	if ev.Message != nil {
		msgType, msgID = &ev.Message.Type, &ev.Message.ID
	}
	tag, err := h.db.Exec(ctx, `
		INSERT INTO webhook_events (village_id, line_channel_id, webhook_event_id, event_type, message_type,
		                            source_type, source_group_id, line_user_id, message_id, event_timestamp, is_redelivery)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), NULLIF($8, ''), $9, $10, $11)
		ON CONFLICT (webhook_event_id) DO NOTHING`,
		ch.VillageID, ch.ID, ev.WebhookEventID, ev.Type, msgType, ev.Source.Type, ev.Source.GroupID,
		ev.Source.UserID, msgID, ev.Time(), ev.DeliveryContext.IsRedelivery)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (h *Handler) route(ctx context.Context, ch *tenant.Channel, ev line.Event) (outcome, error) {
	if ev.Source.Type != line.SourceGroup || ev.Source.GroupID == "" {
		return outcome{"ignored", "not_a_group"}, nil
	}
	base := tasks.Event{
		WebhookEventID: ev.WebhookEventID,
		VillageID:      ch.VillageID,
		ChannelRowID:   ch.ID,
		GroupID:        ev.Source.GroupID,
		UserID:         ev.Source.UserID,
		ReplyToken:     ev.ReplyToken,
		EventTimeMs:    ev.Timestamp,
	}

	switch ev.Type {
	case line.EventJoin:
		return outcome{"queued", ""}, h.queue.Enqueue(ctx, tasks.TypeJoin, ev.WebhookEventID, base)
	case line.EventLeave:
		base.ReplyToken = ""
		return outcome{"queued", ""}, h.queue.Enqueue(ctx, tasks.TypeLeave, ev.WebhookEventID, base)
	case line.EventMessage, line.EventMessageEdited:
	default:
		return outcome{"ignored", "event_type"}, nil
	}
	if ev.Message == nil {
		return outcome{"ignored", "no_message"}, nil
	}

	groupRowID, err := h.tenants.ActiveGroup(ctx, ch.ID, ev.Source.GroupID)
	if errors.Is(err, tenant.ErrNotFound) {
		return outcome{"ignored", "group_not_registered"}, nil
	}
	if err != nil {
		return outcome{}, err
	}
	base.GroupRowID = groupRowID
	base.MessageID = ev.Message.ID
	base.QuoteToken = ev.Message.QuoteToken

	switch ev.Message.Type {
	case line.MessageImage:
		if ev.Type == line.EventMessageEdited {
			return outcome{"ignored", "edited_image"}, nil
		}
		if ev.Message.ContentProvider != nil && ev.Message.ContentProvider.Type != "line" {
			return outcome{"ignored", "external_content"}, nil
		}
		return outcome{"queued", ""}, h.queue.Enqueue(ctx, tasks.TypeImage, ev.WebhookEventID, tasks.Image{Event: base})

	case line.MessageText:
		// The text is reduced to house-number candidates right here and then dropped.
		cands := matching.ExtractCandidates(ev.Message.Text)
		if len(cands) == 0 {
			return outcome{"ignored", "irrelevant_text"}, nil
		}
		if base.UserID != "" {
			if err := h.contexts.Record(ctx, ch.VillageID, ev.Source.GroupID, base.UserID, matching.TextContext{
				MessageID: ev.Message.ID, At: ev.Time(), Candidates: cands, QuotedMessageID: ev.Message.QuotedMessageID,
			}); err != nil {
				return outcome{}, err
			}
		}
		return outcome{"queued", ""}, h.queue.Enqueue(ctx, tasks.TypeText, ev.WebhookEventID, tasks.Text{
			Event: base, Candidates: cands, QuotedMessageID: ev.Message.QuotedMessageID,
		}, asynq.Deadline(time.Now().Add(10*time.Minute)))
	}
	return outcome{"ignored", "message_type"}, nil
}
