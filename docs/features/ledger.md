# Dues ledger and allocation

> Synced with code: 2026-12-14.

## Purpose

Compute monthly common fees per house and record which slip paid which month. MVP v1 records receipts and allocations only; it issues no receipt numbers.

## Files

| Layer | Path |
|---|---|
| Rules | `apps/api/internal/ledger/ledger.go` |
| Money type | `apps/api/internal/dbx/dbx.go` (`Satang`) |
| Callers | `internal/reconcile/reconcile.go` (`Finalize`), `internal/dashboard/summary.go` (`generateDues`), `cmd/seed` |

## Schema

- `fee_schedules`: `method ∈ {per_sq_wah, flat}`, `rate numeric(12,4)`, `is_default`, `effective_from`, `effective_to`.
- `houses`: `house_no`, `house_no_key`, `sub_no_key`, `area_sq_wah`, optional `fee_schedule_id`, `status`.
- `monthly_dues`: `UNIQUE (house_id, period)`, `period` = first day of month, `amount_due`, `amount_paid` (≤ `amount_due`), `status ∈ {unpaid, partial, paid, waived}`.
- `payment_allocations`: `slip_transaction_id`, `house_id`, `monthly_due_id` (null for credit), `kind ∈ {due, credit}`, `amount > 0`, `allocated_by` (admin or null).

## Amount for a house and month (`ComputeDue`)

Schedule = the house's `fee_schedule_id`, else the latest `is_default` schedule with `effective_from ≤ period ≤ effective_to`.
- `flat` → `rate`
- `per_sq_wah` → `round(rate × area_sq_wah, 2)` (missing area → 0)

No schedule → `ErrNoSchedule`: no due is created for that month.
A due of 0 is created as `paid`.

## Allocation rules

Period of a slip = month of `transferred_at` (fallback: LINE event time) in the village time zone.

**One house (`AllocateHouse`)**
1. Ensure the slip-month due exists.
2. Pay unpaid/partial dues up to that month, oldest first.
3. If money remains, create and pay the next months, up to `MAX_ADVANCE_MONTHS` (12), stopping when a month has no schedule.
4. The last due paid may become `partial`.
5. Any remainder → one `credit` allocation.

**Several houses, no amounts (`AllocateSplit`)** — automatic matches like "99/7 และ 99/8":
- Accepted only when the slip amount equals the sum of each house's outstanding total up to the slip month (`OutstandingTotal`, which first ensures that month's due).
- Then each house gets exactly its outstanding amount.
- Otherwise `ErrSplitMismatch`. `Finalize` turns that into `NEEDS_REVIEW / split_amount_mismatch` for automatic matches, and the dashboard returns 422 for admin requests.

**Admin split with amounts** (`Finalize` with `amounts`): the amounts must sum to the slip amount exactly. Each house then follows the one-house rule with its own amount.

Every `due` allocation updates `monthly_dues.amount_paid` and `status` in the same transaction. Dues and outstanding rows are read `FOR UPDATE`.

## Generating dues

`GenerateDues(village, period)` creates a due for every active house that has none for the period, skipping houses with no schedule. Exposed as `POST /villages/:id/dues/generate` (manager) and run by `cmd/seed` for the current month.

## Gaps

- Credit is recorded but never applied automatically to later months.
- No waivers, adjustments, refunds or reversal of a wrong allocation (needs an admin flow and audit design).
- No late fees.
- Area-based dues with `area_sq_wah` null silently become 0.
