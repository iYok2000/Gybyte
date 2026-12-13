// Package worker runs the async jobs enqueued by the webhook.
package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/line"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/quota"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/slip"
	"github.com/iYok2000/gybyte/apps/api/internal/storage"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

type Deps struct {
	DB        *pgxpool.Pool
	Cfg       *config.Config
	Tenants   *tenant.Repo
	Line      *line.Client
	Scanner   slip.QRScanner
	Verifier  slip.Verifier
	Store     storage.Store
	Quota     *quota.Guard
	Contexts  *matching.ContextStore
	Queue     *tasks.Enqueuer
	Cipher    *secure.Cipher
	Hasher    secure.Hasher
	Reconcile *reconcile.Service
	Log       *slog.Logger
}

type Processor struct {
	Deps
	now func() time.Time
}

func New(d Deps) *Processor { return &Processor{Deps: d, now: time.Now} }

func (p *Processor) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(tasks.TypeImage, p.handleImage)
	mux.HandleFunc(tasks.TypeText, p.handleText)
	mux.HandleFunc(tasks.TypeMatch, p.handleMatch)
	mux.HandleFunc(tasks.TypeJoin, p.handleJoin)
	mux.HandleFunc(tasks.TypeLeave, p.handleLeave)
}

func decode[T any](t *asynq.Task) (T, error) {
	var v T
	if err := json.Unmarshal(t.Payload(), &v); err != nil {
		return v, fmt.Errorf("%w: bad payload: %v", asynq.SkipRetry, err)
	}
	return v, nil
}

func (p *Processor) load(ctx context.Context, villageID, channelRowID string) (*tenant.Village, *tenant.Channel, error) {
	v, err := p.Tenants.Village(ctx, villageID)
	if err != nil {
		return nil, nil, err
	}
	ch, err := p.Tenants.ChannelByID(ctx, channelRowID)
	if err != nil {
		return nil, nil, err
	}
	return v, ch, nil
}

func (p *Processor) markEvent(ctx context.Context, webhookEventID, status, reason string) {
	if _, err := p.DB.Exec(ctx, `UPDATE webhook_events SET status = $2, status_reason = NULLIF($3, ''), processed_at = now()
		WHERE webhook_event_id = $1`, webhookEventID, status, reason); err != nil {
		p.Log.Error("mark webhook event", "err", err)
	}
}

// reply sends one text message with a reply token, but only when the token is younger than
// REPLY_MAX_TOKEN_AGE_SECONDS (50s) and the quota guard allows it. It never retries: a
// reply token is single-use. Returns the sent message id, or "" when nothing was sent.
func (p *Processor) reply(ctx context.Context, v *tenant.Village, ch *tenant.Channel, replyToken string,
	eventTime time.Time, text, quoteToken string) string {
	if replyToken == "" {
		return ""
	}
	if age := p.now().Sub(eventTime); age > p.Cfg.ReplyMaxTokenAge {
		p.Log.Info("reply skipped: token too old", "village", v.ID, "age", age.String())
		return ""
	}
	res, ok, err := p.Quota.Reserve(ctx, v, ch.ID, 1)
	if err != nil {
		p.Log.Error("quota reserve", "err", err)
		return ""
	}
	if !ok {
		p.Log.Warn("reply skipped: quota degrade mode", "village", v.ID)
		return ""
	}
	token, err := p.Line.AccessToken(ctx, ch.Credentials())
	if err != nil {
		p.Log.Error("line token", "err", err)
		_ = p.Quota.Refund(ctx, res)
		return ""
	}
	ids, err := p.Line.Reply(ctx, token, replyToken, line.Text(text, quoteToken))
	if err != nil {
		var ae *line.APIError
		if errors.As(err, &ae) {
			_ = p.Quota.Refund(ctx, res) // LINE rejected the request: nothing was sent
		}
		p.Log.Warn("line reply failed", "err", err)
		return ""
	}
	if len(ids) == 0 {
		return "sent"
	}
	return ids[0]
}
