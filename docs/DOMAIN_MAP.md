# DOMAIN_MAP.md — Domain ownership

> Synced with code: 2026-12-14. Routes source of truth: `apps/api/internal/app/app.go` (`Router`), `internal/auth/auth.go`, `internal/dashboard/dashboard.go`.
> Change a domain's tables only through its own package. Multi-domain task → plan first (`AGENT.md` §3).

## Domains

| Domain | Tables | Go packages | Routes / jobs |
|---|---|---|---|
| Identity | `organizations`, `users`, `user_sessions`, `village_members` | `auth` | `POST /api/v1/auth/{login,logout}`, `GET /api/v1/auth/me` |
| Tenant config | `villages`, `village_bank_accounts`, `line_channels`, `line_groups` | `tenant`, `worker/group.go`, `cmd/seed` | jobs `line:join`, `line:leave` |
| Ingestion | `webhook_events` | `webhook`, `line`, `tasks` | `POST /api/v1/webhooks/line` |
| Slips | `slip_transactions` | `slip`, `storage`, `reconcile`, `worker/image.go` | job `line:image` |
| Matching | `house_aliases` (+ Redis `mctx:*`) | `matching`, `worker/{match,text}.go` | jobs `slip:match`, `line:text` |
| Ledger | `houses`, `fee_schedules`, `monthly_dues`, `payment_allocations` | `ledger` | `POST /villages/:id/dues/generate` |
| Quota | `quota_usages` | `quota` | used by `Processor.reply` |
| Dashboard | reads all of the above | `dashboard` | `/api/v1/villages/*` |
| Audit | `audit_logs` | `audit` | written by auth, dashboard, join |

`reconcile` is the only writer of `slip_transactions.match_status` / `match_layer` / `matched_at` after verification. `ledger` is the only writer of `monthly_dues` and `payment_allocations`.

## HTTP routes (`/api/v1`)

| Method | Path | Middleware | Handler |
|---|---|---|---|
| POST | `/webhooks/line` | none (signature) | `webhook.Handler.Handle` |
| POST | `/auth/login` | OriginGuard | `auth.Service.login` |
| POST | `/auth/logout` | OriginGuard | `auth.Service.logout` |
| GET | `/auth/me` | Require | `auth.Service.me` |
| GET | `/villages` | Require | `dashboard.listVillages` |
| GET | `/villages/:villageId/summary` | Require + viewer | `dashboard.summary` |
| GET | `/villages/:villageId/houses` | Require + viewer | `dashboard.houses` |
| GET | `/villages/:villageId/review-queue` | Require + viewer | `dashboard.reviewQueue` |
| GET | `/villages/:villageId/reports/income.xlsx` | Require + viewer | `dashboard.exportIncome` |
| POST | `/villages/:villageId/dues/generate` | Require + manager + OriginGuard | `dashboard.generateDues` |
| POST | `/villages/:villageId/slips/:slipId/resolve` | Require + manager + OriginGuard | `dashboard.resolveSlip` |
| POST | `/villages/:villageId/slips/:slipId/reject` | Require + manager + OriginGuard | `dashboard.rejectSlip` |
| GET | `/healthz` (no prefix) | — | inline |

All browser routes also set `Cache-Control: no-store`.

## Async jobs (asynq queue `line`)

| Type | Task ID | Payload (`internal/tasks`) | Handler |
|---|---|---|---|
| `line:image` | `webhookEventId`, retries `…:retry:N` | `tasks.Image` | `worker.handleImage` |
| `line:text` | `webhookEventId` | `tasks.Text` | `worker.handleText` |
| `slip:match` | `match:{slipId}` | `tasks.Match` | `worker.handleMatch` |
| `line:join` | `webhookEventId` | `tasks.Event` | `worker.handleJoin` |
| `line:leave` | `webhookEventId` | `tasks.Event` | `worker.handleLeave` |

Defaults: `MaxRetry(5)`, `Retention(24h)`. A task-ID conflict counts as success (idempotent enqueue).

## Redis keys

| Key | Owner | TTL | Content |
|---|---|---|---|
| `line:token:{channelId}` | `line.Client` | `LINE_TOKEN_CACHE_TTL` (12m) | stateless channel access token |
| `mctx:{village}:{group}:{user}` | `matching.ContextStore` | `TEXT_CONTEXT_TTL` (10m) | last 20 messages' house-number candidates |
| `mctx:{village}:{group}:{user}:used` | `matching.ContextStore` | same | message ids already used to match a slip |
| `login:{ip}:{email}` | `auth` | 15m | failed-login counter |
| `asynq:*` | asynq | — | queue state |

## Object storage

Bucket `S3_BUCKET`, key `villages/{villageId}/slips/{yyyy}/{mm}/{lineMessageId}.{ext}` (`storage.SlipKey`). Private. Read through presigned URLs (10 min).
