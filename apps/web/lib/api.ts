// Browser-side client for the Go API. Requests go to /api/v1 on the same origin (see the
// rewrite in next.config.ts), so the HttpOnly session cookie is sent automatically.

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
  ) {
    super(code);
  }
}

export async function api<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(`/api/v1${path}`, {
    ...init,
    credentials: "same-origin",
    headers: { "Content-Type": "application/json", ...init?.headers },
  });
  if (res.status === 401 && typeof window !== "undefined" && !path.startsWith("/auth/")) {
    // Session expired: full navigation so no stale client state survives.
    // eslint-disable-next-line @next/next/no-location-assign-relative-destination
    window.location.href = `/login?next=${encodeURIComponent(window.location.pathname)}`;
  }
  if (!res.ok) {
    let code = `http_${res.status}`;
    try {
      code = ((await res.json()) as { error?: string }).error ?? code;
    } catch {}
    throw new ApiError(res.status, code);
  }
  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}

export type User = {
  id: string;
  email: string;
  display_name: string;
  org_role: "owner" | "admin" | "staff";
};

export type Village = { id: string; name: string; code: string; role: "manager" | "viewer" };

export type HouseStatus = {
  house_id: string;
  house_no: string;
  owner_name: string;
  amount_due: string;
  amount_paid: string;
  due_status: "unpaid" | "partial" | "paid" | "waived" | "none";
  color: "green" | "yellow" | "red";
};

export type ReplyQuota = {
  units_used: number;
  units_limit: number;
  degrade_ceiling: number;
  reply_count: number;
  skipped_count: number;
  degraded: boolean;
  multiplier: number;
  degrade_threshold: number;
};

export type Summary = {
  village: { id: string; name: string; code: string };
  period: string;
  houses: HouseStatus[];
  counts: { green: number; yellow: number; red: number };
  total_due: string;
  total_paid: string;
  review_queue: number;
  reply_quota: ReplyQuota;
};

export type QueueItem = {
  id: string;
  match_status: "PENDING_HOUSE" | "NEEDS_REVIEW" | "REJECTED";
  verify_status: string;
  review_reason: string;
  amount: string;
  transferred_at: string | null;
  received_at: string;
  sender_name: string;
  sender_bank: string;
  trans_ref: string;
  asked_at: string | null;
  quote_token: string;
  has_line_user: boolean;
  image_url: string;
  resolvable: boolean;
};

export type House = { id: string; house_no: string };

const baht = new Intl.NumberFormat("th-TH", { minimumFractionDigits: 2, maximumFractionDigits: 2 });

export function formatBaht(v: string | number): string {
  const n = typeof v === "number" ? v : Number(v);
  return Number.isFinite(n) ? baht.format(n) : String(v);
}

const dateTime = new Intl.DateTimeFormat("th-TH", {
  dateStyle: "medium",
  timeStyle: "short",
  timeZone: "Asia/Bangkok",
});

export function formatDateTime(iso: string | null): string {
  return iso ? dateTime.format(new Date(iso)) : "–";
}

export function currentPeriod(): string {
  const parts = new Intl.DateTimeFormat("en-CA", { timeZone: "Asia/Bangkok", year: "numeric", month: "2-digit" })
    .formatToParts(new Date())
    .reduce<Record<string, string>>((acc, p) => ({ ...acc, [p.type]: p.value }), {});
  return `${parts.year}-${parts.month}`;
}

const REASONS: Record<string, string> = {
  house_unknown: "ยังไม่รู้บ้านเลขที่",
  house_ambiguous: "บ้านเลขที่ไม่ชัดเจน (ตรงกับหลายหลัง)",
  split_amount_mismatch: "ยอดไม่ตรงกับยอดค้างของบ้านที่แจ้ง",
  bank_pending_timeout: "ธนาคารยังไม่ยืนยันรายการ",
  provider_quota_exceeded: "โควตาตรวจสลิปหมด",
  slip_expired: "สลิปเก่าเกินกว่าที่ธนาคารให้ตรวจ",
  payload_lost: "ตรวจสลิปซ้ำไม่ได้",
  duplicate_slip: "สลิปซ้ำ",
  slip_not_found: "ธนาคารไม่พบรายการ (อาจเป็นสลิปปลอม)",
  account_mismatch: "โอนเข้าบัญชีอื่น",
};

export function reasonLabel(reason: string): string {
  if (reason.startsWith("admin: ")) return `แอดมินปฏิเสธ: ${reason.slice(7)}`;
  if (reason.startsWith("verify_error:")) return "ตรวจสลิปไม่สำเร็จ";
  return REASONS[reason] ?? reason;
}
