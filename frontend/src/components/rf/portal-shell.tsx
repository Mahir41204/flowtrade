import { useState } from "react";
import { Link, Outlet, useNavigate, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import {
  LayoutDashboard,
  Store,
  Bot,
  Beaker,
  TrendingUp,
  Plug,
  Bell,
  History,
  LineChart,
  ShieldAlert,
  Settings,
  LogOut,
  Layers,
  Menu,
  X,
  ShieldCheck,
  Star,
} from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { notificationsApi } from "@/lib/api/resources";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

const NAV = [
  { to: "/app", label: "Dashboard", icon: LayoutDashboard },
  { to: "/app/watchlist", label: "Watchlist", icon: Star },
  { to: "/app/marketplace", label: "Marketplace", icon: Store },
  { to: "/app/automations", label: "Automations", icon: Bot },
  { to: "/app/paper", label: "Paper trading", icon: Beaker },
  { to: "/app/trade", label: "Manual trade", icon: TrendingUp },
  { to: "/app/brokers", label: "Brokers", icon: Plug },
  { to: "/app/trades", label: "Trade history", icon: History },
  { to: "/app/analytics", label: "Analytics", icon: LineChart },
  { to: "/app/risk", label: "Risk controls", icon: ShieldAlert },
  { to: "/app/notifications", label: "Notifications", icon: Bell },
  { to: "/app/settings", label: "Settings", icon: Settings },
] as const;

export function PortalShell() {
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (r) => r.location.pathname });
  const [mobileOpen, setMobileOpen] = useState(false);

  // The trading engine itself now runs autonomously server-side (Go), on
  // an 8-second tick, independent of whether anyone has this tab open --
  // so all this needs is to poll for new notifications rather than run
  // anything client-side. Matches the engine's own tick cadence.
  const { data: notifications } = useQuery({
    queryKey: ["notifications", "unread-count", user?.id],
    queryFn: () => notificationsApi.list(),
    enabled: !!user,
    refetchInterval: 8000,
  });
  const unread = (notifications ?? []).filter((n) => !n.read_at).length;

  async function signOut() {
    authApi.logout();
    toast.success("Signed out");
    navigate({ to: "/" });
  }

  const isActive = (to: string, exact?: boolean) =>
    exact ? pathname === to : pathname.startsWith(to);

  return (
    <div className="flex min-h-screen w-full bg-background">
      {/* Sidebar - desktop */}
      <aside className="hidden w-64 shrink-0 flex-col border-r border-sidebar-border bg-sidebar lg:flex">
        <div className="flex h-16 items-center gap-2 border-b border-sidebar-border px-6">
          <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
            <Layers className="h-4 w-4" />
          </div>
          <span className="text-base font-semibold tracking-tight text-sidebar-foreground">
            RuleForge
          </span>
        </div>
        <nav className="flex-1 space-y-0.5 overflow-y-auto p-3">
          {NAV.map((item) => {
            const active = isActive(item.to, item.to === "/app");
            return (
              <Link
                key={item.to}
                to={item.to}
                className={cn(
                  "group flex items-center gap-3 rounded-md px-3 py-2 text-sm transition-colors",
                  active
                    ? "bg-sidebar-accent text-sidebar-accent-foreground"
                    : "text-sidebar-foreground/70 hover:bg-sidebar-accent/50 hover:text-sidebar-foreground",
                )}
              >
                <item.icon
                  className={cn("h-4 w-4", active ? "text-primary" : "text-sidebar-foreground/60")}
                />
                <span className="flex-1">{item.label}</span>
                {item.to === "/app/notifications" && unread > 0 && (
                  <span className="num rounded-full bg-primary/20 px-2 py-0.5 text-[10px] text-primary">
                    {unread}
                  </span>
                )}
              </Link>
            );
          })}
          {isAdmin && (
            <>
              <div className="my-3 h-px bg-sidebar-border" />
              <Link
                to="/admin"
                className={cn(
                  "flex items-center gap-3 rounded-md px-3 py-2 text-sm",
                  isActive("/admin")
                    ? "bg-sidebar-accent text-sidebar-accent-foreground"
                    : "text-sidebar-foreground/60 hover:bg-sidebar-accent/50",
                )}
              >
                <ShieldCheck className="h-4 w-4" /> Admin
              </Link>
            </>
          )}
        </nav>
        <div className="border-t border-sidebar-border p-3">
          <div className="flex items-center gap-3 rounded-md px-2 py-2">
            <div className="grid h-8 w-8 place-items-center rounded-full bg-surface-3 text-xs uppercase text-sidebar-foreground">
              {user?.email?.[0] ?? "U"}
            </div>
            <div className="min-w-0 flex-1">
              <p className="truncate text-sm text-sidebar-foreground">{user?.email ?? "…"}</p>
              <p className="text-[10px] text-muted-foreground">{isAdmin ? "Admin" : "Investor"}</p>
            </div>
            <Button
              variant="ghost"
              size="icon"
              className="h-8 w-8"
              onClick={signOut}
              aria-label="Sign out"
            >
              <LogOut className="h-4 w-4" />
            </Button>
          </div>
        </div>
      </aside>

      {/* Mobile drawer trigger */}
      <header className="fixed inset-x-0 top-0 z-40 flex h-14 items-center justify-between border-b border-border bg-background/80 px-4 backdrop-blur lg:hidden">
        <button aria-label="Menu" onClick={() => setMobileOpen(true)}>
          <Menu className="h-5 w-5" />
        </button>
        <div className="flex items-center gap-2">
          <div className="grid h-7 w-7 place-items-center rounded-md gradient-primary text-primary-foreground">
            <Layers className="h-4 w-4" />
          </div>
          <span className="text-sm font-semibold">RuleForge</span>
        </div>
        <Link to="/app/notifications" className="relative">
          <Bell className="h-5 w-5" />
          {unread > 0 && (
            <span className="absolute -right-1 -top-1 grid h-4 w-4 place-items-center rounded-full bg-primary text-[10px] text-primary-foreground">
              {unread}
            </span>
          )}
        </Link>
      </header>

      {/* Mobile drawer */}
      {mobileOpen && (
        <div className="fixed inset-0 z-50 flex lg:hidden">
          <div className="absolute inset-0 bg-black/60" onClick={() => setMobileOpen(false)} />
          <aside className="relative flex w-72 flex-col bg-sidebar">
            <div className="flex h-14 items-center justify-between border-b border-sidebar-border px-4">
              <span className="text-sm font-semibold">RuleForge</span>
              <button onClick={() => setMobileOpen(false)}>
                <X className="h-5 w-5" />
              </button>
            </div>
            <nav className="flex-1 space-y-0.5 overflow-y-auto p-3">
              {NAV.map((item) => (
                <Link
                  key={item.to}
                  to={item.to}
                  onClick={() => setMobileOpen(false)}
                  className={cn(
                    "flex items-center gap-3 rounded-md px-3 py-2 text-sm",
                    isActive(item.to, item.to === "/app")
                      ? "bg-sidebar-accent"
                      : "text-sidebar-foreground/70",
                  )}
                >
                  <item.icon className="h-4 w-4" /> {item.label}
                </Link>
              ))}
              {isAdmin && (
                <Link
                  to="/admin"
                  onClick={() => setMobileOpen(false)}
                  className="flex items-center gap-3 rounded-md px-3 py-2 text-sm text-sidebar-foreground/70"
                >
                  <ShieldCheck className="h-4 w-4" /> Admin
                </Link>
              )}
            </nav>
            <button
              onClick={signOut}
              className="flex items-center gap-3 border-t border-sidebar-border px-6 py-4 text-sm text-sidebar-foreground/70"
            >
              <LogOut className="h-4 w-4" /> Sign out
            </button>
          </aside>
        </div>
      )}

      {/* Main */}
      <main className="min-w-0 flex-1 pt-14 lg:pt-0">
        <Outlet />
      </main>
    </div>
  );
}
