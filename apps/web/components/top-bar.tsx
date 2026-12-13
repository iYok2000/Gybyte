"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { api, type User } from "@/lib/api";

export function TopBar() {
  const router = useRouter();
  const [user, setUser] = useState<User | null>(null);

  useEffect(() => {
    api<{ user: User }>("/auth/me")
      .then((r) => setUser(r.user))
      .catch(() => {});
  }, []);

  async function logout() {
    await api("/auth/logout", { method: "POST" }).catch(() => {});
    router.replace("/login");
  }

  return (
    <header className="border-b border-line bg-surface">
      <div className="mx-auto flex h-14 max-w-6xl items-center justify-between gap-4 px-5">
        <Link href="/dashboard" className="font-semibold tracking-tight text-ink no-underline">
          Gybyte <span className="font-normal text-ink-faint">ค่าส่วนกลาง</span>
        </Link>
        <div className="flex items-center gap-4 text-sm">
          {user && <span className="hidden text-ink-soft sm:inline">{user.email}</span>}
          <button
            type="button"
            onClick={logout}
            className="rounded-md px-2.5 py-1.5 text-ink-soft transition-colors hover:bg-sunken hover:text-ink"
          >
            ออกจากระบบ
          </button>
        </div>
      </div>
    </header>
  );
}
