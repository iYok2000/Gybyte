"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { useState } from "react";
import { api, ApiError } from "@/lib/api";

const MESSAGES: Record<string, string> = {
  invalid_credentials: "อีเมลหรือรหัสผ่านไม่ถูกต้อง",
  too_many_attempts: "ลองเข้าสู่ระบบหลายครั้งเกินไป รอ 15 นาทีแล้วลองใหม่",
  invalid_request: "กรอกอีเมลให้ถูกรูปแบบ",
};

export function LoginForm() {
  const router = useRouter();
  const params = useSearchParams();
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);

  async function onSubmit(e: React.FormEvent<HTMLFormElement>) {
    e.preventDefault();
    const form = new FormData(e.currentTarget);
    setPending(true);
    setError("");
    try {
      await api("/auth/login", {
        method: "POST",
        body: JSON.stringify({ email: form.get("email"), password: form.get("password") }),
      });
      const next = params.get("next");
      router.replace(next?.startsWith("/dashboard") ? next : "/dashboard");
    } catch (err) {
      const code = err instanceof ApiError ? err.code : "";
      setError(MESSAGES[code] ?? "เข้าสู่ระบบไม่สำเร็จ ลองใหม่อีกครั้ง");
      setPending(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="mt-8 space-y-5" noValidate>
      <label className="block">
        <span className="text-sm font-medium text-ink">อีเมล</span>
        <input
          name="email"
          type="email"
          autoComplete="username"
          required
          className="mt-1.5 block w-full rounded-md border border-line-strong bg-surface px-3 py-2.5 text-ink outline-none transition-colors focus:border-accent"
        />
      </label>
      <label className="block">
        <span className="text-sm font-medium text-ink">รหัสผ่าน</span>
        <input
          name="password"
          type="password"
          autoComplete="current-password"
          required
          className="mt-1.5 block w-full rounded-md border border-line-strong bg-surface px-3 py-2.5 text-ink outline-none transition-colors focus:border-accent"
        />
      </label>
      {error && (
        <p role="alert" className="rounded-md bg-unpaid-tint px-3 py-2 text-sm text-unpaid">
          {error}
        </p>
      )}
      <button
        type="submit"
        disabled={pending}
        className="w-full rounded-md bg-accent px-4 py-2.5 font-medium text-white transition-colors hover:bg-accent-strong disabled:cursor-wait disabled:opacity-70"
      >
        {pending ? "กำลังเข้าสู่ระบบ…" : "เข้าสู่ระบบ"}
      </button>
    </form>
  );
}
