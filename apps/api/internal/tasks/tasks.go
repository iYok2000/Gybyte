// Package tasks defines the async jobs the webhook enqueues and the worker runs (asynq on Redis).
//
// Reply tokens travel only inside these payloads, together with the LINE event timestamp,
// so the worker can check their age before use. They are never written to PostgreSQL, and a
// retried slip-verification job always has its reply token removed.
package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/hibiken/asynq"
)

const (
	TypeImage = "line:image" // slip pipeline: download -> QR -> dedupe -> EasySlip -> schedule match
	TypeText  = "line:text"  // house numbers typed in a group
	TypeMatch = "slip:match" // end of the grace window: decide the house, ask if unknown
	TypeJoin  = "line:join"  // bot added to a group: register group, post PDPA notice
	TypeLeave = "line:leave" // bot removed from a group

	Queue = "line"
)

// Event carries the common fields of a LINE event.
type Event struct {
	WebhookEventID string `json:"webhook_event_id"`
	VillageID      string `json:"village_id"`
	ChannelRowID   string `json:"channel_row_id"`
	GroupRowID     string `json:"group_row_id,omitempty"`
	GroupID        string `json:"group_id"`
	UserID         string `json:"user_id,omitempty"`
	MessageID      string `json:"message_id,omitempty"`
	QuoteToken     string `json:"quote_token,omitempty"`
	ReplyToken     string `json:"reply_token,omitempty"`
	EventTimeMs    int64  `json:"event_time_ms"`
}

func (e Event) Time() time.Time { return time.UnixMilli(e.EventTimeMs) }

type Image struct {
	Event
	Attempt int `json:"attempt"` // bank-pending retries
	// QR payload, set only on bank-pending retries so the image is not downloaded again.
	Payload string `json:"payload,omitempty"`
}

type Text struct {
	Event
	Candidates      []string `json:"candidates"`
	QuotedMessageID string   `json:"quoted_message_id,omitempty"`
}

type Match struct {
	SlipID       string `json:"slip_id"`
	VillageID    string `json:"village_id"`
	ReplyToken   string `json:"reply_token,omitempty"`
	QuoteToken   string `json:"quote_token,omitempty"`
	EventTimeMs  int64  `json:"event_time_ms"`
	ChannelRowID string `json:"channel_row_id"`
}

type Enqueuer struct {
	client *asynq.Client
}

func NewEnqueuer(c *asynq.Client) *Enqueuer { return &Enqueuer{client: c} }

// Enqueue submits a task. The task id makes enqueueing idempotent; a conflict means the
// job already exists and is treated as success.
func (e *Enqueuer) Enqueue(ctx context.Context, typ, id string, payload any, opts ...asynq.Option) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	opts = append([]asynq.Option{asynq.TaskID(id), asynq.Queue(Queue), asynq.MaxRetry(5), asynq.Retention(24 * time.Hour)}, opts...)
	_, err = e.client.EnqueueContext(ctx, asynq.NewTask(typ, b), opts...)
	if errors.Is(err, asynq.ErrTaskIDConflict) || errors.Is(err, asynq.ErrDuplicateTask) {
		return nil
	}
	return err
}
