# Slip matching

> Synced with code: 2026-12-14.

## Purpose

Decide which house (or houses) a verified slip pays for, using what residents already do in the group: type a house number before or after the slip, reply to the bot, or simply be a known sender.

## Files

| Layer | Path |
|---|---|
| Candidate parser, house directory | `apps/api/internal/matching/housetext.go` |
| 3-layer decision, alias read/write, name normalize/mask | `apps/api/internal/matching/engine.go` |
| Redis text context | `apps/api/internal/matching/context.go` |
| Slip state machine, `Finalize` | `apps/api/internal/reconcile/reconcile.go` |
| Grace-window job | `apps/api/internal/worker/match.go` |
| Text job | `apps/api/internal/worker/text.go` |

## House numbers in chat

`ExtractCandidates(text)`:
- converts Thai digits, finds runs `\d+(/\d+)*`
- skips numbers after ซอย, ซ., ถนน, ถ., หมู่, ม., โทร, tel, เบอร์, ชั้น, ห้อง
- skips numbers before บาท, ฿, thb, เดือน, งวด, ปี, คน, ครั้ง, โมง, น., นาที
- skips numbers touching `,` or a decimal point, and parts longer than 5 digits
- keeps at most 10

`Directory.Resolve(candidates)` against active houses:
1. exact `house_no_key` ("99/12")
2. for "a/b" with no exact hit, retry with "b"
3. `sub_no_key` (the part after the last "/"): one house → match, several → `Ambiguous`

## Layers (`matching.Decide`)

| Order | Layer | Input | Rule |
|---|---|---|---|
| 1 | `text` | unused candidates from the same user in the same group, from `event − MATCH_TEXT_LOOKBACK_SECONDS` to now | wins when present; may name several houses; ambiguous → no match |
| 2 | `line_user` | `house_aliases` type `line_user_id` | exactly one house; if several, intersect with layer 3 and accept a single result |
| 3 | `sender_name` | `house_aliases` type `sender_name`, key = hex HMAC of the normalized sender name | exactly one house |

Messages used by a text-layer match are added to `mctx:…:used`, so the same resident's next slip does not reuse them.

## Timeline

- **Grace window:** after verification, `slip:match` is scheduled at `event time + grace` (village `match_grace_seconds` or `MATCH_GRACE_SECONDS`, default 20 s). If the context already has candidates, it runs immediately.
- **`slip:match`:** lock the slip; if no longer `AWAITING_TEXT`, stop. Otherwise decide:
  - match → `Finalize` (silent)
  - no match → `PENDING_HOUSE` with `house_unknown` or `house_ambiguous`, then ask in the group with the image's reply token if the token is ≤ `REPLY_MAX_TOKEN_AGE_SECONDS` (50 s) old. On success store `asked_at` and `ask_message_id` (id from the Reply API).
- **`line:text`:** resolve the candidates; skip if none or ambiguous. Open slips (`AWAITING_TEXT`, `PENDING_HOUSE`) are found by:
  - `quotedMessageId` equal to a slip's `line_message_id` or `ask_message_id` (any user), or
  - same group and user, event time within `[text − MATCH_FOLLOWUP_WINDOW_SECONDS, text + MATCH_TEXT_LOOKBACK_SECONDS]`.

  Each is finalized with layer `text`. If the bot had asked, it replies with the text's reply token: a confirmation, or "admin will review" when a multi-house split did not add up.

## State machine (`slip_transactions.match_status`)

```
AWAITING_VERIFY → AWAITING_TEXT → MATCHED
                              ↘ PENDING_HOUSE → MATCHED (text | admin) / REJECTED (admin)
                              ↘ NEEDS_REVIEW  → MATCHED (admin) / REJECTED (admin)
AWAITING_VERIFY → REJECTED (duplicate | fake | wrong account) / NEEDS_REVIEW (provider issues)
```

`reconcile.Finalize` is the only path to `MATCHED`. It requires `verify_status = verified`, a positive amount, and an open status; otherwise `ErrNotOpen`. It runs inside the caller's transaction after `reconcile.Lock` (`SELECT … FOR UPDATE`), so the match job, the text job and an admin cannot double-book.

## Alias memory

- Text-layer match on one house → learn `line_user_id` and `sender_name` with `source = auto_text`.
- Admin resolve on one house → learn what the admin ticked, `source = admin_confirmed`.
- Existing alias → `hit_count + 1`, `last_seen_at = now`, source upgraded to `admin_confirmed` (never downgraded).
- Alias-layer matches and multi-house matches do not create aliases.
- `display_hint` stores a masked name (`สมชาย ใ***`); the plain name is never stored in aliases.

## Gaps

- Parser rules come from guesses about Thai chat; tune them with real group samples per village.
- The text layer uses the union of all recent unused candidates from the user. Two different numbers become a multi-house claim and fall back to the split rule.
- Changing `PII_HASH_KEY` makes all `sender_name` aliases unusable.
