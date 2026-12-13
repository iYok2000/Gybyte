import { TopBar } from "@/components/top-bar";

export default function DashboardLayout({ children }: LayoutProps<"/dashboard">) {
  return (
    <>
      <TopBar />
      <main className="mx-auto w-full max-w-6xl flex-1 px-5 py-8">{children}</main>
    </>
  );
}
