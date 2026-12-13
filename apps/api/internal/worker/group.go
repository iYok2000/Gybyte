package worker

import (
	"context"

	"github.com/hibiken/asynq"

	"github.com/iYok2000/gybyte/apps/api/internal/audit"
	"github.com/iYok2000/gybyte/apps/api/internal/tasks"
)

// handleJoin registers the group for the channel's village and posts the PDPA notice once.
// MVP v1 has one LINE OA per village, so a group the OA joins belongs to that village.
func (p *Processor) handleJoin(ctx context.Context, t *asynq.Task) error {
	in, err := decode[tasks.Event](t)
	if err != nil {
		return err
	}
	v, ch, err := p.load(ctx, in.VillageID, in.ChannelRowID)
	if err != nil {
		return err
	}
	var groupRowID string
	var noticeSent bool
	if err := p.DB.QueryRow(ctx, `
		INSERT INTO line_groups (village_id, line_channel_id, group_id, status, joined_at)
		VALUES ($1, $2, $3, 'active', now())
		ON CONFLICT (line_channel_id, group_id) DO UPDATE
		SET status = 'active', joined_at = now(), left_at = NULL
		RETURNING id, notice_sent_at IS NOT NULL`, v.ID, ch.ID, in.GroupID).Scan(&groupRowID, &noticeSent); err != nil {
		return err
	}
	_ = audit.Log(ctx, p.DB, audit.Entry{
		OrganizationID: v.OrganizationID, VillageID: &v.ID, Action: "line_group.joined",
		EntityType: "line_group", EntityID: groupRowID,
	})
	p.markEvent(ctx, in.WebhookEventID, "processed", "")
	if !noticeSent && p.reply(ctx, v, ch, in.ReplyToken, in.Time(), v.BotNotice, "") != "" {
		_, err = p.DB.Exec(ctx, `UPDATE line_groups SET notice_sent_at = now() WHERE id = $1`, groupRowID)
	}
	return err
}

func (p *Processor) handleLeave(ctx context.Context, t *asynq.Task) error {
	in, err := decode[tasks.Event](t)
	if err != nil {
		return err
	}
	_, err = p.DB.Exec(ctx, `UPDATE line_groups SET status = 'left', left_at = now()
		WHERE line_channel_id = $1 AND group_id = $2`, in.ChannelRowID, in.GroupID)
	if err == nil {
		p.markEvent(ctx, in.WebhookEventID, "processed", "")
	}
	return err
}
