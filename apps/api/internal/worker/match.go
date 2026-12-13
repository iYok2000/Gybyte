package worker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

// handleMatch runs at the end of the grace window (event time + MATCH_GRACE_SECONDS).
// If no house is found it asks in the group with the image's reply token, but only while
// that token is at most 50 seconds old; otherwise the slip waits as PENDING_HOUSE.
func (p *Processor) handleMatch(ctx context.Context, t *asynq.Task) error {
	in, err := decode[tasks.Match](t)
	if err != nil {
		return err
	}
	v, ch, err := p.load(ctx, in.VillageID, in.ChannelRowID)
	if err != nil {
		return err
	}

	var (
		ask    bool
		amount dbx.Satang
	)
	err = dbx.InTx(ctx, p.DB, func(tx pgx.Tx) error {
		sl, err := reconcile.Lock(ctx, tx, v.ID, in.SlipID)
		if err != nil {
			return err
		}
		if sl.MatchStatus != reconcile.StatusAwaitingText {
			return nil // a typed house number already resolved it
		}
		amount = sl.Amount
		d, textIDs, err := p.decide(ctx, tx, v, sl)
		if err != nil {
			return err
		}
		if d.Matched() {
			if _, err := p.Reconcile.Finalize(ctx, tx, v, sl, d.Houses, d.Layer, nil, nil, reconcile.LearnAll); err != nil {
				return err
			}
			if d.Layer == matching.LayerText {
				return p.Contexts.MarkUsed(ctx, v.ID, sl.LineGroupID, sl.LineUserID, textIDs...)
			}
			return nil
		}
		reason := "house_unknown"
		if d.Ambiguous {
			reason = "house_ambiguous"
		}
		ask = true
		return reconcile.SetStatus(ctx, tx, sl.ID, reconcile.StatusPendingHouse, reason)
	})
	if err != nil || !ask {
		return err
	}

	text := fmt.Sprintf("ได้รับสลิปยอด %s บาทแล้วครับ 🙏 รบกวนตอบกลับข้อความนี้ด้วยบ้านเลขที่ (เช่น 99/12) ภายใน %d นาทีครับ",
		amount.Baht(), int(p.Cfg.MatchFollowupWindow/time.Minute))
	if id := p.reply(ctx, v, ch, in.ReplyToken, time.UnixMilli(in.EventTimeMs), text, in.QuoteToken); id != "" {
		_, err = p.DB.Exec(ctx, `UPDATE slip_transactions SET asked_at = now(), ask_message_id = NULLIF($2, 'sent')
			WHERE id = $1`, in.SlipID, id)
	}
	return err
}

// decide gathers the three layers for a slip. It also returns the ids of the chat messages
// used by the text layer.
func (p *Processor) decide(ctx context.Context, tx dbx.Querier, v *tenant.Village, sl *reconcile.Slip) (matching.Decision, []string, error) {
	dir, err := matching.LoadDirectory(ctx, tx, v.ID)
	if err != nil {
		return matching.Decision{}, nil, err
	}
	var (
		in      matching.Inputs
		textIDs []string
	)
	if sl.LineUserID != "" && sl.LineGroupID != "" {
		texts, err := p.Contexts.Between(ctx, v.ID, sl.LineGroupID, sl.LineUserID,
			sl.EventTime.Add(-p.Cfg.MatchTextLookback), p.now())
		if err != nil {
			return matching.Decision{}, nil, err
		}
		var cands []string
		for _, tc := range texts {
			cands = append(cands, tc.Candidates...)
			textIDs = append(textIDs, tc.MessageID)
		}
		in.Text = dir.Resolve(cands)
		if in.LineUser, err = matching.LookupAliases(ctx, tx, v.ID, "line_user_id", sl.LineUserID); err != nil {
			return matching.Decision{}, nil, err
		}
	}
	if len(sl.SenderHash) > 0 {
		if in.SenderName, err = matching.LookupAliases(ctx, tx, v.ID, "sender_name", matching.HashKey(sl.SenderHash)); err != nil {
			return matching.Decision{}, nil, err
		}
	}
	return matching.Decide(in), textIDs, nil
}

func houseList(hs []matching.House) string {
	names := make([]string, len(hs))
	for i, h := range hs {
		names[i] = h.HouseNo
	}
	return strings.Join(names, ", ")
}
