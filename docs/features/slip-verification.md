# Slip verification

> Synced with code: 2026-12-14. Tested against mocks only.

## Purpose

Turn a group image into a verified bank transfer for the right village, spending money on the EasySlip API only for real, non-duplicate slips.

## Files

| Layer | Path |
|---|---|
| Job handler | `apps/api/internal/worker/image.go` |
| QR scan, payload filter, TLV parser | `apps/api/internal/slip/qr.go` |
| EasySlip v2 client | `apps/api/internal/slip/easyslip.go` |
| LINE content + token | `apps/api/internal/line/client.go` |
| Object storage | `apps/api/internal/storage/storage.go` |
| PII crypto | `apps/api/internal/secure/secure.go` |

## Pipeline (`line:image`)

1. Load village and channel. If a slip row already exists for this `webhook_event_id`, resume: `pending`/`bank_pending` → continue verifying with `payload` from the retry job; `AWAITING_TEXT` → re-enqueue the match job; anything else → done.
2. Get a stateless channel access token (`POST /oauth2/v3/token`, cached 12 min, singleflight per channel).
3. Download `GET api-data.line.me/v2/bot/message/{id}/content` (≤ `LINE_CONTENT_MAX_BYTES`). 404/410 → event `failed / content_gone`, no retry.
4. `GozxingScanner.Scan`: decode JPEG/PNG/GIF/WebP, read the QR (TRY_HARDER). Reject when not alphanumeric, shorter than 20 or longer than 128, or starting with `000201` (PromptPay/EMV payment QR). No QR → event `ignored / no_qr`, nothing stored, no API call.
5. Upload the image to storage (`storage.SlipKey`).
6. `INSERT slip_transactions` (`verify_status = pending`, `match_status = AWAITING_VERIFY`, `qr_payload_hash = SHA-256(payload)`, `quote_token`, `line_user_id`, `storage_key`).
7. Free duplicate check: an earlier verified slip with the same payload hash, or with `trans_ref` equal to `TransRefFromPayload(payload)`.
8. `POST {EASYSLIP_BASE_URL}/v2/verify/bank` with `{payload, matchAccount: true, checkDuplicate: true, remark: village.code}`.
9. Receiver check: `matchedAccount` (bank code + digits of `bankNumber`) must be an active row in `village_bank_accounts` of this village.
10. Save the result. Sender name → `sender_name_enc` (AES-GCM) and `sender_name_hash` (HMAC of the normalized name). Concurrent duplicate → unique violation on `trans_ref` → duplicate path.
11. Verified → `AWAITING_TEXT`, schedule `slip:match` (see `slip-matching.md`).

## Outcomes

| Case | verify_status | match_status / review_reason | Group reply |
|---|---|---|---|
| verified, account matches | `verified` | `AWAITING_TEXT` | none |
| verified, `matchedAccount` null or another village's | `account_mismatch` | `REJECTED / account_mismatch` | wrong-account warning |
| duplicate (pre-check or `trans_ref` conflict) | `duplicate`, `duplicate_of_id` set | `REJECTED / duplicate_slip` | duplicate warning |
| `SLIP_NOT_FOUND`, `VALIDATION_ERROR`, `INVALID_PAYLOAD`, `QRCODE_NOT_FOUND` | `not_found` | `REJECTED / slip_not_found` | not-found warning |
| `SLIP_PENDING` (Bangkok Bank, under ~5 min) | `bank_pending` | retried after `BANK_PENDING_RETRY_DELAY`, up to `BANK_PENDING_MAX_TRIES`; then `NEEDS_REVIEW / bank_pending_timeout` | none |
| `QUOTA_EXCEEDED` | `error` | `NEEDS_REVIEW / provider_quota_exceeded`, error log | none |
| `SLIP_EXPIRED` | `error` | `NEEDS_REVIEW / slip_expired` | none |
| other provider code | `error` | `NEEDS_REVIEW / verify_error:<code>` | none |
| 429, 5xx, network | unchanged | asynq retry with backoff | none |

Warnings quote the slip image (`quoteToken`) and go through `Processor.reply` (age + quota checks).
Retry jobs for `SLIP_PENDING` carry the QR `payload` and never carry a reply token.
EasySlip `isDuplicate = true` with no local row means our own earlier attempt crashed before saving; the slip is accepted and a warning logged.

## External contract (EasySlip v2)

Response fields used: `data.isDuplicate`, `data.matchedAccount.{bank.code, bankNumber, nameTh}`, `data.amountInSlip`, `data.rawSlip.{transRef, date, amount.amount, sender, receiver}`. Error body `{success:false, error:{code, message}}`; codes are upper-cased before comparison. Receiver account numbers in `rawSlip` are masked, which is why matching relies on `matchedAccount`.

## Setup requirement

Each village's receiving account must be registered in EasySlip under the platform API key (`POST /v2/bank-accounts`) and in `village_bank_accounts`. `(bank_code, account_number)` is unique across the platform because `matchedAccount` has no id.

## Gaps

- `TransRefFromPayload` assumes tag 00 → sub-tag 02 holds the reference. Unverified on real slips; the payload-hash check still works.
- Admins cannot re-run verification for `NEEDS_REVIEW` slips that never verified; they can only reject them.
- gozxing may miss QRs in low-quality or screen-photographed images. Track the `no_qr` rate in production.
