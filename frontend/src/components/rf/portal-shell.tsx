import { useEffect, useState } from "react";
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
  PanelLeftClose,
  PanelLeftOpen,
  Sparkles,
  AlertTriangle,
} from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { notificationsApi } from "@/lib/api/resources";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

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

// Sits above every page's own content, not just next to the wordmark like
// BetaBadge above -- the badge is easy to miss, and a beta tester landing on
// e.g. Brokers or Manual trade should not have to go find it to learn why
// live trading isn't doing anything yet. No dismiss/localStorage state on
// purpose: this is a temporary, whole-beta-period notice, not a one-time
// tip -- see WelcomeGuide's rf-welcome-guide-seen for that pattern instead.
function BetaBanner() {
  return (
    <div className="flex items-center justify-center gap-2.5 border-b border-primary/20 bg-primary/5 px-4 py-2 text-center text-xs sm:px-6">
      <Sparkles className="h-3.5 w-3.5 shrink-0 text-primary" />
      <p>
        <span className="font-semibold text-primary">FlowTrade Beta.</span>{" "}
        <span className="text-muted-foreground">
          Only paper trading is available right now -- live broker trading is coming soon.
        </span>
      </p>
    </div>
  );
}

// Every trading action (deploying an automation, a manual order) is gated
// server-side on Profile.PhoneVerified (handlers.phoneNotVerified) -- but
// until this existed the ONLY sign of that gate was a toast after a failed
// submit, which fades in a few seconds and leaves no trace. A first-time
// user who fills out a whole deploy form, clicks Deploy, and glances away
// right as the toast shows sees nothing wrong with the page and no
// explanation for why nothing happened -- this makes the requirement
// visible everywhere, before they ever hit that wall, not just after.
function PhoneVerificationBanner() {
  return (
    <div className="flex flex-wrap items-center justify-center gap-2.5 border-b border-warning/30 bg-warning/10 px-4 py-2 text-center text-xs sm:px-6">
      <AlertTriangle className="h-3.5 w-3.5 shrink-0 text-warning" />
      <p>
        <span className="font-semibold text-warning">Verify your phone number</span>{" "}
        <span className="text-muted-foreground">
          to deploy strategies or place trades -- everything else works without it.
        </span>
      </p>
      <Link
        to="/app/settings"
        className="font-medium text-warning underline underline-offset-2 hover:text-warning/80"
      >
        Verify now
      </Link>
    </div>
  );
}

// Persisted per-browser, same convention as lib/theme.ts -- a layout
// preference, not account data. Desktop only: the mobile drawer is already
// an on-demand overlay (open/closed via mobileOpen below), collapsing has
// nothing to add there.
const SIDEBAR_COLLAPSED_KEY = "rf-sidebar-collapsed";

function readSidebarCollapsed(): boolean {
  try {
    return localStorage.getItem(SIDEBAR_COLLAPSED_KEY) === "1";
  } catch {
    return false;
  }
}

function writeSidebarCollapsed(collapsed: boolean) {
  try {
    localStorage.setItem(SIDEBAR_COLLAPSED_KEY, collapsed ? "1" : "0");
  } catch {
    // Storage unavailable -- the choice just doesn't persist, harmless.
  }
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
  // Starts false (expanded) to match SSR, then corrects post-mount -- same
  // hydration-safety reasoning as lib/theme.ts, just without a pre-hydration
  // script: a collapsed sidebar briefly flashing open on load for a
  // returning user is a one-time, low-stakes cost.
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  useEffect(() => {
    setSidebarCollapsed(readSidebarCollapsed());
  }, []);

  function toggleSidebar() {
    setSidebarCollapsed((prev) => {
      const next = !prev;
      writeSidebarCollapsed(next);
      return next;
    });
  }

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
      {/* Sidebar - desktop. Collapses to 0 width rather than unmounting --
          overflow-hidden on the motion.aside clips its (still-mounted)
          content during the transition instead of it reflowing/wrapping.
          The collapse toggle lives IN the header below (visible while
          expanded); a separate floating button re-expands it once
          collapsed, since nothing inside a 0-width aside is clickable. */}
      <motion.aside
        animate={{ width: sidebarCollapsed ? 0 : 256 }}
        transition={{ type: "tween", duration: 0.2 }}
        className="hidden shrink-0 overflow-hidden border-r border-sidebar-border bg-sidebar lg:flex lg:flex-col"
      >
        <div className="flex h-16 w-64 shrink-0 items-center gap-2 border-b border-sidebar-border px-6">
          <div className="grid h-8 w-8 shrink-0 place-items-center rounded-md gradient-primary text-primary-foreground">
            <Layers className="h-4 w-4" />
          </div>
          <span className="truncate text-base font-semibold tracking-tight text-sidebar-foreground">
            FlowTrade
          </span>
          <BetaBadge />
          <Button
            variant="ghost"
            size="icon"
            className="ml-auto h-7 w-7 shrink-0 text-sidebar-foreground/60"
            onClick={toggleSidebar}
            aria-label="Collapse sidebar"
            title="Collapse sidebar"
          >
            <PanelLeftClose className="h-4 w-4" />
          </Button>
        </div>
        <nav className="w-64 flex-1 space-y-0.5 overflow-y-auto p-3">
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
        <div className="w-64 shrink-0 border-t border-sidebar-border p-3">
          <div className="flex items-center gap-3 rounded-md px-2 py-2">
            <div className="grid h-8 w-8 shrink-0 place-items-center rounded-full bg-surface-3 text-xs uppercase text-sidebar-foreground">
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
      </motion.aside>

      {/* Floating re-expand button -- the collapse toggle above lives
          inside the sidebar's own header, so it disappears along with
          everything else once width hits 0. This is the only way back. */}
      {sidebarCollapsed && (
        <Button
          variant="outline"
          size="icon"
          className="fixed left-3 top-3 z-30 hidden h-8 w-8 lg:flex"
          onClick={toggleSidebar}
          aria-label="Expand sidebar"
          title="Expand sidebar"
        >
          <PanelLeftOpen className="h-4 w-4" />
        </Button>
      )}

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
        <BetaBanner />
        {user && !user.phone_verified && <PhoneVerificationBanner />}
        <Outlet />
      </main>
    </div>
  );
}
