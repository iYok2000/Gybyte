# Reply quota guard

> Synced with code: 2026-12-14.

## Purpose

Keep each LINE OA under the free Reply API allowance effective 1 Feb 2027 (25,000 messages per OA per month, no rollover; beyond that the Unlimited plan costs THB 5,000/month through a LINE Agency Partner on AGP). Group replies stop automatically before the allowance runs out; slips are still recorded.

## Files

| Layer | Path |
|---|---|
| Guard | `apps/api/internal/quota/quota.go` |
| Only reply path | `apps/api/internal/worker/worker.go` (`Processor.reply`) |
| Dashboard display | `apps/api/internal/dashboard/summary.go` (`reply_quota`), `apps/web/app/dashboard/[villageId]/monthly-status.tsx` |

## Schema `quota_usages`

`UNIQUE (line_channel_id, period)` · `units_used` · `units_limit` (from `REPLY_MONTHLY_LIMIT` at row creation) · `reply_count` · `skipped_count` · `degraded_at` (first skipped reply of the month).

## Rules

```
multiplier = villages.reply_group_multiplier ?? REPLY_GROUP_MULTIPLIER (1)
threshold  = villages.reply_degrade_threshold ?? REPLY_DEGRADE_THRESHOLD (0.80)
cost       = messages × multiplier          (MVP replies always send 1 message)
ceiling    = floor(REPLY_MONTHLY_LIMIT × threshold)
period     = month start in QUOTA_TIMEZONE (Asia/Bangkok)
```

`Reserve` upserts the month row, then runs one conditional update: `units_used + cost <= ceiling`. One row updated → send. Zero rows → degrade: `skipped_count + 1`, set `degraded_at` once.

`Processor.reply` order:
1. Skip if no reply token or the token is older than `REPLY_MAX_TOKEN_AGE_SECONDS` (age from the LINE event timestamp).
2. `Reserve`.
3. Get a token and call the Reply API once (never retried).
4. LINE API error → `Refund`. Network error/timeout → no refund (the message may have been sent).

What uses replies: slip warnings (duplicate, not found, wrong account), the house-number question, the confirmation after a resident answers, and the one-time PDPA notice on `join`. Valid slips are recorded silently.

Dashboard: `degraded` = the next one-message reply would be refused (`units_used + multiplier > ceiling`); `first_degraded_at` = `degraded_at`.

## Open points from LINE

LINE has not said how a reply inside a group is counted (per request, per message, or per member). If it turns out to be per member, set `villages.reply_group_multiplier` to the group's approximate member count. LINE also has not named the Agency Partners or said what happens to OAs not moved to AGP by 1 Feb 2027.

## Gaps

- No settings UI for multiplier or threshold; set them in SQL.
- Usage is our own count. It is not reconciled with LINE's `GET /v2/bot/message/delivery/reply` statistics.
