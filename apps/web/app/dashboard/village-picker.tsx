"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { api, type Village } from "@/lib/api";

// One village (single juristic person): go straight to it.
// Several villages (management company): list them.
export function VillagePicker() {
  const router = useRouter();
  const [villages, setVillages] = useState<Village[] | null>(null);
  const [error, setError] = useState(false);

  useEffect(() => {
    api<{ villages: Village[] }>("/villages")
      .then((r) => {
        if (r.villages.length === 1) router.replace(`/dashboard/${r.villages[0].id}`);
        else setVillages(r.villages);
      })
      .catch(() => setError(true));
  }, [router]);

  if (error) return <p className="text-unpaid">โหลดรายชื่อหมู่บ้านไม่สำเร็จ ลองรีเฟรชหน้านี้</p>;
  if (!villages) return <p className="text-ink-faint">กำลังโหลด…</p>;
  if (villages.length === 0)
    return <p className="text-ink-soft">บัญชีนี้ยังไม่มีสิทธิ์เข้าหมู่บ้านใด ติดต่อผู้ดูแลองค์กรเพื่อเพิ่มสิทธิ์</p>;

  return (
    <div>
      <h1 className="text-2xl font-semibold tracking-tight text-ink">เลือกหมู่บ้าน</h1>
      <ul className="mt-6 divide-y divide-line rounded-lg border border-line bg-surface">
        {villages.map((v) => (
          <li key={v.id}>
            <Link
              href={`/dashboard/${v.id}`}
              className="flex items-center justify-between px-4 py-3.5 text-ink no-underline transition-colors hover:bg-sunken"
            >
              <span className="font-medium">{v.name}</span>
              <span className="text-sm text-ink-faint">{v.role === "manager" ? "จัดการได้" : "ดูอย่างเดียว"}</span>
            </Link>
          </li>
        ))}
      </ul>
    </div>
  );
}
