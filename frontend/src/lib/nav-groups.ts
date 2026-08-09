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
  Star,
  CandlestickChart,
} from "lucide-react";

// Grouped rather than one flat list -- 12 ungrouped items made it hard to
// scan for "where's the thing I want" at a glance. Dashboard stays
// ungrouped since it's the home item, not a category member.
//
// Lives in its own module (not inlined in portal-shell.tsx) so it can be
// imported by both portal-shell.tsx (the real sidebar) and app-tour.tsx
// (the spotlight tour, which highlights these same items by `to` path) --
// portal-shell.tsx also imports AppTour, so if this lived in portal-shell.tsx
// instead, the two files would import each other, and NAV_GROUPS being a
// top-level const evaluated at module load (not deferred to a render) makes
// that the kind of circular import that can resolve to undefined depending
// on which module the bundler happens to evaluate first.
export const NAV_GROUPS = [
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
