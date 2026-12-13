# DEVELOPMENT.md — Run and verify

> Synced with code: 2026-12-14.

## 1. First run

```sh
cp .env.example .env
# fill DATA_ENCRYPTION_KEY and PII_HASH_KEY: openssl rand -base64 32 (each)
make up                 # postgres, redis, minio (waits for health)
make migrate-up
make seed ARGS="-email admin@example.com -password 'change-me-please'"
make api                # :8080
make worker             # creates the bucket on start
make web                # :3000, proxies /api/v1 to API_ORIGIN (default http://localhost:8080)
```

Seed with a LINE channel and an active group (needed to receive webhooks):

```sh
make seed ARGS="-email admin@example.com -password '...' -bot-user-id U... -channel-id 200... -channel-secret ... -group-id C..."
```

Run `cmd/seed -h` for every flag (bank account, rate, demo houses, org kind).

Tooling: Go toolchain 1.26 (auto-downloaded via `GOTOOLCHAIN=auto`), Node ≥ 20 (26 used), Docker.

## 2. Migrations

- Files: `apps/api/migrations/00000N_name.{up,down}.sql` (golang-migrate).
- `make migrate-up`, `make migrate-version`, `make migrate-down` (one step, drops data, ask first).
- Never edit an applied migration; add a new number.
- Against another DB: `docker compose run --rm --entrypoint migrate migrate -path=/migrations "-database=postgres://gybyte:gybyte@postgres:5432/<db>?sslmode=disable" up`

## 3. Verify before reporting done

| Check | Command | Baseline (2026-12-14) |
|---|---|---|
| Go format | `cd apps/api && gofmt -l .` | no output |
| Go vet + build | `make build` (first half) | clean |
| Web lint | `cd apps/web && npm run lint` | 0 errors, 0 warnings |
| Web build | `cd apps/web && npm run build` | passes; `/dashboard/[villageId]*` are Partial Prerender |
| Migration | up → down → up on a scratch DB | passes |
| Unit tests | none yet | — |

## 4. End-to-end without real LINE / EasySlip

All external base URLs are configurable, so the worker can run against a local mock:

```
LINE_API_BASE=http://127.0.0.1:18999
LINE_DATA_API_BASE=http://127.0.0.1:18999
EASYSLIP_BASE_URL=http://127.0.0.1:18999
MATCH_GRACE_SECONDS=4         # shorter wait while testing
```

The mock needs: `POST /oauth2/v3/token`, `GET /v2/bot/message/{id}/content` (PNG with a QR), `POST /v2/bot/message/reply` (return `sentMessages`), `POST /v2/verify/bank`.
Webhooks must be signed: `base64(HMAC-SHA256(channel_secret, body))` in `x-line-signature`, `destination` = seeded `-bot-user-id`.
QR payloads must be alphanumeric, 20–128 chars, and not start with `000201`, or the pre-scan drops them.
The 2026-12-14 run used a throwaway mock in `/tmp` (not committed) and DB `gybyte_e2e`. Scenarios covered are listed in `docs/SPEC_MVP_V1.md` §11.

## 5. Environment variables

See `.env.example` for every value. Required with no default: `DATABASE_URL`, `DATA_ENCRYPTION_KEY`, `PII_HASH_KEY` (32 bytes base64 each), plus `EASYSLIP_API_KEY` and `S3_*` for the worker.

| Group | Vars |
|---|---|
| Server | `APP_ENV`, `HTTP_ADDR`, `ALLOWED_ORIGINS`, `WEBHOOK_MAX_BODY_BYTES`, `HTTP_CLIENT_TIMEOUT` |
| Data | `DATABASE_URL`, `REDIS_ADDR`, `REDIS_PASSWORD`, `REDIS_DB` |
| Crypto | `DATA_ENCRYPTION_KEY` (AES-GCM), `PII_HASH_KEY` (HMAC; rotating it invalidates sender-name aliases) |
| Session | `SESSION_COOKIE_NAME`, `SESSION_TTL`, `COOKIE_SECURE` (default true when `APP_ENV=production`) |
| LINE | `LINE_API_BASE`, `LINE_DATA_API_BASE`, `LINE_TOKEN_CACHE_TTL`, `LINE_CONTENT_MAX_BYTES` |
| EasySlip | `EASYSLIP_BASE_URL`, `EASYSLIP_API_KEY` |
| Storage | `S3_ENDPOINT`, `S3_REGION`, `S3_BUCKET`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_USE_SSL` |
| Quota | `REPLY_MONTHLY_LIMIT`, `REPLY_GROUP_MULTIPLIER`, `REPLY_DEGRADE_THRESHOLD`, `REPLY_MAX_TOKEN_AGE_SECONDS`, `QUOTA_TIMEZONE` |
| Matching | `MATCH_GRACE_SECONDS`, `MATCH_TEXT_LOOKBACK_SECONDS`, `MATCH_FOLLOWUP_WINDOW_SECONDS`, `TEXT_CONTEXT_TTL`, `MAX_ADVANCE_MONTHS` |
| Worker | `WORKER_CONCURRENCY`, `BANK_PENDING_RETRY_DELAY`, `BANK_PENDING_MAX_TRIES` |
| Web | `API_ORIGIN` (rewrite target), `SESSION_COOKIE_NAME` (read by `proxy.ts`) |

`config.Load` fails fast on bad values, including `MATCH_GRACE_SECONDS >= REPLY_MAX_TOKEN_AGE_SECONDS`.
