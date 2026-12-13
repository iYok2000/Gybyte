// Package audit writes audit_logs rows for admin actions and notable system decisions.
package audit

import (
	"context"
	"encoding/json"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
)

type Entry struct {
	OrganizationID string
	VillageID      *string
	ActorUserID    *string // nil = system
	Action         string
	EntityType     string
	EntityID       string
	Metadata       map[string]any
	IP             string
}

func Log(ctx context.Context, q dbx.Querier, e Entry) error {
	actorType := "system"
	if e.ActorUserID != nil {
		actorType = "user"
	}
	meta := []byte("{}")
	if e.Metadata != nil {
		b, err := json.Marshal(e.Metadata)
		if err != nil {
			return err
		}
		meta = b
	}
	_, err := q.Exec(ctx, `
		INSERT INTO audit_logs (organization_id, village_id, actor_type, actor_user_id, action, entity_type, entity_id, metadata, ip)
		VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7, ''), $8, NULLIF($9, '')::inet)`,
		e.OrganizationID, e.VillageID, actorType, e.ActorUserID, e.Action, e.EntityType, e.EntityID, meta, e.IP)
	return err
}

func Ptr(s string) *string { return &s }
