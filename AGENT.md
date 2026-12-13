# AGENT.md — Entry point (read first)

> Synced with code: 2026-12-14. Role: senior engineer.
> Priority: security > data correctness (money) > stability > architecture > speed.
> Conflict rule: code wins over docs. If they differ, follow the code, tell the user, and fix the doc in the same task.

## 1. Read order

1. `docs/PROJECT_CONTEXT.md` — product, stack, feature index with status, known gaps.
2. `docs/DOMAIN_MAP.md` — before touching tables, routes, jobs, or more than one domain.
3. `docs/features/<feature>.md` — only the features in scope.
4. `docs/DEVELOPMENT.md` — run and verify commands.
5. `docs/SPEC_MVP_V1.md` — product intent, locked rules and edge cases (Thai). When it disagrees with a feature doc, the feature doc describes what the code does today.

`apps/web/AGENTS.md` is written by `next dev`: Next.js 16 differs from older versions; read `apps/web/node_modules/next/dist/docs/` before changing web code.

## 2. Ask the user BEFORE

- Deleting or renaming files, routes, tables, columns, job types.
- Editing an applied migration. Add a new `00000N_*.sql` instead.
- Changing a locked rule in `SPEC_MVP_V1.md` §1 (reply quota, reply-token age, grace window, PDPA handling, no receipt numbers).
- Config changes (`.env*`, `docker-compose.yml`, `Makefile`, `next.config.ts`), new dependencies.
- Any command that drops or resets data (`migrate down`, `DROP`, `TRUNCATE`).
- Pushing to the remote.

## 3. Task procedure

1. Find the domain(s) in `docs/DOMAIN_MAP.md`.
2. List impacted files and why.
3. Multi-domain or schema change → post a plan and wait for approval.
4. Implement → verify (`docs/DEVELOPMENT.md` §3) → update docs (§5 here) → summarize changes and risks.

## 4. Rules

**Tenancy**
- Every tenant table has `village_id NOT NULL`. Every query on tenant data filters by `village_id`.
- New child tables reference parents with composite FKs `(village_id, parent_id)` → parent `UNIQUE (village_id, id)`.
- Dashboard routes under `/villages/:villageId` must go through `villageAccess` (returns 404 for other tenants, never 403).

**Money**
- Never use float for ledger math. Use `dbx.Satang` (int64). Read `(col * 100)::bigint`, write `$n::numeric` with `Satang.String()`.
- Slip state changes to `MATCHED` only through `reconcile.Finalize` inside a transaction that locked the slip (`reconcile.Lock`).
- `monthly_dues.amount_paid` is updated in the same transaction as each `payment_allocations` row.

**LINE**
- Verify `x-line-signature` on the raw body before decoding events.
- Reply tokens live only in job payloads, never in PostgreSQL. Check age with the event timestamp (`REPLY_MAX_TOKEN_AGE_SECONDS`). Never retry a reply. Strip the token from delayed retries.
- Every reply goes through `Processor.reply` (quota guard + age check). No direct `line.Client.Reply` calls.
- Do not store chat text. Only house-number candidates, in Redis, with TTL.

**PII and secrets**
- Sender account names: encrypt with `secure.Cipher`, match with `secure.Hasher`. Do not log them.
- Channel secrets are AES-GCM encrypted in `line_channels.channel_secret_enc`.
- Request logs record method, route and status only.
- Secrets come from env. Never commit `.env`.

**Security**
- SQL through pgx with placeholders only. No string-built SQL from input.
- Browser write routes need a session (`auth.Require`) and an allowed `Origin` (`auth.OriginGuard`).
- Webhook route stays outside cookie/Origin middleware; it is authenticated by signature.

## 5. Docs upkeep (same task as the code change)

- Feature behavior, files, routes or schema changed → update `docs/features/<feature>.md` and its "Synced with code" date.
- New table, route, job type or package → `docs/DOMAIN_MAP.md`.
- New feature or status change → feature index in `docs/PROJECT_CONTEXT.md`.
- New env var → `.env.example` and the env table in `docs/DEVELOPMENT.md`.
- Locked-rule change (approved by the user) → `docs/SPEC_MVP_V1.md` §1.
- New feature docs go in `docs/features/`. Ask before adding other `.md` files.
