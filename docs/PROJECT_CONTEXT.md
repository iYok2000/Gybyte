# PROJECT_CONTEXT.md — What exists

> Synced with code: 2026-12-14. Rules → `AGENT.md`. Domains/tables → `docs/DOMAIN_MAP.md`. Product spec → `docs/SPEC_MVP_V1.md`.

## Product

Gybyte (brand). Multi-tenant B2B SaaS for Thai housing-estate juristic persons (นิติบุคคลหมู่บ้านจัดสรร).
Residents keep posting transfer-slip photos in the village's existing LINE group. The village's LINE OA bot verifies each slip, matches it to a house, and books it against monthly common fees. Admins use a web dashboard for monthly status, a review queue (Yellow Queue) and Excel export.

Customers: single-village juristic persons (1 org : 1 village) and property management companies (1 org : many villages). UI copy is Thai.

## Stack

| Layer | Tech | Port (dev) |
|---|---|---|
| API | Go 1.26 toolchain, Gin, pgx v5 (`apps/api/cmd/api`) | 8080 (`HTTP_ADDR`) |
| Worker | asynq on Redis (`apps/api/cmd/worker`) | — |
| Web | Next.js 16.5 App Router, React 19, Tailwind v4, IBM Plex Sans Thai (`apps/web`) | 3000 |
| DB | PostgreSQL 17 (docker) | host 55432 |
| Queue/cache | Redis 7 (docker) | host 56379 |
| Object storage | S3-compatible: MinIO in dev, Cloudflare R2/S3 in prod | host 59000 |
| External | LINE Messaging API, EasySlip v2 | — |
| Migrations | golang-migrate v4.18 via `docker compose run --rm migrate` | — |

No JS workspace tooling: `apps/web` is a standalone npm project and `apps/api` a standalone Go module (`github.com/iYok2000/gybyte/apps/api`).

## Paths

- API: `apps/api/cmd/{api,worker,seed}`, `apps/api/internal/<package>`, `apps/api/migrations/`.
- Web: `apps/web/app/` (routes), `components/` (shared UI), `lib/api.ts` (client, types, formatters), `proxy.ts`, `next.config.ts`. Route-local components sit next to their `page.tsx`.
- Docs: `AGENT.md`, `docs/`.

## Feature index

| Feature | Status | Doc | Entry paths |
|---|---|---|---|
| LINE webhook ingestion | built | `docs/features/line-webhook.md` | `internal/webhook/`, `internal/line/`, `internal/tasks/` |
| Slip verification (QR + EasySlip) | built, tested with mocks only | `docs/features/slip-verification.md` | `internal/slip/`, `internal/worker/image.go`, `internal/storage/` |
| Slip matching (3 layers + grace) | built | `docs/features/slip-matching.md` | `internal/matching/`, `internal/reconcile/`, `internal/worker/{match,text}.go` |
| Dues ledger and allocation | built | `docs/features/ledger.md` | `internal/ledger/` |
| Reply quota guard | built | `docs/features/reply-quota.md` | `internal/quota/`, `internal/worker/worker.go` (`reply`) |
| Auth and RBAC | built | `docs/features/auth-rbac.md` | `internal/auth/`, `apps/web/app/login/`, `apps/web/proxy.ts` |
| Dashboard (API + web) | built | `docs/features/dashboard.md` | `internal/dashboard/`, `apps/web/app/dashboard/` |
| Tenant onboarding | CLI only (`cmd/seed`) | `docs/features/tenant-onboarding.md` | `cmd/seed/`, `internal/worker/group.go`, `internal/tenant/` |
| Receipt numbering | not in MVP v1 (decision) | — | — |
| Settings UI (village, houses, rates, users) | not built | — | — |

## Known gaps

- Not yet run against real LINE or EasySlip. E2E used local mocks (see `docs/DEVELOPMENT.md` §4).
- Event loss window: if the API process dies between inserting `webhook_events` and enqueueing, that event is lost. Needs an outbox or a sweeper for stale `queued` rows.
- No PostgreSQL Row-Level Security. Isolation is application filters plus composite FKs.
- No retention jobs: `webhook_events`, slip images, expired `user_sessions`.
- No unit tests yet (`matching`, `ledger`, `slip.TransRefFromPayload` are the first candidates).
- LINE has not published how group replies are counted, the Agency Partner list, or what happens to OAs not moved to AGP by 1 Feb 2027. `reply_group_multiplier` must be revisited when it does.
- `TransRefFromPayload` assumes the Thai slip-QR TLV layout (tag 00 → sub-tag 02). Unverified against real slips; dedupe falls back to the payload hash.
- Local DB `gybyte` was migrated with a draft of `000001` (missing `slip_transactions.ask_message_id`). Reset it before use. `gybyte_e2e` is a throwaway test DB.
