import { Suspense } from "react";
import { LoginForm } from "./login-form";

export const metadata = { title: "เข้าสู่ระบบ · Gybyte" };

export default function LoginPage() {
  return (
    <main className="flex flex-1 items-center justify-center px-5 py-16">
      <div className="w-full max-w-sm">
        <h1 className="text-2xl font-semibold tracking-tight text-ink">เข้าสู่ระบบนิติบุคคล</h1>
        <p className="mt-2 text-sm text-ink-soft">ดูสถานะค่าส่วนกลางและตรวจสลิปที่รอผูกบ้านเลขที่</p>
        <Suspense>
          <LoginForm />
        </Suspense>
      </div>
    </main>
  );
}
