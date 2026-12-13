"use client";

import Link from "next/link";
import { useParams } from "next/navigation";
import { useCallback, useEffect, useMemo, useState } from "react";
import { VillageNav } from "@/components/village-nav";
import { api, currentPeriod, formatBaht, type HouseStatus, type Summary } from "@/lib/api";

type Filter = "all" | "red" | "yellow" | "green";

const STATUS: Record<HouseStatus["color"], { label: (s: HouseStatus) => string; dot: string; text: string }> = {
  green: { label: (s) => (s.due_status === "waived" ? "ยกเว้น" : "ชำระแล้ว"), dot: "bg-paid", text: "text-paid" },
  yellow: { label: () => "ชำระบางส่วน", dot: "bg-partial", text: "text-partial" },
  red: { label: (s) => (s.due_status === "none" ? "ยังไม่ออกยอด" : "ค้างชำระ"), dot: "bg-unpaid", text: "text-unpaid" },
};

export function MonthlyStatus() {
  const { villageId } = useParams<{ villageId: string }>();
  const [period, setPeriod] = useState(currentPeriod);
  const [data, setData] = useState<(Summary & { village: Summary["village"] & { role?: string } }) | null>(null);
  const [error, setError] = useState("");
  const [filter, setFilter] = useState<Filter>("all");
  const [generating, setGenerating] = useState(false);

  const load = useCallback(
    () =>
      api<Summary>(`/villages/${villageId}/summary?period=${period}`)
        .then((d) => {
          setError("");
          setData(d);
        })
        .catch(() => setError("โหลดข้อมูลเดือนนี้ไม่สำเร็จ ลองรีเฟรชหน้านี้")),
    [villageId, period],
  );

  useEffect(() => {
    load();
  }, [load]);

  const rows = useMemo(
    () => (data?.houses ?? []).filter((h) => filter === "all" || h.color === filter),
    [data, filter],
  );
  const isManager = data?.village.role === "manager";
  const noDues = !!data && data.houses.length > 0 && data.houses.every((h) => h.due_status === "none");

  async function generate() {
    setGenerating(true);
    try {
      await api(`/villages/${villageId}/dues/generate`, { method: "POST", body: JSON.stringify({ period }) });
      load();
    } catch {
      setError("ออกยอดไม่สำเร็จ ตรวจว่าหมู่บ้านมีอัตราค่าส่วนกลางสำหรับเดือนนี้");
    } finally {
      setGenerating(false);
    }
  }

  const q = data?.reply_quota;

  return (
    <div>
      <VillageNav villageId={villageId} name={data?.village.name ?? ""} queue={data?.review_queue} />

      <div className="flex flex-wrap items-end justify-between gap-4">
        <label className="block">
          <span className="text-sm text-ink-soft">เดือน</span>
          <input
            type="month"
            value={period}
            onChange={(e) => e.target.value && setPeriod(e.target.value)}
            className="num mt-1 block rounded-md border border-line-strong bg-surface px-3 py-2 text-ink outline-none focus:border-accent"
          />
        </label>
        <div className="flex flex-wrap gap-2">
          {isManager && (
            <button
              type="button"
              onClick={generate}
              disabled={generating}
              className="rounded-md border border-line-strong bg-surface px-3.5 py-2 text-sm text-ink transition-colors hover:bg-sunken disabled:opacity-60"
            >
              {generating ? "กำลังออกยอด…" : "ออกยอดเดือนนี้"}
            </button>
          )}
          <a
            href={`/api/v1/villages/${villageId}/reports/income.xlsx?period=${period}`}
            className="inline-flex items-center gap-2 rounded-md bg-accent px-3.5 py-2 text-sm font-medium text-white no-underline transition-colors hover:bg-accent-strong"
          >
            <svg aria-hidden viewBox="0 0 16 16" className="size-4" fill="none" stroke="currentColor" strokeWidth="1.6">
              <path d="M8 2.5v8m0 0L5 7.5m3 3 3-3M3 12.5h10" strokeLinecap="round" strokeLinejoin="round" />
            </svg>
            ส่งออก Excel
          </a>
        </div>
      </div>

      {error && (
        <p role="alert" className="mt-4 rounded-md bg-unpaid-tint px-3 py-2 text-sm text-unpaid">
          {error}
        </p>
      )}

      {data && (
        <>
          <dl className="mt-6 grid gap-x-10 gap-y-3 border-y border-line py-4 text-sm sm:grid-cols-[auto_auto_1fr]">
            <div>
              <dt className="text-ink-soft">รับแล้ว / เรียกเก็บ</dt>
              <dd className="num mt-0.5 text-lg font-semibold text-ink">
                {formatBaht(data.total_paid)} <span className="font-normal text-ink-faint">/ {formatBaht(data.total_due)} บาท</span>
              </dd>
            </div>
            <div>
              <dt className="text-ink-soft">หลังคาเรือน</dt>
              <dd className="num mt-0.5 text-lg font-semibold text-ink">
                <span className="text-paid">{data.counts.green}</span>
                <span className="mx-1.5 font-normal text-ink-faint">·</span>
                <span className="text-partial">{data.counts.yellow}</span>
                <span className="mx-1.5 font-normal text-ink-faint">·</span>
                <span className="text-unpaid">{data.counts.red}</span>
              </dd>
            </div>
            {q && (
              <div className="sm:justify-self-end sm:text-right">
                <dt className="text-ink-soft">โควตาตอบกลับ LINE เดือนนี้</dt>
                <dd className={`num mt-0.5 ${q.degraded ? "text-unpaid" : "text-ink"}`}>
                  {q.units_used.toLocaleString("th-TH")} / {q.degrade_ceiling.toLocaleString("th-TH")}
                  <span className="text-ink-faint"> (เกณฑ์ {Math.round(q.degrade_threshold * 100)}% ของ {q.units_limit.toLocaleString("th-TH")})</span>
                  {q.degraded && <span className="block text-xs">บอทหยุดตอบในกลุ่มแล้ว ระบบยังบันทึกสลิปตามปกติ</span>}
                </dd>
              </div>
            )}
          </dl>

          {data.review_queue > 0 && (
            <p className="mt-4 rounded-md bg-partial-tint px-3 py-2.5 text-sm text-partial">
              มีสลิป {data.review_queue} รายการรอผูกบ้านเลขที่{" "}
              <Link href={`/dashboard/${villageId}/review`} className="font-medium text-partial underline">
                ไปตรวจสอบ
              </Link>
            </p>
          )}

          <div className="mt-6 flex flex-wrap gap-1.5" role="group" aria-label="กรองสถานะ">
            {(
              [
                ["all", "ทั้งหมด", data.houses.length],
                ["red", "ค้างชำระ", data.counts.red],
                ["yellow", "บางส่วน", data.counts.yellow],
                ["green", "ชำระแล้ว", data.counts.green],
              ] as const
            ).map(([key, label, n]) => (
              <button
                key={key}
                type="button"
                aria-pressed={filter === key}
                onClick={() => setFilter(key)}
                className={`rounded-full border px-3 py-1 text-sm transition-colors ${
                  filter === key
                    ? "border-ink bg-ink text-paper"
                    : "border-line-strong bg-surface text-ink-soft hover:text-ink"
                }`}
              >
                {label} <span className="num opacity-70">{n}</span>
              </button>
            ))}
          </div>

          {noDues ? (
            <p className="mt-6 text-ink-soft">
              ยังไม่ได้ออกยอดค่าส่วนกลางของเดือนนี้{isManager ? " กด “ออกยอดเดือนนี้” เพื่อคำนวณจากอัตราของหมู่บ้าน" : ""}
            </p>
          ) : (
            <div className="mt-4 overflow-x-auto rounded-lg border border-line bg-surface">
              <table className="w-full min-w-[640px] text-sm">
                <thead className="bg-sunken text-left text-ink-soft">
                  <tr>
                    <th className="px-4 py-2.5 font-medium">บ้านเลขที่</th>
                    <th className="px-4 py-2.5 font-medium">เจ้าของ</th>
                    <th className="px-4 py-2.5 text-right font-medium">เรียกเก็บ</th>
                    <th className="px-4 py-2.5 text-right font-medium">ชำระแล้ว</th>
                    <th className="px-4 py-2.5 text-right font-medium">คงค้าง</th>
                    <th className="px-4 py-2.5 font-medium">สถานะ</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {rows.map((h) => {
                    const s = STATUS[h.color];
                    const left = Number(h.amount_due) - Number(h.amount_paid);
                    return (
                      <tr key={h.house_id} className="hover:bg-paper">
                        <td className="num px-4 py-2.5 font-medium text-ink">{h.house_no}</td>
                        <td className="px-4 py-2.5 text-ink-soft">{h.owner_name || "–"}</td>
                        <td className="num px-4 py-2.5 text-right">{formatBaht(h.amount_due)}</td>
                        <td className="num px-4 py-2.5 text-right">{formatBaht(h.amount_paid)}</td>
                        <td className={`num px-4 py-2.5 text-right ${left > 0 ? "text-ink" : "text-ink-faint"}`}>
                          {formatBaht(left)}
                        </td>
                        <td className="px-4 py-2.5">
                          <span className={`inline-flex items-center gap-2 ${s.text}`}>
                            <span aria-hidden className={`size-2 rounded-full ${s.dot}`} />
                            {s.label(h)}
                          </span>
                        </td>
                      </tr>
                    );
                  })}
                  {rows.length === 0 && (
                    <tr>
                      <td colSpan={6} className="px-4 py-8 text-center text-ink-faint">
                        ไม่มีบ้านในสถานะนี้
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          )}
        </>
      )}
    </div>
  );
}
