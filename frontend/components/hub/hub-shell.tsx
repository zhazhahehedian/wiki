"use client";

import { useEffect, useState, type ReactNode } from "react";
import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import {
  Boxes,
  LayoutDashboard,
  BookOpen,
  Bot,
  Library,
  FlaskConical,
  Send,
  Settings,
  Menu,
  LogOut,
  ShieldCheck,
  ScrollText,
  BookOpenText,
  ChevronRight,
} from "lucide-react";
import { getGovernanceIdentity } from "@/lib/api/registry";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";
import { AuthErrorState } from "@/components/auth/auth-error-state";
import { useSessionExpired } from "@/components/auth/auth-session-boundary";
import { Button } from "@/components/ui/button";
import {
  Sheet,
  SheetContent,
  SheetTitle,
  SheetDescription,
} from "@/components/ui/sheet";
import { APIError } from "@/lib/api/client";
import { getAuthenticatedUser } from "@/lib/auth-state";
import { useAuth, useLogout } from "@/lib/hooks/use-auth";
import { cn } from "@/lib/utils";

const workspaceNav = [
  { href: "/hub", label: "仪表盘", icon: LayoutDashboard },
  { href: "/hub/registry", label: "能力市场", icon: Library },
  { href: "/hub/knowledge", label: "知识服务", icon: BookOpen },
  { href: "/hub/agents", label: "Agent 中心", icon: Bot },
  { href: "/hub/playground", label: "游乐场", icon: FlaskConical },
  { href: "/hub/publications", label: "我的发布", icon: Send },
];

const referenceNav = [
  { href: "/hub/settings", label: "设置", icon: Settings },
  { href: "/hub/guide", label: "操作说明", icon: BookOpenText },
  { href: "/hub/api-docs", label: "接口文档", icon: BookOpenText },
];

const navigation = [...workspaceNav, ...referenceNav];

export function HubShell({ children }: { children: ReactNode }) {
  const pathname = usePathname();
  const router = useRouter();
  const queryClient = useQueryClient();
  const auth = useAuth();
  const logout = useLogout();
  const expired = useSessionExpired();
  const [mobileOpen, setMobileOpen] = useState(false);
  const [signedOut, setSignedOut] = useState(false);
  const user = getAuthenticatedUser(auth, expired || signedOut);
  const governance = useQuery({
    queryKey: ["registry", "identity"],
    queryFn: ({ signal }) => getGovernanceIdentity(signal),
    enabled: !!user,
    refetchInterval: 30_000,
  });
  const unauthorized =
    expired ||
    signedOut ||
    (auth.isError &&
      auth.error instanceof APIError &&
      auth.error.status === 401);

  useEffect(() => {
    if (unauthorized) router.replace("/login");
  }, [unauthorized, router]);

  async function signOut() {
    try {
      await logout.mutateAsync();
      setSignedOut(true);
      queryClient.clear();
      router.replace("/login");
    } catch {
      toast.error("退出登录失败，请重试。");
    }
  }

  if (unauthorized) return <Status message="正在跳转登录…" />;
  if (auth.isError)
    return (
      <AuthErrorState
        onRetry={() => void auth.refetch()}
        retrying={auth.isFetching}
      />
    );
  if (!user) return <Status message="正在验证登录状态…" />;

  const isActive = (href: string) =>
    pathname === href || (href !== "/hub" && pathname.startsWith(`${href}/`));
  const title =
    navigation.find((item) => isActive(item.href))?.label ??
    {
      "/hub/reviews": "审核队列",
      "/hub/audit": "审计日志",
      "/hub/profiles": "用户与审核授权",
    }[pathname] ??
    "能力中心";
  const isPlayground = pathname === "/hub/playground";
  const sidebar = (
    <div className="flex h-full flex-col border-r border-slate-200/80 bg-white text-slate-600">
      <Link
        href="/hub"
        onClick={() => setMobileOpen(false)}
        className="group flex items-center gap-3 px-5 py-5 text-slate-900"
      >
        <span className="flex size-9 items-center justify-center rounded-xl bg-gradient-to-br from-[#486484] to-[#2f4560] text-white shadow-sm ring-1 ring-[#486484]/20 transition-transform duration-200 group-hover:scale-[1.03]">
          <Boxes className="size-5" aria-hidden="true" />
        </span>
        <span>
          <span className="block text-[15px] font-semibold tracking-tight text-slate-900">
            能力中心
          </span>
          <span className="block text-[10px] font-medium tracking-[0.18em] text-slate-400">
            CAPABILITY HUB
          </span>
        </span>
      </Link>

      <div className="min-h-0 flex-1 overflow-y-auto px-3 pb-4">
        <p className="px-3 pb-2 pt-3 text-[11px] font-medium tracking-wider text-slate-400">
          工作空间
        </p>
        <nav aria-label="主导航" className="space-y-0.5">
          {workspaceNav.map(({ href, label, icon: Icon }) => {
            const active = isActive(href);
            return (
              <Link
                key={href}
                href={href}
                aria-current={active ? "page" : undefined}
                onClick={() => setMobileOpen(false)}
                className={cn(
                  "group relative flex items-center gap-3 rounded-lg px-3 py-2 text-[13px] transition-all focus-visible:outline-2 focus-visible:outline-primary",
                  active
                    ? "bg-[#486484]/[0.09] font-medium text-[#2c435c]"
                    : "text-slate-600 hover:bg-slate-100/80 hover:text-slate-900",
                )}
              >
                {active && (
                  <span
                    aria-hidden="true"
                    className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-[#486484]"
                  />
                )}
                <Icon
                  className={cn(
                    "size-[17px] transition-colors",
                    active
                      ? "text-[#486484]"
                      : "text-slate-400 group-hover:text-slate-600",
                  )}
                  aria-hidden="true"
                />
                {label}
                {active && (
                  <ChevronRight
                    className="ml-auto size-3.5 text-[#486484]/70"
                    aria-hidden="true"
                  />
                )}
              </Link>
            );
          })}
          <p className="px-3 pb-1.5 pt-5 text-[11px] font-medium tracking-wider text-slate-400">
            文档与设置
          </p>
          {referenceNav.map(({ href, label, icon: Icon }) => {
            const active = isActive(href);
            return (
              <Link
                key={href}
                href={href}
                aria-current={active ? "page" : undefined}
                onClick={() => setMobileOpen(false)}
                className={cn(
                  "group relative flex items-center gap-3 rounded-lg px-3 py-2 text-[13px] transition-all focus-visible:outline-2 focus-visible:outline-primary",
                  active
                    ? "bg-[#486484]/[0.09] font-medium text-[#2c435c]"
                    : "text-slate-600 hover:bg-slate-100/80 hover:text-slate-900",
                )}
              >
                {active && (
                  <span
                    aria-hidden="true"
                    className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-[#486484]"
                  />
                )}
                <Icon
                  className={cn(
                    "size-[17px] transition-colors",
                    active
                      ? "text-[#486484]"
                      : "text-slate-400 group-hover:text-slate-600",
                  )}
                  aria-hidden="true"
                />
                {label}
                {active && (
                  <ChevronRight
                    className="ml-auto size-3.5 text-[#486484]/70"
                    aria-hidden="true"
                  />
                )}
              </Link>
            );
          })}
        </nav>

        {(governance.data?.is_admin || governance.data?.is_reviewer) && (
          <div className="mt-5 border-t border-slate-100 pt-4">
            <p className="px-3 pb-1.5 text-[11px] font-medium tracking-wider text-slate-400">
              治理
            </p>
            <div className="space-y-0.5">
              {[
                { href: "/hub/reviews", label: "审核队列", icon: ShieldCheck },
                ...(governance.data?.is_admin
                  ? [
                      { href: "/hub/audit", label: "审计日志", icon: ScrollText },
                      {
                        href: "/hub/profiles",
                        label: "用户与审核授权",
                        icon: Settings,
                      },
                    ]
                  : []),
              ].map(({ href, label, icon: Icon }) => {
                const active = isActive(href);
                return (
                  <Link
                    key={href}
                    href={href}
                    onClick={() => setMobileOpen(false)}
                    aria-current={active ? "page" : undefined}
                    className={cn(
                      "group relative flex items-center gap-3 rounded-lg px-3 py-2 text-[13px] transition-all focus-visible:outline-2 focus-visible:outline-primary",
                      active
                        ? "bg-[#486484]/[0.09] font-medium text-[#2c435c]"
                        : "text-slate-600 hover:bg-slate-100/80 hover:text-slate-900",
                    )}
                  >
                    {active && (
                      <span
                        aria-hidden="true"
                        className="absolute inset-y-1.5 left-0 w-[3px] rounded-full bg-[#486484]"
                      />
                    )}
                    <Icon
                      className={cn(
                        "size-4 transition-colors",
                        active
                          ? "text-[#486484]"
                          : "text-slate-400 group-hover:text-slate-600",
                      )}
                      aria-hidden="true"
                    />
                    {label}
                  </Link>
                );
              })}
            </div>
          </div>
        )}
      </div>

      <div className="border-t border-slate-100 p-3">
        <div className="flex min-w-0 items-center gap-2.5 rounded-xl bg-slate-50/90 px-2.5 py-2 ring-1 ring-slate-200/60">
          <span className="flex size-8 shrink-0 items-center justify-center rounded-full bg-gradient-to-br from-[#486484]/15 to-[#486484]/25 text-xs font-semibold text-[#2c435c] ring-1 ring-[#486484]/20">
            {(user.display_name || "用户").slice(0, 1)}
          </span>
          <div className="min-w-0 flex-1">
            <span className="block truncate text-xs font-medium text-slate-800">
              {user.display_name || "飞书用户"}
            </span>
            {(governance.data?.is_admin || governance.data?.is_reviewer) && (
              <span className="block truncate text-[10px] text-slate-500">
                {governance.data?.is_admin ? "平台管理员" : "平台审核员"}
              </span>
            )}
          </div>
          <button
            type="button"
            onClick={() => void signOut()}
            disabled={logout.isPending}
            aria-label="退出登录"
            className="rounded-lg p-1.5 text-slate-400 transition hover:bg-white hover:text-slate-900 hover:shadow-2xs disabled:opacity-50"
          >
            <LogOut className="size-4" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>
  );

  return (
    <div className="flex min-h-screen bg-[#f7f8fa] text-slate-900">
      <a
        href="#hub-content"
        className="sr-only z-[60] rounded bg-white p-3 focus:not-sr-only focus:fixed focus:left-4 focus:top-4"
      >
        跳到主要内容
      </a>
      <aside className="fixed inset-y-0 left-0 z-30 hidden w-[232px] lg:block">
        {sidebar}
      </aside>
      <Sheet open={mobileOpen} onOpenChange={setMobileOpen}>
        <SheetContent
          side="left"
          className="gap-0 border-slate-200 bg-white p-0 text-slate-900"
          showCloseButton={true}
        >
          <SheetTitle className="sr-only">能力中心导航</SheetTitle>
          <SheetDescription className="sr-only">
            选择工作空间中的页面
          </SheetDescription>
          {sidebar}
        </SheetContent>
      </Sheet>
      <div
        className={cn(
          "min-w-0 flex-1 lg:pl-[232px]",
          isPlayground && "flex h-dvh flex-col overflow-hidden",
        )}
      >
        <header className="sticky top-0 z-20 flex h-14 shrink-0 items-center justify-between gap-4 border-b border-slate-200/80 bg-white/85 px-5 backdrop-blur-md sm:px-7">
          <div className="flex items-center gap-2.5">
            <Button
              variant="ghost"
              size="icon"
              className="lg:hidden"
              aria-label="打开导航"
              onClick={() => setMobileOpen(true)}
            >
              <Menu className="size-5" />
            </Button>
            <span className="text-xs font-medium text-slate-400">工作空间</span>
            <ChevronRight className="size-3.5 text-slate-300" />
            <span className="text-sm font-semibold tracking-tight text-slate-800">
              {title}
            </span>
          </div>
          <span className="inline-flex items-center gap-1.5 rounded-full border border-slate-200/90 bg-slate-50/80 px-2.5 py-1 text-[11px] font-medium text-slate-500">
            <span
              aria-hidden="true"
              className="size-1.5 rounded-full bg-emerald-500"
            />
            内部平台
          </span>
        </header>
        <main
          id="hub-content"
          className={cn(
            "w-full",
            isPlayground
              ? "min-h-0 flex-1 p-2 sm:p-3"
              : "px-5 py-6 sm:px-7 sm:py-7",
          )}
        >
          {children}
        </main>
      </div>
    </div>
  );
}

function Status({ message }: { message: string }) {
  return (
    <main className="flex min-h-screen items-center justify-center">
      <p role="status" className="text-sm text-muted-foreground">
        {message}
      </p>
    </main>
  );
}
