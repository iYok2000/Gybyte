// Package ledger creates monthly dues and allocates slip amounts to them through
// payment_allocations. All functions run inside the caller's transaction.
//
// Allocation rules (MVP v1):
//   - One house: pay outstanding dues oldest first up to the slip's month, then the next
//     months in advance (at most MAX_ADVANCE_MONTHS), and record any remainder as credit.
//     A due that cannot be paid in full is recorded as a partial payment.
//   - Several houses (one slip for e.g. "12 และ 13"): accepted automatically only when the
//     amount equals the total outstanding of those houses up to the slip's month. Otherwise
//     ErrSplitMismatch and the slip goes to the Yellow Queue for an admin to split it.
//   - An admin may pass explicit per-house amounts; each house then follows the one-house rule.
package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/iYok2000/gybyte/apps/api/internal/dbx"
)

var (
	ErrSplitMismatch = errors.New("ledger: amount does not equal the outstanding total of the houses")
	ErrNoSchedule    = errors.New("ledger: no fee schedule for house and period")
)

type Due struct {
	ID      string
	HouseID string
	Period  time.Time
	Due     dbx.Satang
	Paid    dbx.Satang
}

func (d Due) Outstanding() dbx.Satang { return d.Due - d.Paid }

// Allocation is one written payment_allocations row.
type Allocation struct {
	HouseID string
	DueID   string // "" for credit
	Period  time.Time
	Amount  dbx.Satang
}

// ComputeDue returns the monthly amount for a house from its fee schedule (or the village
// default schedule effective for the period).
func ComputeDue(ctx context.Context, q dbx.Querier, villageID, houseID string, period time.Time) (dbx.Satang, *string, error) {
	var (
		amount     int64
		scheduleID string
	)
	err := q.QueryRow(ctx, `
		SELECT s.id,
		       CASE s.method
		         WHEN 'flat' THEN round(s.rate * 100)
		         ELSE round(s.rate * COALESCE(h.area_sq_wah, 0) * 100)
		       END::bigint
		FROM houses h
		JOIN fee_schedules s ON s.village_id = h.village_id
		WHERE h.village_id = $1 AND h.id = $2
		  AND s.effective_from <= $3 AND (s.effective_to IS NULL OR s.effective_to >= $3)
		  AND (s.id = h.fee_schedule_id OR (h.fee_schedule_id IS NULL AND s.is_default))
		ORDER BY (s.id = h.fee_schedule_id) DESC, s.effective_from DESC
		LIMIT 1`, villageID, houseID, period).Scan(&scheduleID, &amount)
	if dbx.IsNoRows(err) {
		return 0, nil, ErrNoSchedule
	}
	if err != nil {
		return 0, nil, err
	}
	return dbx.Satang(amount), &scheduleID, nil
}

// EnsureDue returns the house's due for a period, creating it from the fee schedule if needed.
func EnsureDue(ctx context.Context, q dbx.Querier, villageID, houseID string, period time.Time) (*Due, error) {
	if d, err := getDue(ctx, q, villageID, houseID, period); err == nil || !dbx.IsNoRows(err) {
		return d, err
	}
	amount, scheduleID, err := ComputeDue(ctx, q, villageID, houseID, period)
	if err != nil {
		return nil, err
	}
	status := "unpaid"
	if amount == 0 {
		status = "paid"
	}
	if _, err := q.Exec(ctx, `
		INSERT INTO monthly_dues (village_id, house_id, period, amount_due, status, fee_schedule_id)
		VALUES ($1, $2, $3, $4::numeric, $5, $6)
		ON CONFLICT (house_id, period) DO NOTHING`,
		villageID, houseID, period, amount.String(), status, scheduleID); err != nil {
		return nil, err
	}
	return getDue(ctx, q, villageID, houseID, period)
}

func getDue(ctx context.Context, q dbx.Querier, villageID, houseID string, period time.Time) (*Due, error) {
	var d Due
	var due, paid int64
	err := q.QueryRow(ctx, `
		SELECT id, house_id, period, (amount_due * 100)::bigint, (amount_paid * 100)::bigint
		FROM monthly_dues WHERE village_id = $1 AND house_id = $2 AND period = $3 FOR UPDATE`,
		villageID, houseID, period).Scan(&d.ID, &d.HouseID, &d.Period, &due, &paid)
	if err != nil {
		return nil, err
	}
	d.Due, d.Paid = dbx.Satang(due), dbx.Satang(paid)
	return &d, nil
}

// Outstanding lists unpaid/partial dues of a house up to and including period, oldest first,
// locking the rows.
func Outstanding(ctx context.Context, q dbx.Querier, villageID, houseID string, upTo time.Time) ([]Due, error) {
	rows, err := q.Query(ctx, `
		SELECT id, house_id, period, (amount_due * 100)::bigint, (amount_paid * 100)::bigint
		FROM monthly_dues
		WHERE village_id = $1 AND house_id = $2 AND period <= $3 AND status IN ('unpaid', 'partial')
		ORDER BY period
		FOR UPDATE`, villageID, houseID, upTo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Due
	for rows.Next() {
		var d Due
		var due, paid int64
		if err := rows.Scan(&d.ID, &d.HouseID, &d.Period, &due, &paid); err != nil {
			return nil, err
		}
		d.Due, d.Paid = dbx.Satang(due), dbx.Satang(paid)
		out = append(out, d)
	}
	return out, rows.Err()
}

// OutstandingTotal ensures the current period's due exists, then sums what the house owes.
func OutstandingTotal(ctx context.Context, q dbx.Querier, villageID, houseID string, period time.Time) (dbx.Satang, error) {
	if _, err := EnsureDue(ctx, q, villageID, houseID, period); err != nil && !errors.Is(err, ErrNoSchedule) {
		return 0, err
	}
	dues, err := Outstanding(ctx, q, villageID, houseID, period)
	if err != nil {
		return 0, err
	}
	var sum dbx.Satang
	for _, d := range dues {
		sum += d.Outstanding()
	}
	return sum, nil
}

// AllocateHouse applies amount to one house (one-house rule).
func AllocateHouse(ctx context.Context, q dbx.Querier, villageID, slipID, houseID string, amount dbx.Satang,
	period time.Time, maxAdvance int, by *string) ([]Allocation, error) {
	if amount <= 0 {
		return nil, fmt.Errorf("ledger: amount must be positive")
	}
	if _, err := EnsureDue(ctx, q, villageID, houseID, period); err != nil && !errors.Is(err, ErrNoSchedule) {
		return nil, err
	}
	dues, err := Outstanding(ctx, q, villageID, houseID, period)
	if err != nil {
		return nil, err
	}
	// Advance months, created on demand.
	for i := 1; i <= maxAdvance; i++ {
		var sum dbx.Satang
		for _, d := range dues {
			sum += d.Outstanding()
		}
		if sum >= amount {
			break
		}
		next := period.AddDate(0, i, 0)
		d, err := EnsureDue(ctx, q, villageID, houseID, next)
		if errors.Is(err, ErrNoSchedule) {
			break
		}
		if err != nil {
			return nil, err
		}
		if d.Outstanding() > 0 {
			dues = append(dues, *d)
		}
	}

	var out []Allocation
	left := amount
	for _, d := range dues {
		if left == 0 {
			break
		}
		pay := min(left, d.Outstanding())
		if pay <= 0 {
			continue
		}
		if err := writeDueAllocation(ctx, q, villageID, slipID, houseID, d.ID, pay, by); err != nil {
			return nil, err
		}
		out = append(out, Allocation{HouseID: houseID, DueID: d.ID, Period: d.Period, Amount: pay})
		left -= pay
	}
	if left > 0 {
		if _, err := q.Exec(ctx, `
			INSERT INTO payment_allocations (village_id, slip_transaction_id, house_id, kind, amount, allocated_by)
			VALUES ($1, $2, $3, 'credit', $4::numeric, $5)`, villageID, slipID, houseID, left.String(), by); err != nil {
			return nil, err
		}
		out = append(out, Allocation{HouseID: houseID, Amount: left})
	}
	return out, nil
}

// AllocateSplit handles one slip for several houses (several-houses rule).
func AllocateSplit(ctx context.Context, q dbx.Querier, villageID, slipID string, houseIDs []string, amount dbx.Satang,
	period time.Time, by *string) ([]Allocation, error) {
	owed := make([]dbx.Satang, len(houseIDs))
	var total dbx.Satang
	for i, h := range houseIDs {
		o, err := OutstandingTotal(ctx, q, villageID, h, period)
		if err != nil {
			return nil, err
		}
		owed[i] = o
		total += o
	}
	if total != amount || total == 0 {
		return nil, ErrSplitMismatch
	}
	var out []Allocation
	for i, h := range houseIDs {
		if owed[i] == 0 {
			continue
		}
		a, err := AllocateHouse(ctx, q, villageID, slipID, h, owed[i], period, 0, by)
		if err != nil {
			return nil, err
		}
		out = append(out, a...)
	}
	return out, nil
}

func writeDueAllocation(ctx context.Context, q dbx.Querier, villageID, slipID, houseID, dueID string, amount dbx.Satang, by *string) error {
	if _, err := q.Exec(ctx, `
		INSERT INTO payment_allocations (village_id, slip_transaction_id, house_id, monthly_due_id, kind, amount, allocated_by)
		VALUES ($1, $2, $3, $4, 'due', $5::numeric, $6)`, villageID, slipID, houseID, dueID, amount.String(), by); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `
		UPDATE monthly_dues
		SET amount_paid = amount_paid + $3::numeric,
		    status = CASE WHEN amount_paid + $3::numeric >= amount_due THEN 'paid' ELSE 'partial' END
		WHERE village_id = $1 AND id = $2`, villageID, dueID, amount.String())
	return err
}

// GenerateDues creates dues for every active house for a period. Returns rows created.
func GenerateDues(ctx context.Context, q dbx.Querier, villageID string, period time.Time) (int, error) {
	rows, err := q.Query(ctx, `
		SELECT h.id FROM houses h
		WHERE h.village_id = $1 AND h.status = 'active'
		  AND NOT EXISTS (SELECT 1 FROM monthly_dues d WHERE d.house_id = h.id AND d.period = $2)`, villageID, period)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		if _, err := EnsureDue(ctx, q, villageID, id, period); err != nil {
			if errors.Is(err, ErrNoSchedule) {
				continue
			}
			return n, err
		}
		n++
	}
	return n, nil
}
