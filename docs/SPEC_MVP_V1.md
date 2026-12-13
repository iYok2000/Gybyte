# SPEC MVP v1: Multi-Tenant Village Fee & Slip Reconciliation SaaS

สถานะ: MVP v1, ใช้เป็น single source of truth สำหรับคนและ AI coding agent
อัปเดตล่าสุด: 2026-12-14

## 0. สรุปสั้น

ลูกบ้านส่งรูปสลิปค่าส่วนกลางในกลุ่ม LINE ของหมู่บ้านเหมือนเดิม LINE OA ของหมู่บ้านอยู่ในกลุ่มและทำงานเบื้องหลัง:

1. รับรูปผ่าน webhook กลางตัวเดียวสำหรับทุกหมู่บ้าน
2. สแกน QR ในรูปเองก่อน ถ้าไม่มี QR สลิปจะเงียบและไม่เสียค่า API
3. เช็คสลิปซ้ำใน PostgreSQL แล้วค่อยตรวจกับ EasySlip v2
4. จับคู่สลิปกับบ้านเลขที่ 3 ชั้น แล้วตัดยอดเข้า `monthly_dues` ผ่าน `payment_allocations`
5. ตอบในกลุ่มเฉพาะเมื่อจำเป็น และหยุดตอบเองเมื่อโควตา Reply API ใกล้หมด
6. แอดมินใช้ dashboard ดูสถานะรายหลัง จัดการ Yellow Queue และ export Excel

### อยู่นอกขอบเขต MVP v1

- การออกเลขที่ใบเสร็จ (ระบบบันทึกยอดรับและการจัดสรรเท่านั้น)
- ค่าปรับจ่ายล่าช้า, push ทวงค่าส่วนกลาง, สรุปรายวันในกลุ่ม
- หน้า onboarding/ตั้งค่า tenant (ใช้ `cmd/seed` ไปก่อน), หน้าจัดการบ้าน/อัตรา, billing ของแพลตฟอร์ม
- LIFF หรือแอปสำหรับลูกบ้าน
- 1 หมู่บ้านหลาย LINE OA (MVP ใช้ 1 OA ต่อ 1 หมู่บ้าน, `line_channels.village_id` เป็น UNIQUE)

## 1. กติกาที่ล็อกไว้

### 1.1 LINE Reply API และโควตา (มีผล 1 ก.พ. 2570)

- แต่ละ LINE OA ได้ Reply API ฟรี 25,000 ข้อความต่อเดือน ไม่ทบเดือน ส่วนที่เกินต้องซื้อ Unlimited 5,000 บาท/เดือนผ่าน Agency Partner บน AGP ไม่มีค่าย้ายบัญชี และรายชื่อ Agency ยังรอประกาศ ([สรุปประกาศ](https://www.relevantaudience.com/social-media-marketing/line-reply-api-25000-free-messages-agency-global-platform/))
- LINE ยังไม่ประกาศว่าการตอบในกลุ่มนับอย่างไร ระบบจึงคิดต้นทุนต่อการตอบ 1 ครั้งเป็น `จำนวนข้อความ × multiplier`
  - multiplier มาจาก `villages.reply_group_multiplier` ถ้าไม่ได้ตั้งจะใช้ env `REPLY_GROUP_MULTIPLIER` (default `1`)
  - ห้าม hardcode ตัวคูณในโค้ด
- Degrade mode: ระบบจะปฏิเสธการตอบเมื่อ `units_used + cost > floor(REPLY_MONTHLY_LIMIT × threshold)`
  - threshold มาจาก `villages.reply_degrade_threshold` ถ้าไม่ได้ตั้งจะใช้ `REPLY_DEGRADE_THRESHOLD` (default `0.80`)
  - ระหว่าง degrade ระบบยังบันทึกสลิปตามปกติ แค่ไม่ตอบในกลุ่ม
- เดือนของโควตานับตาม `QUOTA_TIMEZONE` (default `Asia/Bangkok`) เพราะ LINE ยังไม่ระบุ timezone ของรอบเดือน
- สลิปที่ถูกต้องจะบันทึกเงียบ ระบบตอบเฉพาะ 4 กรณี:
  - สลิปซ้ำ
  - ธนาคารไม่พบรายการ (สลิปปลอม)
  - โอนผิดบัญชี
  - จับคู่บ้านไม่ได้ (บอทถามกลับ)
- นอกจากนี้ระบบตอบยืนยันหลังลูกบ้านตอบคำถามของบอท และโพสต์ประกาศ PDPA ครั้งแรกเมื่อบอทเข้ากลุ่ม

### 1.2 replyToken และ grace window

- `replyToken` ใช้ได้ครั้งเดียวและหมดอายุประมาณ 1 นาที ระบบส่ง token ไปกับ payload ของ job ใน Redis คู่กับ timestamp ของ event เท่านั้น ไม่เคยเขียนลง PostgreSQL
- ก่อนใช้ token ทุกครั้งต้องเช็คว่า `now - event.timestamp <= REPLY_MAX_TOKEN_AGE_SECONDS` (50 วินาที) ถ้าเกินให้ข้ามการตอบ
- ห้าม retry การ reply แม้จะเกิด timeout เพราะข้อความอาจส่งไปแล้ว
- job ตรวจสลิปที่ถูก retry (เช่น `SLIP_PENDING`) จะถูกลบ reply token ออกเสมอ
- Grace window: ระบบรอข้อความที่ลูกบ้านพิมพ์ตามสลิปเป็นเวลา `MATCH_GRACE_SECONDS` (default 20 วินาที) นับจาก event timestamp
  - ถ้ายังจับคู่ไม่ได้และ token ของรูปมีอายุไม่เกิน 50 วินาที ระบบจะตอบถามด้วย token ของรูปนั้นและ quote รูปด้วย `quoteToken`
  - ถ้า token เกินอายุแล้ว สลิปจะเข้าสถานะ `PENDING_HOUSE` โดยไม่ตอบ
- เมื่อลูกบ้านพิมพ์บ้านเลขที่ตามมา ระบบใช้ `replyToken` ของข้อความนั้นตอบยืนยัน และเก็บ `quote_token` ของรูปไว้ใน DB ให้ dashboard อ้างอิง
- config บังคับว่า `MATCH_GRACE_SECONDS < REPLY_MAX_TOKEN_AGE_SECONDS` และค่าที่ตั้งรายหมู่บ้านต้องอยู่ระหว่าง 0–45 วินาที

### 1.3 QR pre-scan และ EasySlip v2

1. ดาวน์โหลดรูปจาก `GET https://api-data.line.me/v2/bot/message/{messageId}/content` ขนาดไม่เกิน `LINE_CONTENT_MAX_BYTES`
2. ถอด QR ฝั่ง Go ด้วย `gozxing` (อยู่หลัง interface `slip.QRScanner`)
   - ระบบตัด payload ที่ไม่ใช่สลิปทิ้ง ได้แก่ URL, PromptPay `000201…`, payload ที่ไม่ใช่ alphanumeric และ payload ที่ยาวผิดปกติ
   - ถ้าไม่พบ QR สลิป ระบบจะบันทึก `webhook_events.status = ignored/no_qr` และไม่เก็บรูป
3. อัปโหลดรูปลง S3/R2 ทันทีที่พบ QR (`villages/{village}/slips/{yyyy}/{mm}/{messageId}.{ext}`)
4. เช็คสลิปซ้ำโดยไม่เสียค่า API: หา slip ที่ตรวจแล้วซึ่งมี `qr_payload_hash` เดียวกัน หรือมี `trans_ref` ตรงกับที่ parse ได้จาก TLV ของ QR
5. เรียก `POST https://api.easyslip.com/v2/verify/bank` ด้วย `{payload, matchAccount: true, checkDuplicate: true, remark: village.code}` ([docs](https://document.easyslip.com/en/v2/verify/bank/payload))
6. ตรวจบัญชีผู้รับ
   - EasySlip ปิดเลขบัญชีผู้รับใน `rawSlip` บางส่วน ระบบจึงเทียบเองไม่ได้ และใช้ `matchedAccount` แทน
   - `matchedAccount` ไม่มี id ระบบจึงหาบัญชีจาก `(bank.code, digits(bankNumber))` ใน `village_bank_accounts` ซึ่งต้องเป็นของหมู่บ้านเดียวกับกลุ่มที่สลิปเข้ามา
   - ถ้า `matchedAccount` เป็น null หรือเป็นบัญชีของหมู่บ้านอื่น ให้ถือเป็นโอนผิดบัญชี
   - คู่ `(bank_code, account_number)` จึงต้อง UNIQUE ทั้งแพลตฟอร์ม และบัญชีของทุกหมู่บ้านต้องลงทะเบียนใน EasySlip ภายใต้ API key ของแพลตฟอร์ม (`POST /v2/bank-accounts`)

การจัดการผลจาก EasySlip:

| ผลลัพธ์ | verify_status | match_status | ตอบในกลุ่ม |
|---|---|---|---|
| สำเร็จ บัญชีตรง | `verified` | `AWAITING_TEXT` แล้วเข้า matcher | ไม่ตอบ |
| สำเร็จ แต่บัญชีไม่ตรง | `account_mismatch` | `REJECTED` | ตอบ |
| เจอซ้ำใน DB (ก่อนเรียก API หรือชน UNIQUE `trans_ref`) | `duplicate` (+`duplicate_of_id`) | `REJECTED` | ตอบ |
| `SLIP_NOT_FOUND`, `VALIDATION_ERROR`, `INVALID_PAYLOAD` | `not_found` | `REJECTED` | ตอบ |
| `SLIP_PENDING` (BBL ไม่เกิน 5 นาที) | `bank_pending` | retry ทุก `BANK_PENDING_RETRY_DELAY` × `BANK_PENDING_MAX_TRIES` ครั้ง แล้วไป `NEEDS_REVIEW` | ไม่ตอบ |
| `QUOTA_EXCEEDED` | `error` | `NEEDS_REVIEW` (`provider_quota_exceeded`) และ log error | ไม่ตอบ |
| `SLIP_EXPIRED` หรือ error อื่นที่ retry ไม่ได้ | `error` | `NEEDS_REVIEW` | ไม่ตอบ |
| 429, 5xx, network error | ไม่เปลี่ยน | asynq retry พร้อม backoff | ไม่ตอบ (token จะหมดอายุเอง) |

กรณี `isDuplicate = true` จาก EasySlip แต่ไม่มีแถวใน DB: เกิดจาก attempt ก่อนหน้าของเราเองที่ crash ก่อนบันทึก (EasySlip นับซ้ำภายใน branch เดียวกัน) ระบบจึงรับเป็นสลิปที่ตรวจแล้วและเขียน warning ลง log

### 1.4 Storage, PDPA และ scope

- เก็บรูปสลิปใน bucket ที่ไม่เปิด public dashboard ใช้ presigned URL อายุ 10 นาที
- ข้อความแชท:
  - ข้อความที่ไม่มีเลขที่น่าจะเป็นบ้านเลขที่จะถูกทิ้งตั้งแต่ webhook (`ignored/irrelevant_text`) และไม่ถูกเก็บที่ใด
  - ข้อความที่มีเลขจะถูกเก็บเฉพาะ candidate (เช่น `["99/12"]`) ใน Redis ตาม `TEXT_CONTEXT_TTL` (10 นาที) และใน payload ของ job ไม่เก็บตัวข้อความ
- `webhook_events` เก็บเฉพาะ metadata (ประเภท, id, เวลา, สถานะ) ไม่มีข้อความ
- ชื่อบัญชีผู้โอนถือเป็น PII
  - `slip_transactions.sender_name_enc` เข้ารหัส AES-256-GCM ด้วย `DATA_ENCRYPTION_KEY`
  - `sender_name_hash` = HMAC-SHA256 ด้วย `PII_HASH_KEY` ของชื่อที่ normalize แล้ว
  - `house_aliases` เก็บแค่ hash กับชื่อที่ปิดบางส่วน (`สมชาย ใ***`)
- `channel_secret` ของแต่ละ OA เก็บแบบเข้ารหัส AES-256-GCM
- ประกาศแจ้งเรื่องบอท: เมื่อบอทได้ event `join` ระบบจะตอบ `villages.bot_notice_text` (หรือข้อความ default) 1 ครั้ง และบันทึก `line_groups.notice_sent_at`
- ระบบไม่ออกเลขที่ใบเสร็จ
- Auth: อีเมล + รหัสผ่าน (bcrypt cost 12) Go เป็นคนออก session cookie แบบ `HttpOnly; SameSite=Lax; Secure` (production)

## 2. สถาปัตยกรรม

```
LINE Platform ──webhook──► apps/api  cmd/api  POST /api/v1/webhooks/line
                                   │  1 read raw body (≤ 1 MB)
                                   │  2 destination → line_channels (bot_user_id) → village
                                   │  3 verify x-line-signature (HMAC-SHA256, channel secret)
                                   │  4 INSERT webhook_events ON CONFLICT (webhook_event_id) DO NOTHING
                                   │  5 enqueue asynq task (TaskID = webhookEventId) → 200 OK
                                   ▼
                               Redis (asynq queue "line", text context, token cache, login rate limit)
                                   │
                         cmd/worker (asynq server)
             line:image ─► LINE content → QR scan → S3/R2 → dedupe → EasySlip → schedule slip:match
             line:text  ─► resolve houses → finalize open slips → confirm reply (if bot had asked)
             slip:match ─► 3-layer matcher → MATCHED | PENDING_HOUSE (+ ask reply)
             line:join / line:leave ─► line_groups, PDPA notice
                                   │
                               PostgreSQL
                                   ▲
apps/web (Next.js 16) ──rewrite /api/v1/*──► cmd/api dashboard routes (session cookie)
```

### 2.1 โครงสร้างโฟลเดอร์

```
gybyte/
├── docker-compose.yml          # postgres:17, redis:7, minio, migrate (profile tools)
├── Makefile                    # up, migrate-up, seed, api, worker, web, build, lint
├── .env.example
├── AGENT.md                    # จุดเริ่มต้นสำหรับคน/agent: ลำดับการอ่านและกฎ
├── docs/
│   ├── SPEC_MVP_V1.md          # เอกสารนี้ (เจตนาและกติกา)
│   ├── PROJECT_CONTEXT.md      # สิ่งที่มีอยู่จริง + feature index + known gaps
│   ├── DOMAIN_MAP.md           # ตาราง/route/job/Redis key ต่อ domain
│   ├── DEVELOPMENT.md          # วิธีรันและตรวจสอบ
│   └── features/               # เอกสารรายฟีเจอร์ (ตรงกับโค้ด)
├── apps/api/                   # Go module github.com/iYok2000/gybyte/apps/api
│   ├── cmd/api/                # HTTP server
│   ├── cmd/worker/             # asynq worker
│   ├── cmd/seed/               # สร้าง org/user/village/บัญชี/อัตรา/บ้าน/channel/group
│   ├── migrations/000001_init_mvp_v1.{up,down}.sql
│   └── internal/
│       ├── app/                # wiring, router
│       ├── config/             # env → Config
│       ├── platform/           # pgxpool, redis, slog
│       ├── secure/             # AES-GCM, HMAC, random token
│       ├── dbx/                # Querier, InTx, Satang (เงินเป็นสตางค์ int64)
│       ├── tenant/             # village settings (override/default), channel credentials
│       ├── line/               # webhook types, signature, client (token v3, content, reply)
│       ├── webhook/            # handler ของ endpoint กลาง
│       ├── tasks/              # ชนิด job + payload + enqueuer
│       ├── slip/               # QRScanner (gozxing), TransRef TLV parser, EasySlip v2 verifier
│       ├── storage/            # S3/R2/MinIO (minio-go)
│       ├── matching/           # parse บ้านเลขที่, directory, context store, 3-layer Decide, alias
│       ├── ledger/             # monthly_dues, allocation rules
│       ├── reconcile/          # state machine ของ slip_transactions + Finalize
│       ├── quota/              # Reply API quota guard
│       ├── worker/             # handlers ของ job
│       ├── auth/               # login, session, OriginGuard, RBAC ระดับหมู่บ้าน
│       ├── dashboard/          # summary, review queue, resolve/reject, xlsx export
│       └── audit/              # audit_logs
└── apps/web/                   # Next.js 16 App Router + Tailwind v4
    ├── proxy.ts                # ไม่มี cookie → /login (optimistic)
    ├── next.config.ts          # rewrite /api/v1/* → API_ORIGIN
    ├── lib/api.ts              # fetch client + types + formatters
    ├── components/             # top-bar, village-nav
    └── app/
        ├── login/
        └── dashboard/
            ├── page.tsx                    # เลือกหมู่บ้าน
            └── [villageId]/
                ├── page.tsx                # สถานะรายเดือน + ออกยอด + Export Excel
                └── review/                 # Yellow Queue
```

## 3. ฐานข้อมูล

ไฟล์: `apps/api/migrations/000001_init_mvp_v1.up.sql` (golang-migrate)

หลักการ:
- ทุกตารางของ tenant มี `village_id NOT NULL`
- ตารางแม่มี `UNIQUE (village_id, id)` และตารางลูกอ้างอิงด้วย composite FK `(village_id, x_id)` ทำให้ DB ไม่ยอมให้แถวหนึ่งชี้ไปข้อมูลของหมู่บ้านอื่น แม้โค้ดจะส่ง id ผิด
- สถานะใช้ `text + CHECK` เพิ่มค่าได้โดยไม่ต้อง `ALTER TYPE`
- เงินเป็น `numeric(12,2)` ฝั่ง Go อ่านด้วย `(col*100)::bigint` และไม่ใช้ float ในบัญชี

| ตาราง | หน้าที่ | Key / Constraint สำคัญ |
|---|---|---|
| `organizations` | นิติบุคคลเดี่ยว หรือบริษัทรับบริหาร | `kind ∈ {single_village, management_company}` |
| `users` | ผู้ใช้ dashboard | `email citext UNIQUE`, `org_role ∈ {owner, admin, staff}` |
| `user_sessions` | session | `token_hash UNIQUE` (SHA-256 ของ cookie) |
| `villages` | หมู่บ้าน + ค่าที่ override รายหมู่บ้าน | `UNIQUE (organization_id, code)`; `reply_group_multiplier`, `reply_degrade_threshold`, `match_grace_seconds`, `bot_notice_text` |
| `village_members` | สิทธิ์ของ staff รายหมู่บ้าน | PK `(village_id, user_id)`, `role ∈ {manager, viewer}` |
| `village_bank_accounts` | บัญชีรับเงิน | `UNIQUE (bank_code, account_number)` ทั้งแพลตฟอร์ม |
| `line_channels` | LINE OA ของหมู่บ้าน | `village_id UNIQUE`, `bot_user_id UNIQUE` (destination), `channel_secret_enc` |
| `line_groups` | กลุ่มที่บอทอยู่ | `UNIQUE (line_channel_id, group_id)`, `status`, `notice_sent_at` |
| `webhook_events` | กัน event ซ้ำ + metadata | `webhook_event_id UNIQUE` |
| `fee_schedules` | อัตราค่าส่วนกลาง | `method ∈ {per_sq_wah, flat}`, `rate`, `is_default`, `effective_from/to` |
| `houses` | บ้าน | `UNIQUE (village_id, house_no_key)`, `sub_no_key`, `area_sq_wah`, `fee_schedule_id` |
| `house_aliases` | Alias Memory | `alias_type ∈ {line_user_id, sender_name}`, `UNIQUE (village_id, alias_type, alias_key, house_id)`, `source ∈ {admin_confirmed, auto_text}` |
| `slip_transactions` | สลิป | `webhook_event_id UNIQUE` (job idempotent), `trans_ref UNIQUE`, `qr_payload_hash`, `storage_key`, `quote_token`, `match_status`, `verify_status`, `ask_message_id` |
| `monthly_dues` | ยอดรายเดือนรายหลัง | `UNIQUE (house_id, period)`, `CHECK amount_paid <= amount_due` |
| `payment_allocations` | สลิป ↔ งวด แบบ many-to-many | `kind ∈ {due, credit}`, `CHECK (kind='due') = (monthly_due_id IS NOT NULL)` |
| `quota_usages` | โควตา Reply API | `UNIQUE (line_channel_id, period)`, `units_used`, `units_limit`, `skipped_count`, `degraded_at` |
| `audit_logs` | การกระทำของแอดมินและระบบ | index `(organization_id, created_at)`, `(village_id, created_at)` |

ยอดของบ้านต่อเดือน:
- `per_sq_wah`: `round(rate × area_sq_wah, 2)`
- `flat`: `rate`

ระบบเลือกอัตราของบ้านตาม `houses.fee_schedule_id` ถ้าไม่มีจะใช้ schedule ที่ `is_default` และมีผลในงวดนั้น

## 4. Webhook (`POST /api/v1/webhooks/line`)

1. อ่าน raw body ด้วย `io.LimitReader(WEBHOOK_MAX_BODY_BYTES + 1)` ถ้าเกินตอบ 413
2. decode เฉพาะ `destination` ถ้าไม่พบ `line_channels.bot_user_id` ตรงกันตอบ 404
3. `hmac.Equal(base64decode(x-line-signature), HMAC-SHA256(channel_secret, rawBody))` ถ้าไม่ตรงตอบ 401
4. channel ที่ `disabled` ตอบ 200 และไม่ทำอะไร
5. สำหรับแต่ละ event (ข้าม `mode = standby`):
   - `INSERT webhook_events … ON CONFLICT (webhook_event_id) DO NOTHING` ถ้าไม่ได้ insert แปลว่าเป็น redelivery ให้ข้าม
   - route ตามประเภท event:

| event | เงื่อนไข | ผล |
|---|---|---|
| ไม่ใช่ group | | `ignored/not_a_group` |
| `join` | | job `line:join` |
| `leave` | | job `line:leave` |
| `message` / `messageEdited` | กลุ่มยังไม่ลงทะเบียนหรือไม่ active | `ignored/group_not_registered` |
| image (`contentProvider.type = line`) | ไม่ใช่ edit | job `line:image` |
| text | มี candidate บ้านเลขที่ | เก็บ candidate ใน Redis แล้วสร้าง job `line:text` |
| text | ไม่มี candidate | `ignored/irrelevant_text` (ทิ้งข้อความ) |
| อื่น ๆ | | `ignored/*` |

   - ถ้า enqueue ล้มเหลว ระบบจะลบแถว `webhook_events` ของ event นั้นแล้วตอบ 500 เพื่อให้ LINE redeliver (ต้องเปิด webhook redelivery ใน console)
6. ตอบ 200 ภายในเวลาที่ใช้ DB/Redis เท่านั้น งานช้าทั้งหมดไปอยู่ใน worker

asynq `TaskID` = `webhookEventId` (หรือ `match:{slipId}`, `{eventId}:retry:{n}`) ทำให้การ enqueue ซ้ำไม่สร้าง job ซ้ำ

Channel access token: ใช้ stateless token จาก `POST https://api.line.me/oauth2/v3/token` (`grant_type=client_credentials`, `client_id`, `client_secret`) ซึ่งมีอายุ 15 นาที
- cache ใน Redis `line:token:{channelId}` 12 นาที (`LINE_TOKEN_CACHE_TTL`)
- ใช้ singleflight ให้ job ที่ทำพร้อมกันขอ token ครั้งเดียว

## 5. Slip Matching Engine

### 5.1 แยกบ้านเลขที่จากข้อความ (`matching.ExtractCandidates`)

- แปลงเลขไทย ๐–๙ เป็นเลขอารบิก
- ดึงชุดตัวเลข `\d+(/\d+)*` แล้วตัดออกในกรณีเหล่านี้:
  - เลขที่ตามหลังคำ ซอย/ซ./ถนน/หมู่/ม./โทร/เบอร์/ชั้น/ห้อง
  - เลขที่ตามด้วย บาท/฿/เดือน/งวด/ปี/คน/ครั้ง/โมง/น./นาที
  - เลขที่ติดจุลภาคหรือจุดทศนิยม
  - ส่วนใดส่วนหนึ่งยาวเกิน 5 หลัก
- เก็บได้สูงสุด 10 candidate ต่อข้อความ

### 5.2 จับกับบ้าน (`Directory.Resolve`)

1. ตรง `house_no_key` เป๊ะ (`99/12`)
2. candidate ที่มี `/` แต่ไม่ตรง ให้ลองเฉพาะเลขหลัง `/`
3. candidate ที่ไม่มี `/` ให้เทียบกับ `sub_no_key` (ลูกบ้านมักพิมพ์ `12` แทน `99/12`)
   - ตรง 1 หลัง ถือว่าจับได้
   - ตรงหลายหลัง ถือว่า `Ambiguous`

### 5.3 สามชั้น (`matching.Decide`)

| ลำดับ | ชั้น | แหล่งข้อมูล | กติกา |
|---|---|---|---|
| 1 | `text` | candidate ของ user เดียวกันในกลุ่มเดียวกัน ตั้งแต่ `event − MATCH_TEXT_LOOKBACK_SECONDS` (120 วินาที) ถึงตอนตัดสิน และยังไม่เคยถูกใช้กับสลิปอื่น | ถ้ามีจะชนะทุกชั้น เป็นชั้นเดียวที่ระบุได้หลายหลัง ถ้า ambiguous จะไม่จับคู่ |
| 2 | `line_user` | `house_aliases(line_user_id)` | จับเมื่อชี้ไป 1 หลังพอดี ถ้าชี้หลายหลัง ให้หาหลังที่ตรงกับชั้น 3 ด้วย ถ้าเหลือ 1 หลังจึงจับ |
| 3 | `sender_name` | `house_aliases(sender_name)` จาก HMAC ของชื่อผู้โอน | จับเมื่อชี้ไป 1 หลังพอดี |

ข้อความที่ใช้ตัดสินสลิปแล้วจะถูกบันทึกใน `mctx:…:used` เพื่อไม่ให้สลิปถัดไปของคนเดิมใช้บ้านเลขที่ซ้ำโดยไม่ตั้งใจ

Alias Memory:
- เมื่อจับคู่ด้วยชั้น `text` ได้ 1 หลัง ระบบจะเรียนรู้ `line_user_id` และ `sender_name` ด้วย `source = auto_text`
- เมื่อแอดมินผูกบ้านจาก Yellow Queue ระบบจะบันทึก alias เป็น `admin_confirmed` ตามช่องที่แอดมินเลือก
- ถ้ามี alias เดิมอยู่แล้ว ระบบจะเพิ่ม `hit_count` และอัปเกรด source เป็น `admin_confirmed` ได้ แต่ไม่ลดระดับลง
- การจับคู่ด้วยชั้น alias ไม่สร้าง alias ใหม่ เพื่อไม่ให้การจับผิดลามต่อ

### 5.4 State machine ของ `slip_transactions.match_status`

```
AWAITING_VERIFY ──verified──► AWAITING_TEXT ──text ระหว่าง grace / alias ตอนหมด grace──► MATCHED
      │                           │
      │                           ├─ไม่รู้บ้าน / ambiguous──► PENDING_HOUSE ──text (≤5 นาที, หรือ quote) / admin──► MATCHED
      │                           └─แบ่งหลายหลังแต่ยอดไม่ตรง──► NEEDS_REVIEW ──admin──► MATCHED | REJECTED
      ├─ซ้ำ / ปลอม / ผิดบัญชี──► REJECTED
      └─bank pending นาน / provider error──► NEEDS_REVIEW ──admin──► REJECTED
```

ทุกการเปลี่ยนสถานะไปเป็น `MATCHED` ทำผ่าน `reconcile.Finalize` ภายใน transaction ที่ lock แถวด้วย `SELECT … FOR UPDATE` ทำให้ job `slip:match`, `line:text` และแอดมินทำงานพร้อมกันได้โดยไม่ตัดยอดซ้ำ ถ้าสถานะไม่ใช่ `AWAITING_TEXT` / `PENDING_HOUSE` / `NEEDS_REVIEW` ระบบจะคืน `ErrNotOpen`

### 5.5 ลำดับเหตุการณ์และ edge case

**A. พิมพ์บ้านเลขที่ก่อนส่งรูป:** ข้อความเก็บใน Redis ตั้งแต่ webhook ตอนรูปตรวจเสร็จ ระบบเห็นว่ามี context แล้วจึงสั่ง `slip:match` ทันที ได้ `MATCHED/text` และไม่ตอบ

**B. ส่งรูปก่อนแล้วพิมพ์ตามภายใน grace:** `line:text` เจอสลิป `AWAITING_TEXT` ของ user เดียวกันใน 5 นาทีล่าสุด จึงเรียก Finalize เงียบ ๆ ส่วน `slip:match` ที่ตั้งเวลาไว้จะเห็นว่าสลิปไม่เปิดแล้วและจบงาน

**C. ส่งรูปอย่างเดียว:**

```
t=0     image event (replyToken R1, quoteToken Q1)
t≈2s    verified → AWAITING_TEXT, schedule slip:match at t=20s
t=20s   matcher: ไม่มี text, alias ไม่ชัด → PENDING_HOUSE
        age(R1)=20s ≤ 50s → reply(R1, "ได้รับสลิปยอด … รบกวนตอบกลับข้อความนี้ด้วยบ้านเลขที่", quote=Q1)
        เก็บ asked_at และ ask_message_id (id ข้อความบอทจาก Reply API)
t=90s   ลูกบ้านพิมพ์ "99/12" (R2) หรือ quote ข้อความบอท/รูป
        line:text → Finalize(text) → MATCHED → reply(R2, "✅ บันทึกยอด … (บ้านเลขที่ 99/12) เรียบร้อยครับ")
```

ถ้า worker ทำงานช้าจน R1 อายุเกิน 50 วินาที ระบบจะไม่ตอบ สลิปค้างเป็น `PENDING_HOUSE` ใน Yellow Queue และยังรอข้อความตามมาได้ 5 นาที

**D. คนส่งสลิปกับคนพิมพ์บ้านเป็นคนละคน:** ถ้าข้อความ quote รูปสลิปหรือคำถามของบอท (`quotedMessageId` ตรง `line_message_id` หรือ `ask_message_id`) ระบบจะผูกให้แม้เป็นคนละ user

**E. โอนจ่ายควบ 2 หลัง** ("99/7 และ 99/8"):
- ถ้ายอดสลิปเท่ากับยอดค้างรวมของทั้งสองหลังจนถึงงวดของสลิป ระบบจะตัดยอดเต็มให้แต่ละหลัง
- ถ้าไม่เท่า สลิปจะเป็น `NEEDS_REVIEW/split_amount_mismatch` และแอดมินต้องใส่ยอดแยกรายหลังเอง (ผลรวมต้องเท่ายอดสลิป)

**F. โอนล่วงหน้าหลายเดือน:**
- ตัดงวดค้างที่เก่าที่สุดก่อนจนถึงงวดของสลิป
- จากนั้นสร้างงวดถัดไปตามอัตราแล้วตัดต่อ ได้ไม่เกิน `MAX_ADVANCE_MONTHS` (12)
- งวดสุดท้ายที่ยอดไม่พอจะเป็น `partial`
- เงินที่เหลือหลังตัดครบจะบันทึกเป็น `payment_allocations.kind = credit`

**G. สลิปซ้ำ:** จับได้ 3 ชั้น
1. hash ของ payload / `trans_ref` ก่อนเรียก API
2. UNIQUE `trans_ref` ตอนบันทึก (กรณีส่งรูปเดียวกันพร้อมกัน)
3. `checkDuplicate` ของ EasySlip

**H. โอนผิดบัญชี:** `matchedAccount` เป็น null หรือเป็นบัญชีของหมู่บ้านอื่น ระบบจะได้ `REJECTED/account_mismatch` และตอบเตือน

**I. ข้อความแก้ไข (`messageEdited`):** ข้อความตัวอักษรที่แก้ไขถูกจัดการเหมือนข้อความใหม่ (มี replyToken ของตัวเอง) ส่วนรูปที่แก้ไขระบบไม่สนใจ

**J. LINE ส่ง webhook ซ้ำ:** `webhook_event_id UNIQUE` กันไว้ที่ HTTP และ `slip_transactions.webhook_event_id UNIQUE` กันอีกชั้นที่ worker

## 6. Quota guard (`internal/quota`)

```
cost    = messages × multiplier
ceiling = floor(REPLY_MONTHLY_LIMIT × threshold)          # 25,000 × 0.80 = 20,000
UPDATE quota_usages SET units_used = units_used + cost, reply_count = reply_count + 1
 WHERE line_channel_id = $1 AND period = $2 AND units_used + cost <= ceiling
 → 1 row: ส่งได้ / 0 row: degrade (skipped_count += 1, degraded_at = COALESCE(degraded_at, now()))
```

- ระบบจองโควตาก่อนเรียก Reply API
- ถ้า LINE ตอบ error (4xx/5xx = ไม่ได้ส่ง) ระบบคืนโควตา ถ้าเป็น network timeout ระบบไม่คืน เพราะข้อความอาจส่งไปแล้ว
- Dashboard แสดง `units_used / ceiling` และแจ้งเมื่อ degrade
- ถ้า LINE ยืนยันว่าการตอบในกลุ่มนับตามจำนวนสมาชิก ให้ตั้ง `villages.reply_group_multiplier` เป็นจำนวนสมาชิกโดยประมาณของกลุ่ม

## 7. Dashboard API (ทั้งหมดอยู่ใต้ `/api/v1`, ต้องมี session)

State-changing request ทุกตัวต้องมี `Origin` อยู่ใน `ALLOWED_ORIGINS` ถ้าไม่ตรงตอบ 403 `bad_origin`

| Method | Path | สิทธิ์ | หน้าที่ |
|---|---|---|---|
| POST | `/auth/login` | public | `{email, password}` → Set-Cookie จำกัด 10 ครั้ง/15 นาที ต่อ IP+อีเมล |
| POST | `/auth/logout` | | ลบ session |
| GET | `/auth/me` | session | ข้อมูลผู้ใช้ |
| GET | `/villages` | session | หมู่บ้านที่เข้าถึงได้ + role |
| GET | `/villages/:id/summary?period=YYYY-MM` | viewer | สถานะรายหลัง (green/yellow/red), ยอดรวม, จำนวน Yellow Queue, โควตา |
| GET | `/villages/:id/houses` | viewer | รายชื่อบ้านให้ UI เลือก |
| GET | `/villages/:id/review-queue?status=open\|rejected` | viewer | สลิป `PENDING_HOUSE` + `NEEDS_REVIEW` (หรือ `REJECTED`) พร้อม presigned URL ของรูปและชื่อผู้โอนที่ถอดรหัสแล้ว |
| POST | `/villages/:id/slips/:slipId/resolve` | manager | `{allocations:[{house_id, amount?}], save_line_user_alias, save_sender_name_alias}` ถ้ามีหลายหลังต้องใส่ `amount` ทุกหลังและผลรวมต้องเท่ายอดสลิป |
| POST | `/villages/:id/slips/:slipId/reject` | manager | `{reason}` |
| POST | `/villages/:id/dues/generate` | manager | `{period}` สร้าง `monthly_dues` ของทุกบ้าน |
| GET | `/villages/:id/reports/income.xlsx?period=YYYY-MM` | viewer | Excel 2 ชีต: "สรุปรายหลัง" กับ "รายการรับชำระ" |

RBAC:
- `owner` และ `admin` เป็น manager ของทุกหมู่บ้านใน org
- `staff` ใช้ role ใน `village_members`
- หมู่บ้านที่ไม่มีสิทธิ์จะได้ 404 เพื่อไม่เปิดเผยว่ามี tenant อื่นอยู่

สี: green = `paid`/`waived`, yellow = `partial`, red = `unpaid` หรือยังไม่ออกยอด

Response codes: `slip_not_open` (409), `split_amount_mismatch` (422), `not_found` (404), `invalid_request` (400)

ทุกการ login, ออกยอด, resolve, reject และ export ถูกบันทึกใน `audit_logs`

## 8. Web (`apps/web`)

- Next.js 16 เปิด `cacheComponents` + `partialPrefetching`
- หน้าที่อ่าน params หรือ search params ห่อด้วย `<Suspense>`
- ข้อมูลโหลดฝั่ง client ผ่าน `/api/v1/*` ซึ่ง rewrite ไป Go API ทำให้ cookie เป็น first-party
- `proxy.ts` (ชื่อใหม่ของ middleware ใน v16) redirect ไป `/login` เมื่อไม่มี cookie และเป็นการเช็คเบื้องต้นเท่านั้น
- เมื่อได้ 401 จาก API หน้าเว็บจะพากลับไป `/login?next=…`
- หน้าที่มี:
  - Login
  - สถานะรายเดือน (เลือกเดือน, กรองตามสถานะ, ออกยอด, Export Excel, แถบโควตา LINE)
  - Yellow Queue (รูปสลิป, ยอด, เหตุผล, ผู้โอน, เลือกบ้านจาก datalist, แบ่งจ่ายหลายหลัง, เลือกว่าจะจำ alias ไหน, ปฏิเสธพร้อมเหตุผล)

## 9. Configuration

ดู `.env.example` สำหรับค่าทั้งหมด ค่าที่สำคัญ:

| Env | Default | หมายเหตุ |
|---|---|---|
| `REPLY_MONTHLY_LIMIT` | 25000 | ตามกติกา 1 ก.พ. 2570 |
| `REPLY_GROUP_MULTIPLIER` | 1 | override ได้ที่ `villages.reply_group_multiplier` |
| `REPLY_DEGRADE_THRESHOLD` | 0.80 | override ได้ที่ `villages.reply_degrade_threshold` |
| `REPLY_MAX_TOKEN_AGE_SECONDS` | 50 | อายุ replyToken สูงสุดที่ยอมใช้ |
| `MATCH_GRACE_SECONDS` | 20 | override ได้ที่ `villages.match_grace_seconds` (0–45) |
| `MATCH_TEXT_LOOKBACK_SECONDS` | 120 | นับข้อความที่พิมพ์ก่อนส่งรูป |
| `MATCH_FOLLOWUP_WINDOW_SECONDS` | 300 | รอข้อความตอบหลังบอทถาม |
| `TEXT_CONTEXT_TTL` | 10m | อายุ candidate ใน Redis |
| `MAX_ADVANCE_MONTHS` | 12 | จ่ายล่วงหน้าได้สูงสุด |
| `BANK_PENDING_RETRY_DELAY` / `_MAX_TRIES` | 3m / 3 | สำหรับ `SLIP_PENDING` |
| `DATA_ENCRYPTION_KEY`, `PII_HASH_KEY` | (บังคับ) | 32 bytes base64, ห้าม commit |

## 10. Onboarding หมู่บ้านใหม่ (ทำด้วยมือใน MVP)

1. สร้าง Messaging API channel ของ LINE OA หมู่บ้าน แล้วเปิด "Allow bot to join group chats" และ webhook redelivery
2. ตั้ง webhook URL เป็น `https://<api>/api/v1/webhooks/line`
3. ลงทะเบียนบัญชีรับเงินของนิติบุคคลใน EasySlip (`POST /v2/bank-accounts` ด้วย API key ของแพลตฟอร์ม)
4. รัน `cmd/seed` (หรือ SQL) เพื่อสร้าง org, user, village, `village_bank_accounts`, `fee_schedules`, `houses`, `line_channels`
5. เชิญบอทเข้ากลุ่ม ระบบจะได้ event `join` แล้วลงทะเบียนกลุ่มและโพสต์ประกาศ PDPA
6. ลงทะเบียน OA ผ่าน Agency Partner/AGP ก่อน 1 ก.พ. 2570 เมื่อ LINE ประกาศรายชื่อ

## 11. การตรวจสอบที่ทำแล้ว (2026-12-14)

- migration `up → down → up` ผ่านบน Postgres 17
- `go vet ./...`, `go build ./...`, `eslint`, `next build` ผ่าน และ design detector ไม่พบปัญหา
- E2E กับ mock ของ LINE (token/content/reply) และ EasySlip พร้อม webhook ที่เซ็นจริง ผ่านทุกกรณีต่อไปนี้:
  - พิมพ์ก่อนส่งรูป
  - ถามกลับแล้วลูกบ้านตอบด้วย quote
  - ข้อความในช่วง grace
  - alias จาก LINE user
  - จ่ายล่วงหน้า 4 เดือน (partial เดือนสุดท้าย)
  - แบ่ง 2 หลังที่ยอดตรง และกรณียอดไม่ตรงที่แอดมินแบ่งเอง
  - สลิปซ้ำ (ไม่เรียก API)
  - รูปไม่มี QR (ไม่เรียก API)
  - สลิปปลอม
  - โอนผิดบัญชี
  - redelivery
  - signature ผิด (401)
  - destination ไม่รู้จัก (404)
  - degrade mode
  - login, CSRF guard, การแยก tenant (404), resolve/reject, export xlsx
- ยังไม่ได้ทดสอบกับ LINE และ EasySlip ของจริง เพราะยังไม่มี credential

## 12. งานถัดไป / ความเสี่ยงที่รู้อยู่

- LINE ยังไม่ประกาศวิธีนับข้อความในกลุ่ม รายชื่อ Agency และผลต่อ OA ที่ยังไม่ย้ายเข้า AGP ต้องติดตามแล้วปรับ multiplier
- ถ้า process ล่มระหว่าง insert `webhook_events` กับ enqueue อาจเสีย event นั้นไป ควรทำ outbox หรือ sweeper ที่ re-enqueue แถว `queued` ที่ค้างเกิน 1 นาที
- ยังไม่ได้ใช้ PostgreSQL Row-Level Security การแยก tenant อาศัยการเช็คใน application และ composite FK
- ยังไม่มี retention job สำหรับ `webhook_events` (แนะนำ 90 วัน), รูปสลิป (ตามนโยบายบัญชีของนิติฯ) และ `user_sessions` ที่หมดอายุ
- `gozxing` อาจอ่าน QR จากรูปคุณภาพต่ำหรือรูปถ่ายจอไม่ได้ ควรเก็บสถิติ `no_qr` แล้วพิจารณา decoder อื่นผ่าน `QRScanner`
- ตัวแยกบ้านเลขที่ต้องปรับด้วยตัวอย่างแชทจริงของแต่ละหมู่บ้าน
- หน้าตั้งค่าหมู่บ้าน, จัดการบ้าน/อัตรา, เชิญผู้ใช้ และ unit test ของ `matching` / `ledger` ยังไม่ได้ทำ
