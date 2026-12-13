"use client";

import { useParams } from "next/navigation";
import { useCallback, useEffect, useState } from "react";
import { VillageNav } from "@/components/village-nav";
import { api, type House, type QueueItem, type Summary } from "@/lib/api";
import { SlipCard } from "./slip-card";

type Tab = "open" | "rejected";

export function ReviewQueue() {
  const { villageId } = useParams<{ villageId: string }>();
  const [tab, setTab] = useState<Tab>("open");
  const [items, setItems] = useState<QueueItem[] | null>(null);
  const [houses, setHouses] = useState<House[]>([]);
  const [village, setVillage] = useState<{ name: string; role?: string }>({ name: "" });
  const [error, setError] = useState("");

  const load = useCallback(
    () =>
      api<{ items: QueueItem[] }>(`/villages/${villageId}/review-queue${tab === "rejected" ? "?status=rejected" : ""}`)
        .then((r) => {
          setError("");
          setItems(r.items);
        })
        .catch(() => setError("โหลดรายการไม่สำเร็จ ลองรีเฟรชหน้านี้")),
    [villageId, tab],
  );

  useEffect(() => {
    load();
  }, [load]);

  useEffect(() => {
    api<{ houses: House[] }>(`/villages/${villageId}/houses`).then((r) => setHouses(r.houses)).catch(() => {});
    api<Summary & { village: { name: string; role?: string } }>(`/villages/${villageId}/summary`)
      .then((r) => setVillage(r.village))
      .catch(() => {});
  }, [villageId]);

  const openCount = tab === "open" ? items?.length : undefined;

  return (
    <div>
      <VillageNav villageId={villageId} name={village.name} queue={openCount} />

      <div className="flex gap-1.5" role="group" aria-label="ประเภทรายการ">
        {(
          [
            ["open", "รอผูกบ้าน / รอตัดสินใจ"],
            ["rejected", "ถูกปฏิเสธ"],
          ] as const
        ).map(([key, label]) => (
          <button
            key={key}
            type="button"
            aria-pressed={tab === key}
            onClick={() => {
              setItems(null);
              setTab(key);
            }}
            className={`rounded-full border px-3 py-1 text-sm transition-colors ${
              tab === key ? "border-ink bg-ink text-paper" : "border-line-strong bg-surface text-ink-soft hover:text-ink"
            }`}
          >
            {label}
          </button>
        ))}
      </div>

      {error && (
        <p role="alert" className="mt-4 rounded-md bg-unpaid-tint px-3 py-2 text-sm text-unpaid">
          {error}
        </p>
      )}
      {!items && !error && <p className="mt-6 text-ink-faint">กำลังโหลด…</p>}
      {items?.length === 0 && (
        <p className="mt-8 text-ink-soft">
          {tab === "open"
            ? "ไม่มีสลิปค้างตรวจ สลิปที่บอทจับคู่บ้านเลขที่ได้จะถูกบันทึกเข้าสถานะรายเดือนโดยอัตโนมัติ"
            : "ยังไม่มีสลิปที่ถูกปฏิเสธ"}
        </p>
      )}

      <ul className="mt-6 space-y-4">
        {items?.map((it) => (
          <li key={it.id}>
            <SlipCard
              item={it}
              villageId={villageId}
              houses={houses}
              canEdit={village.role === "manager" && tab === "open"}
              onDone={load}
            />
          </li>
        ))}
      </ul>
    </div>
  );
}
