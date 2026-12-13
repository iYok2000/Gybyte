"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

export function VillageNav({ villageId, name, queue }: { villageId: string; name: string; queue?: number }) {
  const path = usePathname();
  const tabs = [
    { href: `/dashboard/${villageId}`, label: "สถานะรายเดือน" },
    { href: `/dashboard/${villageId}/review`, label: "รอตรวจสอบ", count: queue },
  ];
  return (
    <div className="mb-6">
      <h1 className="text-2xl font-semibold tracking-tight text-balance text-ink">{name || "\u00a0"}</h1>
      <nav className="mt-4 flex gap-1 border-b border-line" aria-label="เมนูหมู่บ้าน">
        {tabs.map((t) => {
          const active = path === t.href;
          return (
            <Link
              key={t.href}
              href={t.href}
              aria-current={active ? "page" : undefined}
              className={`-mb-px flex items-center gap-2 border-b-2 px-3 py-2.5 text-sm no-underline transition-colors ${
                active ? "border-accent font-medium text-ink" : "border-transparent text-ink-soft hover:text-ink"
              }`}
            >
              {t.label}
              {!!t.count && (
                <span className="num rounded-full bg-partial-tint px-2 py-0.5 text-xs font-medium text-partial">
                  {t.count}
                </span>
              )}
            </Link>
          );
        })}
      </nav>
    </div>
  );
}
