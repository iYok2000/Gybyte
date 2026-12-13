# Gybyte · Village Fee & Slip Reconciliation (MVP v1)

ระบบกระทบยอดค่าส่วนกลางหมู่บ้านจากสลิปที่ลูกบ้านส่งในกลุ่ม LINE เดิม แบบ multi-tenant
## เอกสาร

| ไฟล์ | ใช้เมื่อ |
|---|---|
| [AGENT.md](AGENT.md) | อ่านก่อนเริ่มงานทุกครั้ง: ลำดับการอ่าน, กฎ, สิ่งที่ต้องถามก่อนทำ |
| [docs/PROJECT_CONTEXT.md](docs/PROJECT_CONTEXT.md) | ภาพรวม stack, รายการฟีเจอร์และสถานะ, ช่องโหว่ที่รู้อยู่ |
| [docs/DOMAIN_MAP.md](docs/DOMAIN_MAP.md) | ตาราง, route, job, Redis key แต่ละ domain เป็นของใคร |
| [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) | วิธีรัน, ตรวจสอบ, ทดสอบ E2E ด้วย mock, env ทั้งหมด |
| [docs/features/](docs/features/) | รายละเอียดแต่ละฟีเจอร์: ไฟล์, API, flow, business rule, gap |
| [docs/SPEC_MVP_V1.md](docs/SPEC_MVP_V1.md) | สเปกผลิตภัณฑ์และกติกาที่ล็อกไว้ (ภาษาไทย) |

| Path | คืออะไร |
|---|---|
| `apps/api` | Go 1.26 + Gin: `cmd/api` (webhook + dashboard API), `cmd/worker` (asynq jobs), `cmd/seed` (สร้าง tenant) |
| `apps/api/migrations` | golang-migrate SQL |
| `apps/web` | Next.js 16 App Router + Tailwind v4 dashboard |
| `docker-compose.yml` | Postgres 17, Redis 7, MinIO (แทน R2/S3 ตอน dev) |

## รันในเครื่อง

```sh
cp .env.example .env            # ใส่ DATA_ENCRYPTION_KEY / PII_HASH_KEY: openssl rand -base64 32
make up && make migrate-up
make seed ARGS="-email admin@example.com -password 'change-me-please'"
make api      # :8080
make worker
make web      # :3000 (proxy /api/v1 -> API_ORIGIN, default http://localhost:8080)
```

ตั้ง LINE Developers Console ให้ webhook ชี้ไปที่ `https://<api-host>/api/v1/webhooks/line` โดยตรง (ไม่ผ่าน Next.js)
