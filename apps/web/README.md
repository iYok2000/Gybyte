# apps/web

Dashboard ของนิติบุคคล (Next.js 16, App Router, Cache Components, Tailwind v4)

- `/login` เข้าสู่ระบบ (Go API ออก session cookie แบบ HttpOnly)
- `/dashboard` เลือกหมู่บ้าน (ถ้ามีหมู่บ้านเดียวจะเข้าให้ทันที)
- `/dashboard/[villageId]` สถานะรายเดือนรายหลัง + ออกยอด + Export Excel
- `/dashboard/[villageId]/review` Yellow Queue: ผูกบ้านเลขที่ แบ่งจ่ายหลายหลัง บันทึก alias หรือปฏิเสธ

ทุก request ไป `/api/v1/*` ถูก rewrite ไปที่ Go API (`API_ORIGIN`) ทำให้ cookie เป็น first-party
`proxy.ts` เช็คแค่ว่ามี cookie หรือไม่ ส่วนการตรวจ session จริงอยู่ที่ Go API

```sh
npm install
API_ORIGIN=http://localhost:8080 npm run dev
```
