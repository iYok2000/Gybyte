// Package quota guards LINE Reply API usage per LINE OA per month.
//
// From 1 Feb 2027 each LINE OA in Thailand gets 25,000 free Reply API messages a month
// (no rollover). LINE has not published how a reply inside a group is counted, so the cost
// of one reply is messages x multiplier, where the multiplier comes from
// villages.reply_group_multiplier or REPLY_GROUP_MULTIPLIER (default 1). Group replies stop
// automatically (degrade mode) once usage would pass limit x threshold (default 0.80).
package quota

import (
	"context"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

type Guard struct {
	db  *pgxpool.Pool
	cfg *config.Config
	now func() time.Time
}

func NewGuard(db *pgxpool.Pool, cfg *config.Config) *Guard {
	return &Guard{db: db, cfg: cfg, now: time.Now}
}

// Reservation is returned by Reserve; pass it to Refund when the reply was not delivered.
type Reservation struct {
	ChannelID string
	Period    time.Time
	Units     int
}

// Reserve atomically books the cost of one reply. ok=false means degrade mode: the caller
// must not send the reply.
func (g *Guard) Reserve(ctx context.Context, v *tenant.Village, channelRowID string, messages int) (Reservation, bool, error) {
	period := tenant.MonthStart(g.now(), g.cfg.QuotaTimezone)
	units := messages * v.Multiplier
	res := Reservation{ChannelID: channelRowID, Period: period, Units: units}

	if _, err := g.db.Exec(ctx, `
		INSERT INTO quota_usages (village_id, line_channel_id, period, units_limit)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (line_channel_id, period) DO NOTHING`,
		v.ID, channelRowID, period, g.cfg.ReplyMonthlyLimit); err != nil {
		return res, false, err
	}

	ceiling := int(math.Floor(float64(g.cfg.ReplyMonthlyLimit) * v.DegradeAt))
	tag, err := g.db.Exec(ctx, `
		UPDATE quota_usages
		SET units_used = units_used + $3, reply_count = reply_count + 1
		WHERE line_channel_id = $1 AND period = $2 AND units_used + $3 <= $4`,
		channelRowID, period, units, ceiling)
	if err != nil {
		return res, false, err
	}
	if tag.RowsAffected() == 1 {
		return res, true, nil
	}
	_, err = g.db.Exec(ctx, `
		UPDATE quota_usages
		SET skipped_count = skipped_count + 1, degraded_at = COALESCE(degraded_at, now())
		WHERE line_channel_id = $1 AND period = $2`, channelRowID, period)
	return res, false, err
}

// Refund returns units for a reply LINE rejected (e.g. expired reply token). It is not used
// for timeouts, because the message may have been delivered.
func (g *Guard) Refund(ctx context.Context, r Reservation) error {
	_, err := g.db.Exec(ctx, `
		UPDATE quota_usages
		SET units_used = GREATEST(units_used - $3, 0), reply_count = GREATEST(reply_count - 1, 0)
		WHERE line_channel_id = $1 AND period = $2`, r.ChannelID, r.Period, r.Units)
	return err
}

// Usage is the current month's counters for the dashboard.
type Usage struct {
	Period     time.Time  `json:"period"`
	UnitsUsed  int        `json:"units_used"`
	UnitsLimit int        `json:"units_limit"`
	Ceiling    int        `json:"degrade_ceiling"`
	ReplyCount int        `json:"reply_count"`
	Skipped    int        `json:"skipped_count"`
	Degraded   bool       `json:"degraded"`
	DegradedAt *time.Time `json:"first_degraded_at"` // first reply skipped this month
	Multiplier int        `json:"multiplier"`
	DegradeAt  float64    `json:"degrade_threshold"`
}

func (g *Guard) Usage(ctx context.Context, v *tenant.Village) (Usage, error) {
	period := tenant.MonthStart(g.now(), g.cfg.QuotaTimezone)
	u := Usage{Period: period, UnitsLimit: g.cfg.ReplyMonthlyLimit, Multiplier: v.Multiplier, DegradeAt: v.DegradeAt}
	u.Ceiling = int(math.Floor(float64(u.UnitsLimit) * v.DegradeAt))
	var degradedAt *time.Time
	err := g.db.QueryRow(ctx, `
		SELECT q.units_used, q.units_limit, q.reply_count, q.skipped_count, q.degraded_at
		FROM quota_usages q JOIN line_channels c ON c.id = q.line_channel_id
		WHERE c.village_id = $1 AND q.period = $2`, v.ID, period).
		Scan(&u.UnitsUsed, &u.UnitsLimit, &u.ReplyCount, &u.Skipped, &degradedAt)
	if err != nil && !dbx.IsNoRows(err) {
		return u, err
	}
	u.Ceiling = int(math.Floor(float64(u.UnitsLimit) * v.DegradeAt))
	// Degraded = the next one-message reply would be refused.
	u.Degraded = u.UnitsUsed+v.Multiplier > u.Ceiling
	u.DegradedAt = degradedAt
	return u, nil
}
