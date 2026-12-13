# Gybyte · Village Fee & Slip Reconciliation (MVP v1)

ระบบกระทบยอดค่าส่วนกลางหมู่บ้านจากสลิปที่ลูกบ้านส่งในกลุ่ม LINE เดิม แบบ multi-tenant
สเปกทั้งหมดอยู่ที่ [docs/SPEC_MVP_V1.md](docs/SPEC_MVP_V1.md)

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
