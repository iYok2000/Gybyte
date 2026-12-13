import { Suspense } from "react";
import { ReviewQueue } from "./review-queue";

export default function ReviewPage() {
  return (
    <Suspense fallback={<p className="text-ink-faint">กำลังโหลด…</p>}>
      <ReviewQueue />
    </Suspense>
  );
}
