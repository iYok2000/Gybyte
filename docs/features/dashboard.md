# Dashboard

> Synced with code: 2026-12-14.

## Purpose

Admin screens for one village at a time: monthly status per house, the Yellow Queue (slips waiting for a house or a decision), and Excel export.

## Files

| Layer | Path |
|---|---|
| Routes, village guard, villages, houses | `apps/api/internal/dashboard/dashboard.go` |
| Monthly summary, generate dues | `apps/api/internal/dashboard/summary.go` |
| Review queue, resolve, reject | `apps/api/internal/dashboard/queue.go` |
| Excel export, amount parsing | `apps/api/internal/dashboard/export.go` |
| Web client, types, formatters, reason labels | `apps/web/lib/api.ts` |
| Shell | `apps/web/app/dashboard/layout.tsx`, `components/top-bar.tsx`, `components/village-nav.tsx` |
| Village picker | `apps/web/app/dashboard/page.tsx`, `village-picker.tsx` |
| Monthly status | `apps/web/app/dashboard/[villageId]/page.tsx`, `monthly-status.tsx` |
| Yellow Queue | `apps/web/app/dashboard/[villageId]/review/{page,review-queue,slip-card}.tsx` |
| Styles | `apps/web/app/globals.css` (Tailwind v4 `@theme` tokens) |

## API (`/api/v1`, session required)

| Method | Path | Role | Request | Response |
|---|---|---|---|---|
| GET | `/villages` | any | — | `{villages: [{id, name, code, role}]}` |
| GET | `/villages/:id/summary?period=YYYY-MM` | viewer | default period = current month in village TZ | `{village:{id,name,code,role}, period, houses:[{house_id, house_no, owner_name, amount_due, amount_paid, due_status, color}], counts:{green,yellow,red}, total_due, total_paid, review_queue, reply_quota}` |
| GET | `/villages/:id/houses` | viewer | — | `{houses: [{id, house_no}]}` |
| GET | `/villages/:id/review-queue?status=open\|rejected` | viewer | `open` = `PENDING_HOUSE` + `NEEDS_REVIEW` | `{items: [...]}`, newest first, max 200 |
| GET | `/villages/:id/reports/income.xlsx?period=YYYY-MM` | viewer | — | xlsx attachment `income-{code}-{period}.xlsx` |
| POST | `/villages/:id/dues/generate` | manager | `{period}` | `{created}` |
| POST | `/villages/:id/slips/:slipId/resolve` | manager | `{allocations:[{house_id, amount?}], save_line_user_alias, save_sender_name_alias}` | `{status, allocations}` |
| POST | `/villages/:id/slips/:slipId/reject` | manager | `{reason}` (≤ 200 chars) | 204 |

Amounts are decimal strings (`"1500.00"`). Status colors: green = `paid`/`waived`, yellow = `partial`, red = `unpaid` or no due generated.

Queue item: `id, match_status, verify_status, review_reason, amount, transferred_at, received_at, sender_name` (decrypted), `sender_bank, trans_ref, asked_at, quote_token, has_line_user, image_url` (presigned, 10 min), `resolvable` (= verified and not rejected).

Resolve rules:
- 1–20 allocations.
- One house: amount ignored; the one-house ledger rule applies; aliases saved as ticked.
- Several houses: every row needs `amount` and the sum must equal the slip amount; no aliases are saved.

Errors: 404 `not_found` (slip or house outside the village), 409 `slip_not_open`, 422 `split_amount_mismatch`, 400 `invalid_request`.

Reject: only `PENDING_HOUSE` / `NEEDS_REVIEW`; stores `review_reason = "admin: <reason>"`.

Excel sheets:
- `สรุปรายหลัง`: house, owner, due, paid, outstanding, status, total row.
- `รายการรับชำระ`: allocations to the period's dues plus allocations of slips transferred in the period (advance payments, credit) — transfer time, bank reference, house, period, type, allocated amount, slip amount, match layer.

Resolve, reject, generate and export write `audit_logs`.

## Web pages

- `/dashboard`: one village → redirect to it; several → list with role; none → message.
- `/dashboard/[villageId]`:
  - month picker
  - totals (received / billed), green·yellow·red counts, LINE reply quota (`units_used / ceiling`, warning when degraded)
  - Yellow Queue banner, status filter chips, house table
  - managers also see "ออกยอดเดือนนี้"; "ส่งออก Excel" is a plain link to the xlsx route
- `/dashboard/[villageId]/review`:
  - tabs open / rejected
  - each slip card: image (opens full size), amount, reason (Thai label from `reasonLabel`), transfer time, sender, reference, posted time, whether the bot asked
  - managers resolve with a house datalist, optional split rows with amounts, and alias checkboxes, or reject with a reason
  - unverified slips can only be rejected

Data loads client-side through `lib/api.ts`. Pages that read params wrap the client component in `<Suspense>` (Cache Components). Design: Operate mode, warm paper neutrals, one deep green accent, status colors always paired with text, IBM Plex Sans Thai via `next/font`, tabular numerals (`.num`).

## Gaps

- No settings screens (village, houses, fee schedules, bank accounts, LINE channel, users, quota overrides).
- No pagination beyond 200 queue items; no search in the house table.
- No view of a house's payment history or of individual allocations.
- `review-queue.tsx` loads `/summary` only to get the village name and role.
