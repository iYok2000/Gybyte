"use client";

import { useId, useState } from "react";
import { api, ApiError, formatBaht, formatDateTime, reasonLabel, type House, type QueueItem } from "@/lib/api";

type Row = { houseNo: string; amount: string };

const ERRORS: Record<string, string> = {
  split_amount_mismatch: "ยอดที่แบ่งรวมกันต้องเท่ากับยอดในสลิป",
  slip_not_open: "สลิปนี้ถูกจัดการไปแล้ว รีเฟรชเพื่อดูสถานะล่าสุด",
  not_found: "ไม่พบบ้านเลขที่นี้ในหมู่บ้าน",
};

export function SlipCard({
  item,
  villageId,
  houses,
  canEdit,
  onDone,
}: {
  item: QueueItem;
  villageId: string;
  houses: House[];
  canEdit: boolean;
  onDone: () => void;
}) {
  const listId = useId();
  const [rows, setRows] = useState<Row[]>([{ houseNo: "", amount: "" }]);
  const [saveLineUser, setSaveLineUser] = useState(item.has_line_user);
  const [saveSender, setSaveSender] = useState(!!item.sender_name);
  const [rejecting, setRejecting] = useState(false);
  const [reason, setReason] = useState("");
  const [pending, setPending] = useState(false);
  const [error, setError] = useState("");

  const split = rows.length > 1;
  const editable = canEdit;

  function update(i: number, patch: Partial<Row>) {
    setRows((rs) => rs.map((r, j) => (j === i ? { ...r, ...patch } : r)));
  }

  async function resolve(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    const allocations = [];
    for (const r of rows) {
      const h = houses.find((x) => x.house_no === r.houseNo.trim());
      if (!h) {
        setError(`ไม่พบบ้านเลขที่ “${r.houseNo || "(ว่าง)"}” เลือกจากรายการ`);
        return;
      }
      allocations.push(split ? { house_id: h.id, amount: r.amount.replaceAll(",", "") } : { house_id: h.id });
    }
    setPending(true);
    try {
      await api(`/villages/${villageId}/slips/${item.id}/resolve`, {
        method: "POST",
        body: JSON.stringify({
          allocations,
          save_line_user_alias: !split && saveLineUser,
          save_sender_name_alias: !split && saveSender,
        }),
      });
      onDone();
    } catch (err) {
      setError(ERRORS[err instanceof ApiError ? err.code : ""] ?? "บันทึกไม่สำเร็จ ลองใหม่อีกครั้ง");
      setPending(false);
    }
  }

  async function reject(e: React.FormEvent) {
    e.preventDefault();
    if (!reason.trim()) return;
    setPending(true);
    try {
      await api(`/villages/${villageId}/slips/${item.id}/reject`, {
        method: "POST",
        body: JSON.stringify({ reason: reason.trim() }),
      });
      onDone();
    } catch (err) {
      setError(ERRORS[err instanceof ApiError ? err.code : ""] ?? "บันทึกไม่สำเร็จ ลองใหม่อีกครั้ง");
      setPending(false);
    }
  }

  const input =
    "rounded-md border border-line-strong bg-surface px-3 py-2 text-sm text-ink outline-none focus:border-accent";

  return (
    <article className="grid gap-5 rounded-lg border border-line bg-surface p-4 shadow-raised md:grid-cols-[140px_1fr_minmax(0,340px)]">
      <a
        href={item.image_url}
        target="_blank"
        rel="noreferrer"
        className="block overflow-hidden rounded-md border border-line bg-sunken"
        aria-label="เปิดรูปสลิปขนาดเต็ม"
      >
        {item.image_url ? (
          // Presigned object-storage URL (expires in 10 minutes); next/image would need the bucket host configured.
          // eslint-disable-next-line @next/next/no-img-element
          <img src={item.image_url} alt="รูปสลิปโอนเงิน" className="h-44 w-full object-cover object-top md:h-full" />
        ) : (
          <span className="flex h-44 items-center justify-center text-sm text-ink-faint">ไม่มีรูป</span>
        )}
      </a>

      <div className="min-w-0">
        <p className="num text-2xl font-semibold tracking-tight text-ink">
          {formatBaht(item.amount)} <span className="text-base font-normal text-ink-faint">บาท</span>
        </p>
        <p className="mt-1 text-sm font-medium text-partial">{reasonLabel(item.review_reason)}</p>
        <dl className="mt-3 grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-sm">
          <dt className="text-ink-faint">โอนเมื่อ</dt>
          <dd className="num text-ink">{formatDateTime(item.transferred_at)}</dd>
          <dt className="text-ink-faint">ผู้โอน</dt>
          <dd className="text-ink">{item.sender_name || "–"}</dd>
          <dt className="text-ink-faint">อ้างอิง</dt>
          <dd className="num truncate text-ink-soft">{item.trans_ref || "–"}</dd>
          <dt className="text-ink-faint">ส่งในกลุ่ม</dt>
          <dd className="num text-ink-soft">
            {formatDateTime(item.received_at)}
            {item.asked_at && <span className="text-ink-faint"> · บอทถามบ้านเลขที่แล้ว</span>}
          </dd>
        </dl>
      </div>

      {editable ? (
        rejecting ? (
          <form onSubmit={reject} className="space-y-3">
            <label className="block text-sm">
              <span className="text-ink-soft">เหตุผลที่ปฏิเสธ</span>
              <input
                autoFocus
                value={reason}
                onChange={(e) => setReason(e.target.value)}
                maxLength={200}
                placeholder="เช่น ไม่ใช่ค่าส่วนกลาง"
                className={`mt-1 block w-full ${input}`}
              />
            </label>
            {error && <p role="alert" className="text-sm text-unpaid">{error}</p>}
            <div className="flex gap-2">
              <button
                type="submit"
                disabled={pending || !reason.trim()}
                className="rounded-md bg-unpaid px-3.5 py-2 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-50"
              >
                ยืนยันปฏิเสธ
              </button>
              <button type="button" onClick={() => setRejecting(false)} className="rounded-md px-3 py-2 text-sm text-ink-soft hover:bg-sunken">
                ยกเลิก
              </button>
            </div>
          </form>
        ) : !item.resolvable ? (
          <div className="space-y-3 text-sm">
            <p className="text-ink-soft">ยังตรวจสลิปกับธนาคารไม่สำเร็จ จึงยังผูกบ้านไม่ได้ ตรวจรูปสลิปแล้วปฏิเสธได้หากไม่ถูกต้อง</p>
            <button
              type="button"
              onClick={() => setRejecting(true)}
              className="rounded-md px-3 py-2 text-unpaid transition-colors hover:bg-unpaid-tint"
            >
              ปฏิเสธ
            </button>
          </div>
        ) : (
          <form onSubmit={resolve} className="space-y-3">
            <datalist id={listId}>
              {houses.map((h) => (
                <option key={h.id} value={h.house_no} />
              ))}
            </datalist>
            {rows.map((r, i) => (
              <div key={i} className="flex gap-2">
                <label className="flex-1 text-sm">
                  <span className="sr-only">บ้านเลขที่</span>
                  <input
                    list={listId}
                    value={r.houseNo}
                    onChange={(e) => update(i, { houseNo: e.target.value })}
                    placeholder="บ้านเลขที่"
                    className={`num block w-full ${input}`}
                  />
                </label>
                {split && (
                  <label className="w-28 text-sm">
                    <span className="sr-only">ยอดของบ้านนี้</span>
                    <input
                      inputMode="decimal"
                      value={r.amount}
                      onChange={(e) => update(i, { amount: e.target.value })}
                      placeholder="ยอด"
                      className={`num block w-full text-right ${input}`}
                    />
                  </label>
                )}
              </div>
            ))}
            <div className="flex gap-3 text-sm">
              <button
                type="button"
                onClick={() => setRows((rs) => [...rs, { houseNo: "", amount: "" }])}
                className="text-accent hover:underline"
              >
                แบ่งจ่ายหลายหลัง
              </button>
              {split && (
                <button type="button" onClick={() => setRows((rs) => rs.slice(0, 1))} className="text-ink-soft hover:underline">
                  กลับเป็นหลังเดียว
                </button>
              )}
            </div>
            {!split && (
              <fieldset className="space-y-1.5 text-sm">
                <legend className="mb-1 text-ink-soft">จำไว้ใช้ครั้งหน้า</legend>
                <label className={`flex items-center gap-2 ${item.has_line_user ? "text-ink" : "text-ink-faint"}`}>
                  <input
                    type="checkbox"
                    checked={saveLineUser}
                    disabled={!item.has_line_user}
                    onChange={(e) => setSaveLineUser(e.target.checked)}
                    className="size-4 accent-accent"
                  />
                  บัญชี LINE ที่ส่งสลิปนี้
                </label>
                <label className={`flex items-center gap-2 ${item.sender_name ? "text-ink" : "text-ink-faint"}`}>
                  <input
                    type="checkbox"
                    checked={saveSender}
                    disabled={!item.sender_name}
                    onChange={(e) => setSaveSender(e.target.checked)}
                    className="size-4 accent-accent"
                  />
                  ชื่อบัญชีผู้โอน
                </label>
              </fieldset>
            )}
            {error && <p role="alert" className="text-sm text-unpaid">{error}</p>}
            <div className="flex gap-2 pt-1">
              <button
                type="submit"
                disabled={pending}
                className="rounded-md bg-accent px-3.5 py-2 text-sm font-medium text-white transition-colors hover:bg-accent-strong disabled:opacity-60"
              >
                {pending ? "กำลังบันทึก…" : "ผูกบ้านและบันทึกยอด"}
              </button>
              <button
                type="button"
                onClick={() => setRejecting(true)}
                className="rounded-md px-3 py-2 text-sm text-unpaid transition-colors hover:bg-unpaid-tint"
              >
                ปฏิเสธ
              </button>
            </div>
          </form>
        )
      ) : (
        <p className="text-sm text-ink-soft">
          {item.match_status === "REJECTED" ? "ไม่ถูกนำไปคิดยอด" : "บัญชีนี้ดูได้อย่างเดียว"}
        </p>
      )}
    </article>
  );
}
