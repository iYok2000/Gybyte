import { Suspense } from "react";
import { MonthlyStatus } from "./monthly-status";

export default function VillagePage() {
  return (
    <Suspense fallback={<p className="text-ink-faint">กำลังโหลด…</p>}>
      <MonthlyStatus />
    </Suspense>
  );
}
