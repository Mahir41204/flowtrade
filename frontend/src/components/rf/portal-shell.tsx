import { useState } from "react";
import { Link, Outlet, useNavigate, useRouterState } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { AnimatePresence, motion } from "framer-motion";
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
  CandlestickChart,
  Compass,
} from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { notificationsApi } from "@/lib/api/resources";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { cn } from "@/lib/utils";
import { AppTour } from "@/components/rf/app-tour";

// Small, always-visible label -- the whole point is that it's seen without
// anyone having to go looking for it. See the beta-mode gate in
// handlers/broker.go for what it actually means (real broker connections
// and live trading aren't open yet).
function BetaBadge() {
  return (
    <span className="rounded-full border border-primary/30 bg-primary/10 px-1.5 py-0.5 text-[9px] font-semibold uppercase tracking-wider text-primary">
      Beta
    </span>
  );
}

// Grouped rather than one flat list -- 12 ungrouped items made it hard to
// scan for "where's the thing I want" at a glance. Dashboard stays
// ungrouped since it's the home item, not a category member.
const NAV_GROUPS = [
  {
    label: null,
    items: [{ to: "/app", label: "Dashboard", icon: LayoutDashboard }],
  },
  {
    label: "Trading",
    items: [
      { to: "/app/watchlist", label: "Watchlist", icon: Star },
      { to: "/app/charts", label: "Charts", icon: CandlestickChart },
      { to: "/app/trade", label: "Manual trade", icon: TrendingUp },
      { to: "/app/trades", label: "Trade history", icon: History },
      { to: "/app/analytics", label: "Analytics", icon: LineChart },
    ],
  },
  {
    label: "Automation",
    items: [
      { to: "/app/marketplace", label: "Marketplace", icon: Store },
      { to: "/app/automations", label: "Automations", icon: Bot },
      { to: "/app/paper", label: "Paper trading", icon: Beaker },
    ],
  },
  {
    label: "Account",
    items: [
      { to: "/app/brokers", label: "Brokers", icon: Plug },
      { to: "/app/risk", label: "Risk controls", icon: ShieldAlert },
      { to: "/app/notifications", label: "Notifications", icon: Bell },
      { to: "/app/settings", label: "Settings", icon: Settings },
    ],
  },
] as const;

function NavGroups({
  pathname,
  unread,
  onNavigate,
  layoutScope,
}: {
  pathname: string;
  unread: number;
  onNavigate?: () => void;
  /** Distinguishes the desktop sidebar's shared-layout pill from the mobile
   *  drawer's -- both render a NavGroups instance, and framer-motion's
   *  layoutId animation gets confused if two mounted elements claim the
   *  same id at once (they're never both visible, but the desktop one
   *  stays mounted, just CSS-hidden, so it's still "there"). */
  layoutScope: "desktop" | "mobile";
}) {
  const isActive = (to: string, exact?: boolean) =>
    exact ? pathname === to : pathname.startsWith(to);

  return (
    <>
      {NAV_GROUPS.map((group, gi) => (
        <div key={group.label ?? `group-${gi}`} className={gi > 0 ? "mt-4" : undefined}>
          {group.label && (
            <p className="px-3 pb-1 text-[10px] font-medium uppercase tracking-widest text-sidebar-foreground/40">
              {group.label}
            </p>
          )}
          {group.items.map((item) => {
            const active = isActive(item.to, item.to === "/app");
            return (
              <Link
                key={item.to}
                to={item.to}
                onClick={onNavigate}
                className={cn(
                  "group relative flex items-center gap-3 rounded-md px-3 py-2 text-sm",
                  active
                    ? "text-sidebar-accent-foreground"
                    : "text-sidebar-foreground/70 transition-colors hover:bg-sidebar-accent/50 hover:text-sidebar-foreground",
                )}
              >
                {active && (
                  <motion.span
                    layoutId={`nav-active-pill-${layoutScope}`}
                    className="absolute inset-0 rounded-md bg-sidebar-accent"
                    transition={{ type: "spring", stiffness: 500, damping: 40 }}
                  />
                )}
                <item.icon
                  className={cn(
                    "relative z-10 h-4 w-4",
                    active ? "text-primary" : "text-sidebar-foreground/60",
                  )}
                />
                <span className="relative z-10 flex-1">{item.label}</span>
                {item.to === "/app/notifications" && unread > 0 && (
                  <span
                    key={unread}
                    className="value-flash-current num relative z-10 rounded-full bg-primary/20 px-2 py-0.5 text-[10px] text-primary"
                  >
                    {unread}
                  </span>
                )}
              </Link>
            );
          })}
        </div>
      ))}
    </>
  );
}

export function PortalShell() {
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (r) => r.location.pathname });
  const [mobileOpen, setMobileOpen] = useState(false);
  const [tourOpen, setTourOpen] = useState(false);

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
            FlowTrade
          </span>
          <BetaBadge />
          <Button
            variant="ghost"
            size="icon"
            className="ml-auto h-7 w-7 shrink-0 text-sidebar-foreground/60"
            onClick={() => setTourOpen(true)}
            aria-label="Take a tour"
            title="Take a tour"
          >
            <Compass className="h-4 w-4" />
          </Button>
        </div>
        <nav className="flex-1 space-y-0.5 overflow-y-auto p-3">
          <NavGroups pathname={pathname} unread={unread} layoutScope="desktop" />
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
          <span className="text-sm font-semibold">FlowTrade</span>
          <BetaBadge />
        </div>
        <Link to="/app/notifications" className="relative">
          <Bell className="h-5 w-5" />
          {unread > 0 && (
            <span
              key={unread}
              className="value-flash-current absolute -right-1 -top-1 grid h-4 w-4 place-items-center rounded-full bg-primary text-[10px] text-primary-foreground"
            >
              {unread}
            </span>
          )}
        </Link>
      </header>

      {/* Mobile drawer -- was an instant show/hide with no transition at
          all; a drawer opening is exactly the kind of real state change
          that should get motion (unlike scroll-triggered choreography,
          which has no place on a screen with real money on it). */}
      <AnimatePresence>
        {mobileOpen && (
          <div className="fixed inset-0 z-50 flex lg:hidden">
            <motion.div
              initial={{ opacity: 0 }}
              animate={{ opacity: 1 }}
              exit={{ opacity: 0 }}
              transition={{ duration: 0.2 }}
              className="absolute inset-0 bg-black/60"
              onClick={() => setMobileOpen(false)}
            />
            <motion.aside
              initial={{ x: "-100%" }}
              animate={{ x: 0 }}
              exit={{ x: "-100%" }}
              transition={{ type: "tween", duration: 0.22, ease: "easeOut" }}
              className="relative flex w-72 flex-col bg-sidebar"
            >
              <div className="flex h-14 items-center justify-between border-b border-sidebar-border px-4">
                <div className="flex items-center gap-2">
                  <span className="text-sm font-semibold">FlowTrade</span>
                  <BetaBadge />
                </div>
                <button onClick={() => setMobileOpen(false)} aria-label="Close menu">
                  <X className="h-5 w-5" />
                </button>
              </div>
              <nav className="flex-1 space-y-0.5 overflow-y-auto p-3">
                <NavGroups
                  pathname={pathname}
                  unread={unread}
                  onNavigate={() => setMobileOpen(false)}
                  layoutScope="mobile"
                />
                {isAdmin && (
                  <Link
                    to="/admin"
                    onClick={() => setMobileOpen(false)}
                    className="flex items-center gap-3 rounded-md px-3 py-2 text-sm text-sidebar-foreground/70"
                  >
                    <ShieldCheck className="h-4 w-4" /> Admin
                  </Link>
                )}
                <button
                  onClick={() => {
                    setMobileOpen(false);
                    setTourOpen(true);
                  }}
                  className="flex w-full items-center gap-3 rounded-md px-3 py-2 text-sm text-sidebar-foreground/70"
                >
                  <Compass className="h-4 w-4" /> Take a tour
                </button>
              </nav>
              <button
                onClick={signOut}
                className="flex items-center gap-3 border-t border-sidebar-border px-6 py-4 text-sm text-sidebar-foreground/70"
              >
                <LogOut className="h-4 w-4" /> Sign out
              </button>
            </motion.aside>
          </div>
        )}
      </AnimatePresence>

      {/* Main */}
      <main className="min-w-0 flex-1 pt-14 lg:pt-0">
        <Outlet />
      </main>

      <AppTour open={tourOpen} onOpenChange={setTourOpen} />
    </div>
  );
}
