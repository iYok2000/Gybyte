# Tenant onboarding

> Synced with code: 2026-12-14. CLI only in MVP v1.

## Purpose

Create an organization and village with everything the pipeline needs, connect the village's LINE OA, and register its group.

## Files

| Layer | Path |
|---|---|
| Seed CLI | `apps/api/cmd/seed/main.go` |
| Village settings and channel credentials | `apps/api/internal/tenant/tenant.go` |
| Group join/leave jobs | `apps/api/internal/worker/group.go` |

## Model

- 1 organization : many villages (`organizations.kind` = `single_village` or `management_company`).
- 1 village : 1 LINE OA (`line_channels.village_id UNIQUE`). A group the OA joins belongs to that OA's village.
- Village overrides (NULL = platform default from env): `reply_group_multiplier`, `reply_degrade_threshold`, `match_grace_seconds` (0–45), `bot_notice_text`, `timezone` (default `Asia/Bangkok`).

## `cmd/seed`

Creates everything in one transaction:
1. organization (`-org`, `-org-kind`)
2. owner user (`-email`, `-password` ≥ 10 chars)
3. village (`-village`, `-village-code`)
4. receiving bank account (`-bank-code`, `-bank-account`, `-bank-account-name`)
5. default `per_sq_wah` fee schedule from 2020-01-01 (`-rate`)
6. `-demo-houses N` houses `99/1..99/N` with dues for the current month (use `0` for real tenants)
7. optional LINE channel (`-bot-user-id`, `-channel-id`, `-channel-secret`, encrypted)
8. optional active group (`-group-id`)

It fails on duplicates (email, village code, bank account, bot id); it does not upsert. Real houses and extra users are added with SQL for now.

## Manual steps per village

1. LINE Developers Console:
   - create the Messaging API channel for the village OA
   - enable "Allow bot to join group chats" and webhook redelivery
   - set the webhook URL to `https://<api-host>/api/v1/webhooks/line` (the Go API directly, not through Next.js)
2. Register the receiving account in EasySlip under the platform API key (`POST /v2/bank-accounts`). The same bank code + number must be in `village_bank_accounts`.
3. Run `cmd/seed` (or SQL).
4. Invite the bot into the village group. The `join` job:
   - upserts `line_groups` as `active`
   - writes `audit_logs`
   - posts the PDPA notice once via the join reply token (quota-guarded), recording `notice_sent_at`
5. When LINE publishes its Agency Partner list, register each OA through a partner and move it to AGP before 1 Feb 2027.

`leave` marks the group `left`; later messages from it are ignored.

## Gaps

- No onboarding or settings UI; no house CSV import.
- Any group the OA joins auto-activates; there is no admin approval step.
- One OA per village only.
