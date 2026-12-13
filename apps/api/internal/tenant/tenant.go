// Package tenant loads per-village configuration and LINE channel credentials.
package tenant

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/line"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
)

var ErrNotFound = errors.New("tenant: not found")

const DefaultBotNotice = "สวัสดีครับ บอทนี้ช่วยนิติบุคคลบันทึกสลิปค่าส่วนกลาง " +
	"ระบบจะเก็บเฉพาะรูปสลิป ยอดเงิน และบ้านเลขที่ที่เกี่ยวข้อง ข้อความอื่นในกลุ่มจะไม่ถูกบันทึก " +
	"ส่งสลิปพร้อมพิมพ์บ้านเลขที่ได้ตามปกติครับ"

// Village is a village plus its effective settings (village override or platform default).
type Village struct {
	ID             string
	OrganizationID string
	Name           string
	Code           string
	Location       *time.Location
	Multiplier     int
	DegradeAt      float64
	Grace          time.Duration
	BotNotice      string
	Active         bool
}

type Channel struct {
	ID        string
	VillageID string
	ChannelID string
	BotUserID string
	Secret    string
	Active    bool
}

func (c Channel) Credentials() line.Credentials {
	return line.Credentials{ChannelID: c.ChannelID, ChannelSecret: c.Secret}
}

type Repo struct {
	db     *pgxpool.Pool
	cfg    *config.Config
	cipher *secure.Cipher
}

func NewRepo(db *pgxpool.Pool, cfg *config.Config, c *secure.Cipher) *Repo {
	return &Repo{db: db, cfg: cfg, cipher: c}
}

func (r *Repo) Village(ctx context.Context, id string) (*Village, error) {
	var (
		v         Village
		tz        string
		status    string
		mult      *int32
		threshold *float64
		grace     *int32
		notice    *string
	)
	err := r.db.QueryRow(ctx, `
		SELECT id, organization_id, name, code, timezone, status,
		       reply_group_multiplier, reply_degrade_threshold::float8, match_grace_seconds, bot_notice_text
		FROM villages WHERE id = $1`, id).
		Scan(&v.ID, &v.OrganizationID, &v.Name, &v.Code, &tz, &status, &mult, &threshold, &grace, &notice)
	if dbx.IsNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Active = status == "active"
	if v.Location, err = time.LoadLocation(tz); err != nil {
		v.Location = r.cfg.QuotaTimezone
	}
	v.Multiplier = r.cfg.ReplyGroupMultiplier
	if mult != nil {
		v.Multiplier = int(*mult)
	}
	v.DegradeAt = r.cfg.ReplyDegradeThreshold
	if threshold != nil {
		v.DegradeAt = *threshold
	}
	v.Grace = r.cfg.MatchGrace
	if grace != nil {
		v.Grace = time.Duration(*grace) * time.Second
	}
	if v.Grace >= r.cfg.ReplyMaxTokenAge {
		v.Grace = r.cfg.ReplyMaxTokenAge - 5*time.Second
	}
	v.BotNotice = DefaultBotNotice
	if notice != nil && *notice != "" {
		v.BotNotice = *notice
	}
	return &v, nil
}

func (r *Repo) ChannelByBotUserID(ctx context.Context, botUserID string) (*Channel, error) {
	return r.channel(ctx, `WHERE bot_user_id = $1`, botUserID)
}

func (r *Repo) ChannelByID(ctx context.Context, id string) (*Channel, error) {
	return r.channel(ctx, `WHERE id = $1`, id)
}

func (r *Repo) channel(ctx context.Context, where string, arg string) (*Channel, error) {
	var (
		c      Channel
		enc    []byte
		status string
	)
	err := r.db.QueryRow(ctx, `SELECT id, village_id, channel_id, bot_user_id, channel_secret_enc, status
		FROM line_channels `+where, arg).Scan(&c.ID, &c.VillageID, &c.ChannelID, &c.BotUserID, &enc, &status)
	if dbx.IsNoRows(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if c.Secret, err = r.cipher.DecryptString(enc); err != nil {
		return nil, err
	}
	c.Active = status == "active"
	return &c, nil
}

// Group returns the id of an active registered group, or ErrNotFound.
func (r *Repo) ActiveGroup(ctx context.Context, channelRowID, groupID string) (string, error) {
	var id string
	err := r.db.QueryRow(ctx, `SELECT id FROM line_groups
		WHERE line_channel_id = $1 AND group_id = $2 AND status = 'active'`, channelRowID, groupID).Scan(&id)
	if dbx.IsNoRows(err) {
		return "", ErrNotFound
	}
	return id, err
}

// MonthStart returns the first day of t's month in loc, as a date at UTC midnight
// (suitable for DATE columns).
func MonthStart(t time.Time, loc *time.Location) time.Time {
	lt := t.In(loc)
	return time.Date(lt.Year(), lt.Month(), 1, 0, 0, 0, 0, time.UTC)
}
