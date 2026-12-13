// Package reconcile owns slip_transactions state changes. Both the worker (automatic
// matching) and the dashboard (Yellow Queue) finalize slips through Finalize, so the
// allocation and alias-learning rules live in one place.
//
// match_status state machine:
//
//	AWAITING_VERIFY --verified--> AWAITING_TEXT --(text | grace end + alias)--> MATCHED
//	      |                            |                                        ^
//	      |                            +--(no house / ambiguous)--> PENDING_HOUSE --(text | admin)
//	      |                            +--(split amount mismatch)--> NEEDS_REVIEW --(admin)
//	      +--(duplicate | fake | wrong account)--> REJECTED
//	      +--(bank pending too long | provider error)--> NEEDS_REVIEW
package reconcile

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iYok2000/gybyte/apps/api/internal/config"
	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
	"github.com/iYok2000/gybyte/apps/api/internal/ledger"
	"github.com/iYok2000/gybyte/apps/api/internal/matching"
	"github.com/iYok2000/gybyte/apps/api/internal/secure"
	"github.com/iYok2000/gybyte/apps/api/internal/tenant"
)

const (
	StatusAwaitingVerify = "AWAITING_VERIFY"
	StatusAwaitingText   = "AWAITING_TEXT"
	StatusMatched        = "MATCHED"
	StatusPendingHouse   = "PENDING_HOUSE"
	StatusNeedsReview    = "NEEDS_REVIEW"
	StatusRejected       = "REJECTED"
)

var ErrNotOpen = errors.New("reconcile: slip is not waiting for a house")

// Slip is the subset of slip_transactions the matcher and Yellow Queue need.
type Slip struct {
	ID            string
	VillageID     string
	GroupRowID    *string
	LineGroupID   string // LINE groupId, "" if unknown
	LineUserID    string
	LineMessageID string
	MatchStatus   string
	VerifyStatus  string
	Amount        dbx.Satang
	TransferredAt *time.Time
	EventTime     time.Time
	SenderHash    []byte
	SenderNameEnc []byte
	AskedAt       *time.Time
	QuoteToken    string
}

func (s Slip) PaidAt() time.Time {
	if s.TransferredAt != nil {
		return *s.TransferredAt
	}
	return s.EventTime
}

const slipColumns = `s.id, s.village_id, s.line_group_id, COALESCE(g.group_id, ''), COALESCE(s.line_user_id, ''),
	s.line_message_id, s.match_status, s.verify_status, COALESCE((s.amount * 100)::bigint, 0), s.transferred_at,
	s.event_timestamp, s.sender_name_hash, s.sender_name_enc, s.asked_at, COALESCE(s.quote_token, '')`

func scanSlip(row pgx.Row) (*Slip, error) {
	var s Slip
	var amount int64
	err := row.Scan(&s.ID, &s.VillageID, &s.GroupRowID, &s.LineGroupID, &s.LineUserID, &s.LineMessageID,
		&s.MatchStatus, &s.VerifyStatus, &amount, &s.TransferredAt, &s.EventTime, &s.SenderHash,
		&s.SenderNameEnc, &s.AskedAt, &s.QuoteToken)
	if err != nil {
		return nil, err
	}
	s.Amount = dbx.Satang(amount)
	return &s, nil
}

// Lock loads a slip FOR UPDATE inside tx.
func Lock(ctx context.Context, tx dbx.Querier, villageID, slipID string) (*Slip, error) {
	return scanSlip(tx.QueryRow(ctx, `SELECT `+slipColumns+`
		FROM slip_transactions s LEFT JOIN line_groups g ON g.village_id = s.village_id AND g.id = s.line_group_id
		WHERE s.village_id = $1 AND s.id = $2
		FOR UPDATE OF s`, villageID, slipID))
}

func ByEvent(ctx context.Context, q dbx.Querier, webhookEventID string) (*Slip, error) {
	s, err := scanSlip(q.QueryRow(ctx, `SELECT `+slipColumns+`
		FROM slip_transactions s LEFT JOIN line_groups g ON g.village_id = s.village_id AND g.id = s.line_group_id
		WHERE s.webhook_event_id = $1`, webhookEventID))
	if dbx.IsNoRows(err) {
		return nil, nil
	}
	return s, err
}

// Service finalizes slips.
type Service struct {
	cfg    *config.Config
	cipher *secure.Cipher
}

func NewService(cfg *config.Config, c *secure.Cipher) *Service { return &Service{cfg: cfg, cipher: c} }

// Result describes what Finalize did.
type Result struct {
	Status      string
	Houses      []matching.House
	Allocations []ledger.Allocation
}

// Finalize allocates the slip to houses and marks it MATCHED. With several houses and no
// explicit amounts, the several-houses rule applies; on mismatch the slip becomes
// NEEDS_REVIEW (no error). by = admin user id, or nil for automatic matching.
func (s *Service) Finalize(ctx context.Context, tx dbx.Querier, v *tenant.Village, sl *Slip, houses []matching.House,
	layer string, by *string, amounts map[string]dbx.Satang, learn Learn) (Result, error) {
	switch sl.MatchStatus {
	case StatusAwaitingText, StatusPendingHouse, StatusNeedsReview:
	default:
		return Result{}, ErrNotOpen
	}
	if sl.VerifyStatus != "verified" || sl.Amount <= 0 || len(houses) == 0 {
		return Result{}, ErrNotOpen
	}
	period := tenant.MonthStart(sl.PaidAt(), v.Location)

	var (
		allocs []ledger.Allocation
		err    error
	)
	switch {
	case len(amounts) > 0:
		var sum dbx.Satang
		for _, h := range houses {
			sum += amounts[h.ID]
		}
		if sum != sl.Amount {
			return Result{}, ledger.ErrSplitMismatch
		}
		for _, h := range houses {
			if amounts[h.ID] <= 0 {
				continue
			}
			a, err := ledger.AllocateHouse(ctx, tx, v.ID, sl.ID, h.ID, amounts[h.ID], period, s.cfg.MaxAdvanceMonths, by)
			if err != nil {
				return Result{}, err
			}
			allocs = append(allocs, a...)
		}
	case len(houses) == 1:
		allocs, err = ledger.AllocateHouse(ctx, tx, v.ID, sl.ID, houses[0].ID, sl.Amount, period, s.cfg.MaxAdvanceMonths, by)
	default:
		ids := make([]string, len(houses))
		for i, h := range houses {
			ids[i] = h.ID
		}
		allocs, err = ledger.AllocateSplit(ctx, tx, v.ID, sl.ID, ids, sl.Amount, period, by)
		if errors.Is(err, ledger.ErrSplitMismatch) {
			if err := SetStatus(ctx, tx, sl.ID, StatusNeedsReview, "split_amount_mismatch"); err != nil {
				return Result{}, err
			}
			return Result{Status: StatusNeedsReview, Houses: houses}, nil
		}
	}
	if err != nil {
		return Result{}, err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE slip_transactions
		SET match_status = 'MATCHED', match_layer = $2, matched_at = now(), resolved_by = $3, review_reason = NULL
		WHERE id = $1`, sl.ID, layer, by); err != nil {
		return Result{}, err
	}

	// Alias memory: learn from explicit statements (resident text or admin), one house only.
	if len(houses) == 1 && (layer == matching.LayerText || layer == matching.LayerAdmin) {
		source := "auto_text"
		if layer == matching.LayerAdmin {
			source = "admin_confirmed"
		}
		if err := s.learn(ctx, tx, v.ID, houses[0].ID, sl, source, by, learn.LineUser, learn.SenderName); err != nil {
			return Result{}, err
		}
	}
	return Result{Status: StatusMatched, Houses: houses, Allocations: allocs}, nil
}

// Learn selects which aliases Finalize saves for a one-house match.
type Learn struct {
	LineUser   bool
	SenderName bool
}

// LearnAll is used for automatic text matches.
var LearnAll = Learn{LineUser: true, SenderName: true}

func (s *Service) learn(ctx context.Context, tx dbx.Querier, villageID, houseID string, sl *Slip, source string, by *string, lineUser, senderName bool) error {
	if lineUser && sl.LineUserID != "" {
		if err := matching.RememberAlias(ctx, tx, villageID, houseID, "line_user_id", sl.LineUserID, "", source, by); err != nil {
			return err
		}
	}
	if senderName && len(sl.SenderHash) > 0 {
		hint := ""
		if name, err := s.cipher.DecryptString(sl.SenderNameEnc); err == nil {
			hint = matching.MaskName(name)
		}
		if err := matching.RememberAlias(ctx, tx, villageID, houseID, "sender_name", matching.HashKey(sl.SenderHash), hint, source, by); err != nil {
			return err
		}
	}
	return nil
}

func SetStatus(ctx context.Context, q dbx.Querier, slipID, status, reason string) error {
	_, err := q.Exec(ctx, `UPDATE slip_transactions SET match_status = $2, review_reason = NULLIF($3, '') WHERE id = $1`,
		slipID, status, reason)
	return err
}

// HousesByID loads active houses of a village by id (dashboard input).
func HousesByID(ctx context.Context, q dbx.Querier, villageID string, ids []string) ([]matching.House, error) {
	rows, err := q.Query(ctx, `SELECT id, house_no, house_no_key, sub_no_key FROM houses
		WHERE village_id = $1 AND id = ANY($2::uuid[]) AND status = 'active'`, villageID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []matching.House
	for rows.Next() {
		var h matching.House
		if err := rows.Scan(&h.ID, &h.HouseNo, &h.Key, &h.SubKey); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
