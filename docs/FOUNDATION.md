# Foundation Review — inputProps + Worker/Queue

ยังไม่เขียนโค้ดจริง เอกสารนี้ไว้ review 3 เรื่อง: **สัญญาของ `inputProps`**, **โครงสร้าง mock**, และ **การ map state ระหว่าง Next.js / BullMQ / Postgres**

---

## 0. ปัญหาที่ต้องแก้ก่อน — ดึง Pexels ที่ API route ไม่ได้

คุณระบุว่า "ให้ API ฝั่ง Next.js ยิงดึงภาพตามคีย์เวิร์ดของสคริปต์ แล้วนำ URL มาจัดรูปแบบส่งเข้า inputProps ได้เลย"

ทำแบบนั้นไม่ได้ เพราะ **`imageAssets` ต้องมี `startSeconds`/`endSeconds`** (ตามที่ตกลงข้อ 5 รอบก่อน) แต่เวลาเหล่านั้นคำนวณได้หลังรู้ความยาวเสียงจาก ElevenLabs เท่านั้น ซึ่งเกิดใน worker ไม่ใช่ใน API route

```
API route                    worker
─────────                    ──────
POST /api/video
  └─ ดึง Pexels ได้ URL ✅
     แต่ยังไม่รู้ว่าแต่ละภาพ
     โชว์ช่วงไหน ❌  ──────►  TTS → ได้ audioDurationSeconds
                              → ตอนนี้ค่อยแบ่งช่วงเวลาได้ ✅
```

**ที่แนะนำ: แยกเป็น 2 จังหวะ**

| ขั้น | ที่ไหน | ทำอะไร |
|---|---|---|
| 1 | API route | สกัดคีย์เวิร์ด → ยิง Pexels → บันทึก `url`, `order`, metadata ลง `ImageAsset` **โดยยังไม่ใส่ timing** |
| 2 | worker (หลัง TTS) | รู้ `audioDurationSeconds` แล้ว → เติม `startSeconds`/`endSeconds` → ดาวน์โหลดเก็บเข้า S3 → ประกอบ `inputProps` |

แบบนี้ยังตรงเจตนาคุณ (Next.js เป็นคนยิง Pexels) แต่ timing ไปอยู่ที่จุดที่มีข้อมูลพอ

**ต้องตัดสินใจ:** เอาแบบนี้ หรือย้าย Pexels ไปอยู่ใน worker ทั้งก้อน (API route บางกว่า, POST เร็วกว่า เพราะไม่ต้องรอ HTTP ภายนอก)

---

## 1. ปัญหาคีย์เวิร์ดไทย → Pexels

สคริปต์เป็นภาษาไทย แต่ Pexels search index เป็นอังกฤษ ยิงคำไทยตรงๆ จะได้ผลลัพธ์เปล่าหรือไม่เกี่ยวเลย

ทางเลือก สำหรับเฟสแรก:

1. **ให้ผู้ใช้กรอก keyword อังกฤษเองใน UI** — ง่ายสุด คุมผลลัพธ์ได้ ไม่ต้องพึ่ง service เพิ่ม ← แนะนำสำหรับเฟสนี้
2. แปลไทย→อังกฤษด้วย LLM/translate API — เพิ่ม dependency + latency + จุดพังอีกจุด
3. ให้ผู้ใช้เลือกภาพเองจากผล search ใน UI — คุมคุณภาพดีสุด แต่ไม่ใช่ "fully automated" แล้ว

**ต้องตัดสินใจ: เอาข้อไหน**

---

## 2. สัญญาของ `inputProps`

### zod schema — `remotion/schema.ts`

ตัวเดียวที่ทั้ง API route (ตอน construct) และ `<Composition schema={}>` (ตอน validate) ใช้ร่วมกัน ผิด shape จะ fail ตอน build ไม่ใช่ตอน render

```ts
import { z } from "zod";

export const wordTimestampSchema = z.object({
  word: z.string(),
  startSeconds: z.number().nonnegative(),
  endSeconds: z.number().nonnegative(),
});

export const imageAssetSchema = z.object({
  url: z.string().url(),
  startSeconds: z.number().nonnegative(),
  endSeconds: z.number().nonnegative(),
});

export const videoInputPropsSchema = z.object({
  title: z.string(),
  audioUrl: z.string().url(),
  imageAssets: z.array(imageAssetSchema).min(1),
  wordTimestamps: z.array(wordTimestampSchema).min(1),
});

export type VideoInputProps = z.infer<typeof videoInputPropsSchema>;
export type WordTimestamp = z.infer<typeof wordTimestampSchema>;
```

> **หมายเหตุ — ต่างจาก spec เดิม 1 จุด**
> spec ให้ `imageAssets: string[]` แต่ตามที่ตกลงข้อ 5 เปลี่ยนเป็น object ที่มี timing
> `title` และ `audioUrl` เหมือน spec เดิมเป๊ะ `wordTimestamps` เหมือน spec เดิมเป๊ะ

### Mock payload จริง — ภาษาไทย

สคริปต์ตัวอย่าง: `"สวัสดีครับ วันนี้เราจะมาพูดถึงการลงทุน"`

```json
{
  "title": "การลงทุนสำหรับมือใหม่",
  "audioUrl": "https://mock.local/audio/mock-th-001.mp3",
  "imageAssets": [
    { "url": "https://mock.local/img/finance-1.jpg", "startSeconds": 0,   "endSeconds": 1.8 },
    { "url": "https://mock.local/img/finance-2.jpg", "startSeconds": 1.8, "endSeconds": 3.6 },
    { "url": "https://mock.local/img/finance-3.jpg", "startSeconds": 3.6, "endSeconds": 5.4 }
  ],
  "wordTimestamps": [
    { "word": "สวัสดี", "startSeconds": 0.00, "endSeconds": 0.62 },
    { "word": "ครับ",   "startSeconds": 0.62, "endSeconds": 1.05 },
    { "word": "วัน",    "startSeconds": 1.28, "endSeconds": 1.54 },
    { "word": "นี้",    "startSeconds": 1.54, "endSeconds": 1.80 },
    { "word": "เรา",    "startSeconds": 1.80, "endSeconds": 2.08 },
    { "word": "จะ",     "startSeconds": 2.08, "endSeconds": 2.24 },
    { "word": "มา",     "startSeconds": 2.24, "endSeconds": 2.45 },
    { "word": "พูด",    "startSeconds": 2.45, "endSeconds": 2.80 },
    { "word": "ถึง",    "startSeconds": 2.80, "endSeconds": 3.05 },
    { "word": "การ",    "startSeconds": 3.28, "endSeconds": 3.55 },
    { "word": "ลงทุน",  "startSeconds": 3.55, "endSeconds": 4.32 }
  ]
}
```

**จุดที่ mock ตั้งใจทำให้เหมือนของจริง** — ไม่ใช่ข้อมูลสวยๆ แต่เป็นเคสที่ทำให้ subtitle พังได้จริง:

- `"สวัสดี"` กับ `"ครับ"` ติดกันไม่มีช่องว่าง → พิสูจน์ว่า segmenter ไทยทำงาน ไม่ได้ตัดด้วย space
- มี **ช่องว่างเวลา** ระหว่าง `"ครับ"` (จบ 1.05) กับ `"วัน"` (เริ่ม 1.28) → จำลองช่วงหยุดหายใจ ต้องทดสอบว่า subtitle ไม่ค้างคำเดิมไว้
- `"ลงทุน"` ยาว 0.77 วิ ขณะที่ `"จะ"` แค่ 0.16 วิ → ความยาวไม่เท่ากัน ทดสอบ highlight ตามจังหวะจริง
- ภาพยาว 1.8 วิเท่ากันทุกใบ แต่เสียงจบที่ 4.32 → **ภาพรวม 5.4 วิ ยาวกว่าเสียง** จงใจให้ไม่ลงตัว เพื่อตัดสินใจว่า `durationInFrames` ยึดอะไร

### `durationInFrames` ยึดอะไร — ต้องตัดสินใจ

```ts
// remotion/MainVideo/calculateMetadata.ts
durationInFrames = Math.ceil(lastWordEndSeconds * fps)          // ตัดทันทีที่พูดจบ
durationInFrames = Math.ceil((lastWordEnd + tailPadding) * fps)  // ← แนะนำ, tail 0.5s
durationInFrames = Math.ceil(lastImageEndSeconds * fps)          // ยึดภาพ เสียงเงียบท้าย
```

แนะนำข้อกลาง: `lastWordEnd + 0.5` เพราะคลิปที่ตัดพอดีคำสุดท้ายดูห้วน และให้ `ImageSequence` ยืดภาพใบท้ายคลุมถึงจบ

---

## 3. โครงสร้าง Mock — swap ด้วย env flag เดียว

```
lib/
├── elevenlabs/
│   ├── port.ts        # interface — ทั้งสอง adapter ต้องทำตาม
│   ├── real.ts        # เรียก API จริง
│   ├── mock.ts        # คืน Thai dummy + delay จำลอง
│   └── index.ts       # เลือก adapter จาก MOCK_SERVICES
├── pexels/
│   ├── port.ts
│   ├── real.ts
│   ├── mock.ts
│   └── index.ts
└── remotion/
    ├── port.ts        # dispatchRender + getProgress
    ├── real.ts        # @remotion/lambda
    ├── mock.ts        # จำลอง progress ไล่ 0 → 1 ใน 20 วิ
    └── index.ts
```

```ts
// lib/elevenlabs/port.ts
export type CharacterAlignment = {
  characters: string[];
  characterStartTimesSeconds: number[];
  characterEndTimesSeconds: number[];
};

export interface SpeechSynthesizer {
  synthesize(input: { text: string; voiceId: string; modelId: string }): Promise<{
    audio: Buffer;
    alignment: CharacterAlignment;   // ← ระดับตัวอักษร ไม่ใช่ word
    durationSeconds: number;
  }>;
}
```

```ts
// lib/elevenlabs/index.ts
import { env } from "@/lib/env";
export const speech: SpeechSynthesizer =
  env.MOCK_SERVICES ? mockSynthesizer : realSynthesizer;
```

**สิ่งที่ mock ต้องทำ ไม่ใช่แค่คืนค่าดัมมี่**

1. **คืน character alignment ไม่ใช่ word** — ถ้า mock คืน word มาตรงๆ เราจะไม่ได้ทดสอบ `buildWordTimestamps.ts` ซึ่งเป็นโค้ดที่เสี่ยงพังที่สุดในระบบ mock ต้องคืน `characters: ["ส","ว","ั","ส","ด","ี","ค","ร","ั","บ", ...]` แล้วให้ segmenter ไทยตัดเอง
2. **หน่วงเวลาจำลอง** — `await sleep(1500)` ไม่งั้นทุก state จะผ่านเร็วเกินกว่าจะเห็น UI เปลี่ยน ทดสอบ `QUEUED → SYNTHESIZING` ไม่ได้
3. **mock Remotion ต้องไล่ progress** — คืน `overallProgress` เพิ่มขึ้นทีละขั้นตามรอบ poll ไม่ใช่กระโดดจาก 0 ไป 1 เพราะเป้าหมายคือทดสอบ polling loop 2 วินาที
4. **mock ต้องมีโหมดพังได้** — `MOCK_FAILURE_AT=RENDERING` เพื่อทดสอบ path `FAILED` และการ retry ของ BullMQ ไม่ใช่ทดสอบแต่ทางที่สำเร็จ

---

## 4. State mapping — จุดที่คุณขอให้ตรวจ

### ใครเป็นเจ้าของความจริง

```
┌─────────────┐  POST   ┌──────────────┐        ┌────────────┐
│  Next UI    │────────►│  API route   │───────►│   BullMQ   │
│             │         │              │  add   │  (Redis)   │
│             │         └──────┬───────┘        └──────┬─────┘
│             │                │ write                 │ consume
│             │                ▼                       ▼
│             │  GET    ┌──────────────┐        ┌────────────┐
│             │◄────────│  Postgres    │◄───────│   Worker   │
└─────────────┘  poll   │  VideoJob    │ write  └──────┬─────┘
                        └──────────────┘               │ poll 2s
                                                       ▼
                                              Remotion Lambda
```

**กฎข้อเดียวที่ห้ามละเมิด: Postgres คือ source of truth ของ UI — BullMQ ไม่ใช่**

UI ไม่ถาม BullMQ เลย อ่าน `VideoJob.status` กับ `progress` จาก Postgres เท่านั้น เพราะ BullMQ รู้แค่ว่างาน `active` หรือ `completed` แต่ไม่รู้ว่าอยู่ขั้น TTS หรือขั้น render ซึ่งเป็นข้อมูลที่ผู้ใช้อยากเห็น

### ตาราง map

| BullMQ state | `VideoJob.status` | ใครเขียน | UI แสดง |
|---|---|---|---|
| — (ยังไม่ add) | `DRAFT` | API route | กำลังเตรียม |
| `waiting` / `delayed` | `QUEUED` | API route | รอคิว |
| `active` | `SYNTHESIZING` | worker | กำลังสร้างเสียง |
| `active` | `SEGMENTING` | worker | กำลังตัดคำ |
| `active` | `UPLOADING` | worker | กำลังอัปโหลด |
| `active` | `RENDERING` + `progress` | worker (ทุกรอบ poll) | progress bar |
| `completed` | `COMPLETED` | worker | ดูวิดีโอ |
| `failed` | `FAILED` | worker (catch) | error + retry |
| — | `CANCELLED` | API cancel route | ยกเลิกแล้ว |

**จุดอ่อน 1 จุดที่ต้องรู้:** ถ้า worker ตายกลางทาง (process ถูก kill) BullMQ จะเห็นว่า `stalled` แล้ว retry แต่ Postgres จะค้างที่ `RENDERING` ตลอดไป เพราะไม่มีใครเขียนทับ

วิธีแก้ที่ใส่ไว้ใน skeleton: ลงทะเบียน `worker.on("failed")` และ `worker.on("stalled")` ให้เขียน Postgres กลับเป็น `FAILED` แยกจาก try/catch ในตัว processor เพราะ catch ไม่ทำงานเมื่อ process ถูก kill

### การตั้งค่า BullMQ ที่สำคัญกับการเลือก polling

```ts
// worker/index.ts
new Worker(VIDEO_QUEUE, processor, {
  connection,
  concurrency: 2,

  // ★ สำคัญสุด — render นานกว่า lock จะถูกมองว่า stalled แล้ว retry ซ้อน
  //   ยิง Lambda สองรอบ = จ่ายเงินสองเท่า
  lockDuration: 15 * 60 * 1000,   // 15 นาที
  stalledInterval: 60 * 1000,
  maxStalledCount: 1,
});
```

กันซ้ำอีกชั้นด้วย `queueJobId @unique` ใน schema ที่เขียนไว้แล้ว และก่อนยิง `renderMediaOnLambda()` ให้เช็กว่า `renderId` ใน DB เป็น null จริง ถ้ามีค่าแล้วให้ไปเข้า polling ของ render เดิมเลย ไม่ยิงใหม่

---

## 5. Skeleton — signature เท่านั้น ยังไม่มี body

### `lib/queue/types.ts`

```ts
export const VIDEO_QUEUE = "video-generation";

/** payload บางที่สุด — ตัวจริงอ่านจาก Postgres ด้วย videoJobId */
export type RenderVideoJobData = {
  videoJobId: string;
};

export type RenderVideoJobResult = {
  renderId: string;
  outputUrl: string;
  costInUsd: number;
};
```

> **ทำไม payload มีแค่ `videoJobId`**
> ถ้ายัด `inputProps` ทั้งก้อนลง Redis จะได้ payload หลายสิบ KB ต่อ job (wordTimestamps 300+ คำ) และถ้า retry หลังจาก DB เปลี่ยน จะ render ด้วยข้อมูลเก่า
> ให้ Redis เก็บแค่ pointer, Postgres เก็บข้อมูล

### `worker/index.ts`

```ts
async function main(): Promise<void>
function registerLifecycleHandlers(worker: Worker): void   // failed / stalled -> Postgres
function registerShutdown(worker: Worker): void            // SIGTERM -> worker.close()
```

### `worker/processors/renderVideo.ts`

```ts
export async function renderVideoProcessor(
  job: Job<RenderVideoJobData>
): Promise<RenderVideoJobResult>
```

ลำดับภายใน:

```
1. โหลด VideoJob + ImageAsset จาก Postgres
2. ถ้า status === COMPLETED  -> return ผลเดิม (idempotent)
   ถ้า renderId มีค่าแล้ว    -> ข้ามไปขั้น 7 (กัน retry ยิงซ้ำ)
3. SYNTHESIZING : speech.synthesize()            -> characterAlignment
4. SEGMENTING   : buildWordTimestamps()          -> wordTimestamps
5. UPLOADING    : อัปเสียง + ภาพเข้า S3, เติม timing ให้ ImageAsset
6. RENDERING    : ประกอบ inputProps -> validate ด้วย zod -> dispatchRender()
7. polling loop : getRenderProgress() ทุก 2 วิ
8. COMPLETED    : เขียน outputUrl / cost / size
```

ทุกการเปลี่ยน status เขียน 2 ที่พร้อมกันใน transaction เดียว: อัปเดต `VideoJob` และ insert `JobEvent`

### `worker/steps/*`

```ts
// buildWordTimestamps.ts — ก้อนที่เสี่ยงที่สุด
export function buildWordTimestamps(
  alignment: CharacterAlignment,
  language: string          // "th"
): WordTimestamp[]
```

วิธีทำ: ต่อ `characters[]` กลับเป็นข้อความ → `Intl.Segmenter(language, { granularity: "word" })` ตัดคำ → แต่ละ segment รู้ `index` กับความยาว → map กลับไปหา char index → `startSeconds` = เวลาเริ่มของตัวอักษรแรก, `endSeconds` = เวลาจบของตัวอักษรสุดท้าย → ทิ้ง segment ที่ `isWordLike === false`

```ts
// pollRenderProgress.ts — ตาม spec เดิม 2 วินาที
export async function pollRenderProgress(args: {
  renderId: string;
  bucketName: string;
  onTick: (p: { overallProgress: number; framesRendered: number; costInUsd: number }) => Promise<void>;
  intervalMs?: number;      // default 2000
  timeoutMs?: number;       // ★ ต้องมี ไม่งั้น loop ค้างตลอดกาลถ้า Lambda หาย
}): Promise<{ outputUrl: string; sizeInBytes: number; costInUsd: number }>
```

`onTick` เขียน Postgres `progress` และเรียก `job.updateProgress()` ทุกรอบ ทำให้ทั้ง UI และ BullMQ เห็นความคืบหน้าตรงกัน

### `app/api/video/route.ts`

```ts
export async function POST(req: Request): Promise<Response>
// 1. validate body (zod)
// 2. เช็ก idempotencyKey ซ้ำ -> คืน job เดิม
// 3. pexels.search(keyword) -> สร้าง ImageAsset (ยังไม่มี timing)
// 4. สร้าง VideoJob status=DRAFT
// 5. videoQueue.add(..., { jobId: videoJob.id }) -> status=QUEUED
// 6. คืน 202 + { id }   ← ไม่รอ render

export async function GET(): Promise<Response>
```

---

## 6. สรุปสิ่งที่ต้องตัดสินใจก่อนเขียนโค้ดจริง

| # | เรื่อง | ที่แนะนำ |
|---|---|---|
| 1 | ดึง Pexels ที่ API route (ไม่มี timing) หรือย้ายไป worker ทั้งก้อน | API route ตามเจตนาคุณ + worker เติม timing |
| 2 | คีย์เวิร์ดไทย → Pexels | ให้ผู้ใช้กรอก keyword อังกฤษใน UI เฟสแรก |
| 3 | `durationInFrames` ยึดอะไร | `lastWordEnd + 0.5s` |
| 4 | Pexels: hotlink URL ตรงๆ หรือดาวน์โหลดเข้า S3 | เข้า S3 — render เร็วกว่า ไม่เสี่ยง rate limit ตอน Lambda ยิงพร้อมกันหลายตัว |

### เรื่องที่ต้องรู้เพิ่ม

**Pexels บังคับ attribution** — ต้องแสดงเครดิตช่างภาพและลิงก์กลับ Pexels ตาม [guidelines ของเขา](https://www.pexels.com/api/documentation/) ถ้าดาวน์โหลดเข้า S3 แล้วตัดขาดจากต้นทาง ยิ่งต้องเก็บ metadata ไว้เอง

→ **`ImageAsset` ต้องเพิ่ม field**: `photographer`, `photographerUrl`, `pexelsId`, และเปลี่ยน `sourcePrompt` เป็น `sourceQuery` (ไม่ใช่ prompt แล้วเพราะไม่ได้ gen)

→ **`VideoStatus` ต้องเพิ่ม `FETCHING_IMAGES`** ถ้าย้าย Pexels ไป worker — ถ้าอยู่ที่ API route ไม่ต้องเพิ่ม เพราะเกิดก่อน `DRAFT`

ทั้งสองอย่างเป็นการแก้ `prisma/schema.prisma` ที่เขียนไว้แล้ว รอยืนยันข้อ 1 และ 4 ก่อนจะแก้
