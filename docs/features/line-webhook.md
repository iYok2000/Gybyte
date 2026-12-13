# LINE webhook ingestion

> Synced with code: 2026-12-14.

## Purpose

One endpoint receives webhooks for every village's LINE OA, authenticates them, drops duplicates, and turns relevant events into async jobs. It answers 200 after DB and Redis work only.

## Files

| Layer | Path |
|---|---|
| HTTP handler | `apps/api/internal/webhook/handler.go` |
| LINE types, signature | `apps/api/internal/line/webhook.go` |
| Job types, enqueuer | `apps/api/internal/tasks/tasks.go` |
| Channel lookup | `apps/api/internal/tenant/tenant.go` (`ChannelByBotUserID`, `ActiveGroup`) |
| Candidate extraction | `apps/api/internal/matching/housetext.go` (`ExtractCandidates`) |
| Text context | `apps/api/internal/matching/context.go` |

## API

`POST /api/v1/webhooks/line`. No cookie or Origin middleware; authenticated by `x-line-signature`.

| Condition | Response |
|---|---|
| body > `WEBHOOK_MAX_BODY_BYTES` (1 MB) | 413 |
| no `destination` / bad JSON | 400 |
| `destination` not in `line_channels.bot_user_id` | 404 |
| signature mismatch | 401 |
| channel `disabled` | 200, nothing done |
| any event fails to record/enqueue | 500 (LINE redelivers if enabled) |
| otherwise | 200 |

## Flow

1. Read the raw body with a size limit.
2. Decode only `destination`, load the channel, decrypt its secret.
3. `VerifySignature`: `hmac.Equal(base64decode(header), HMAC-SHA256(secret, rawBody))`.
4. Decode events. Skip `mode = standby` and events without `webhookEventId`.
5. `INSERT INTO webhook_events … ON CONFLICT (webhook_event_id) DO NOTHING`. Not inserted → redelivery → skip.
6. Route:

| Event | Condition | Result |
|---|---|---|
| any | source not a group | `ignored / not_a_group` |
| `join` | | enqueue `line:join` (reply token kept for the PDPA notice) |
| `leave` | | enqueue `line:leave` (reply token dropped) |
| `message`, `messageEdited` | group not in `line_groups` with `status = active` | `ignored / group_not_registered` |
| image | edited | `ignored / edited_image` |
| image | `contentProvider.type != line` | `ignored / external_content` |
| image | | enqueue `line:image` |
| text | no house-number candidate | `ignored / irrelevant_text` (text discarded) |
| text | has candidates | write candidates to Redis context, enqueue `line:text` (deadline 10 min) |
| other | | `ignored / event_type` or `message_type` |

7. If routing fails, delete the `webhook_events` row and return 500 so a redelivery can succeed.

## Data written

`webhook_events`: ids, types, group/user/message ids, event time, redelivery flag, `status ∈ {queued, processed, ignored, failed}`, `status_reason`. No message text. Workers set `processed`/`ignored`/`failed` later.

Job payloads (`tasks.Event`) carry `reply_token`, `quote_token` and `event_time_ms`. They exist only in Redis.

## Behavior notes

- Group text is reduced to candidates (e.g. `["99/12"]`) before anything is stored. The context entry also keeps `messageId`, time and `quotedMessageId`.
- Groups become active only through the `join` job (see `tenant-onboarding.md`) or `cmd/seed -group-id`.
- 1:1 chats with the OA are ignored in MVP v1.

## Gaps

- Crash between steps 5 and 6 loses the event (row stays `queued`). No sweeper yet.
- Channel lookup hits PostgreSQL on every request; no in-process cache.
