package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/reconcile"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
)

// handleText resolves house numbers typed in a group. It completes:
//   - slips of the same user still inside the grace window (AWAITING_TEXT) -> silent
//   - slips of the same user waiting as PENDING_HOUSE within MATCH_FOLLOWUP_WINDOW_SECONDS
//   - any slip whose image or bot question the message quotes (quotedMessageId), even from
//     another member (e.g. one family member sends the slip, another types the house)
//
// When the bot had asked for the house number, it confirms with this text's reply token.
func (p *Processor) handleText(ctx context.Context, t *asynq.Task) error {
	in, err := decode[tasks.Text](t)
	if err != nil {
		return err
	}
	v, ch, err := p.load(ctx, in.VillageID, in.ChannelRowID)
	if err != nil {
		return err
	}
	dir, err := matching.LoadDirectory(ctx, p.DB, v.ID)
	if err != nil {
		return err
	}
	res := dir.Resolve(in.Candidates)
	if res.Ambiguous || len(res.Houses) == 0 {
		p.markEvent(ctx, in.WebhookEventID, "ignored", "no_house")
		return nil
	}

	ids, err := p.openSlipsFor(ctx, in)
	if err != nil {
		return err
	}
	var confirmed, review []string
	for _, id := range ids {
		var asked bool
		var r reconcile.Result
		var amount dbx.Satang
		err := dbx.InTx(ctx, p.DB, func(tx pgx.Tx) error {
			sl, err := reconcile.Lock(ctx, tx, v.ID, id)
			if err != nil {
				return err
			}
			if sl.MatchStatus != reconcile.StatusAwaitingText && sl.MatchStatus != reconcile.StatusPendingHouse {
				return reconcile.ErrNotOpen
			}
			asked, amount = sl.AskedAt != nil, sl.Amount
			r, err = p.Reconcile.Finalize(ctx, tx, v, sl, res.Houses, matching.LayerText, nil, nil, reconcile.LearnAll)
			return err
		})
		if errors.Is(err, reconcile.ErrNotOpen) {
			continue
		}
		if err != nil {
			return err
		}
		if in.UserID != "" {
			if err := p.Contexts.MarkUsed(ctx, v.ID, in.GroupID, in.UserID, in.MessageID); err != nil {
				return err
			}
		}
		if !asked {
			continue
		}
		if r.Status == reconcile.StatusMatched {
			confirmed = append(confirmed, fmt.Sprintf("%s บาท (บ้านเลขที่ %s)", amount.Baht(), houseList(r.Houses)))
		} else {
			review = append(review, amount.Baht())
		}
	}
	p.markEvent(ctx, in.WebhookEventID, "processed", "")

	var msg string
	switch {
	case len(confirmed) > 0:
		msg = "✅ บันทึกยอด " + strings.Join(confirmed, ", ") + " เรียบร้อยครับ"
	case len(review) > 0:
		msg = "รับทราบครับ ยอด " + strings.Join(review, ", ") + " บาท ไม่ตรงกับยอดค้างของบ้านที่แจ้ง แอดมินนิติบุคคลจะตรวจสอบให้ครับ"
	default:
		return nil
	}
	p.reply(ctx, v, ch, in.ReplyToken, in.Time(), msg, in.QuoteToken)
	return nil
}

func (p *Processor) openSlipsFor(ctx context.Context, in tasks.Text) ([]string, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if in.QuotedMessageID != "" {
		rows, err = p.DB.Query(ctx, `
			SELECT id FROM slip_transactions
			WHERE village_id = $1 AND (line_message_id = $2 OR ask_message_id = $2)
			  AND match_status IN ('AWAITING_TEXT', 'PENDING_HOUSE')`, in.VillageID, in.QuotedMessageID)
	} else {
		if in.UserID == "" || in.GroupRowID == "" {
			return nil, nil
		}
		rows, err = p.DB.Query(ctx, `
			SELECT id FROM slip_transactions
			WHERE village_id = $1 AND line_group_id = $2 AND line_user_id = $3
			  AND match_status IN ('AWAITING_TEXT', 'PENDING_HOUSE')
			  AND event_timestamp BETWEEN $4 AND $5
			ORDER BY event_timestamp`,
			in.VillageID, in.GroupRowID, in.UserID, in.Time().Add(-p.Cfg.MatchFollowupWindow), in.Time().Add(p.Cfg.MatchTextLookback))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
