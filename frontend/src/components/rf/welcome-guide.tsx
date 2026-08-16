import { Link } from "@tanstack/react-router";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import {
  LayoutDashboard,
  Star,
  CandlestickChart,
  TrendingUp,
  History,
  LineChart,
  Store,
  Bot,
  Beaker,
  Plug,
  ShieldAlert,
  Bell,
  Settings,
  ShieldCheck,
  Wallet,
  GitFork,
  CheckCircle2,
} from "lucide-react";
import { cn } from "@/lib/utils";

// Static reference content, not an interactive walkthrough -- see memory
// for why: an earlier spotlight-tour version of this was built and then
// explicitly reverted per feedback ("remove the whole tour thing... make it
// as it was before"). This replaces it with something closer to what was
// actually asked for: a plain popup/card a user can read once at signup and
// come back to anytime, not a guided sequence.
//
// The two tabs below reuse the app's existing "vertical connected pipeline"
// pattern from the landing page's Engine section (see routes/index.tsx) for
// the first tab, and turn the second tab's nav reference into clickable
// links (closing the dialog on click) rather than static prose -- prior
// feedback was that a plain read-only list "looks like a boring book."
const FIRST_TRADE_STEPS = [
  { icon: ShieldCheck, title: "Verify your number", tag: "Settings", to: "/app/settings" },
  { icon: Wallet, title: "Add funds", tag: "Dashboard", to: "/app" },
] as const;

const FIRST_TRADE_BRANCHES = [
  { icon: Store, title: "Deploy a strategy", tag: "Marketplace", to: "/app/marketplace" },
  { icon: TrendingUp, title: "Place one yourself", tag: "Manual trade", to: "/app/trade" },
] as const;

const NAV_GROUPS = [
  {
    label: null,
    accentText: "text-primary",
    accentBg: "bg-primary/15",
    items: [
      {
        icon: LayoutDashboard,
        label: "Dashboard",
        to: "/app",
        body: "Your portfolio value, P/L, running strategies, and recent trades at a glance.",
      },
    ],
  },
  {
    label: "Trading",
    accentText: "text-chart-1",
    accentBg: "bg-chart-1/15",
    items: [
      {
        icon: Star,
        label: "Watchlist",
        to: "/app/watchlist",
        body: "Track live prices for stocks you care about, independent of anything deployed.",
      },
      {
        icon: CandlestickChart,
        label: "Charts",
        to: "/app/charts",
        body: "Full candlestick charts for any tracked stock, with custom date ranges.",
      },
      {
        icon: TrendingUp,
        label: "Manual trade",
        to: "/app/trade",
        body: "Place your own buy/sell orders directly, outside of any automated strategy.",
      },
      {
        icon: History,
        label: "Trade history",
        to: "/app/trades",
        body: "Every trade you've made, with a plain-language note on what triggered it.",
      },
      {
        icon: LineChart,
        label: "Analytics",
        to: "/app/analytics",
        body: "Win rate, profit factor, drawdown, and sector allocation for your account.",
      },
    ],
  },
  {
    label: "Automation",
    accentText: "text-chart-2",
    accentBg: "bg-chart-2/15",
    items: [
      {
        icon: Store,
        label: "Marketplace",
        to: "/app/marketplace",
        body: "Browse pre-built strategies with real backtested performance and deploy one.",
      },
      {
        icon: Bot,
        label: "Automations",
        to: "/app/automations",
        body: "See and manage every strategy you have running, with its own live P/L.",
      },
      {
        icon: Beaker,
        label: "Paper trading",
        to: "/app/paper",
        body: "Practice with simulated capital on the same engine real trading will use.",
      },
    ],
  },
  {
    label: "Account",
    accentText: "text-chart-3",
    accentBg: "bg-chart-3/15",
    items: [
      {
        icon: Plug,
        label: "Brokers",
        to: "/app/brokers",
        body: "Connect a real broker account for real trading, once that's open.",
      },
      {
        icon: ShieldAlert,
        label: "Risk controls",
        to: "/app/risk",
        body: "Your own daily loss limit, max position size, and a kill switch.",
      },
      {
        icon: Bell,
        label: "Notifications",
        to: "/app/notifications",
        body: "Every trade, alert, and system event, as it happens.",
      },
      {
        icon: Settings,
        label: "Settings",
        to: "/app/settings",
        body: "Profile, phone verification, KYC, theme, and report preferences.",
      },
    ],
  },
] as const;

export function WelcomeGuide({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  function go() {
    onOpenChange(false);
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>Welcome to FlowTrade</DialogTitle>
          <DialogDescription>
            How to get to your first paper trade, and what every section does. Come back to this
            anytime from the dashboard.
          </DialogDescription>
        </DialogHeader>

        <Tabs defaultValue="first-trade">
          <TabsList className="grid w-full grid-cols-2">
            <TabsTrigger value="first-trade">Your first trade</TabsTrigger>
            <TabsTrigger value="sections">Every section</TabsTrigger>
          </TabsList>

          <TabsContent value="first-trade" className="pt-5">
            <div className="relative">
              <div className="absolute left-[19px] top-5 bottom-[4.75rem] w-px bg-border">
                <span className="pipeline-pulse-y absolute -left-[3px] h-[7px] w-[7px] rounded-full bg-primary shadow-[0_0_8px_var(--color-primary)]" />
              </div>
              <div className="space-y-5">
                {FIRST_TRADE_STEPS.map((step) => (
                  <Link
                    key={step.title}
                    to={step.to}
                    onClick={go}
                    className="group relative z-10 -m-1.5 flex items-center gap-3.5 rounded-lg p-1.5 transition-colors hover:bg-surface-2"
                  >
                    <span className="grid h-10 w-10 shrink-0 place-items-center rounded-full border border-border-strong bg-background text-primary transition-colors group-hover:border-primary">
                      <step.icon className="h-4 w-4" />
                    </span>
                    <span className="flex-1">
                      <span className="block text-sm font-medium">{step.title}</span>
                      <span className="block text-xs text-muted-foreground">from {step.tag}</span>
                    </span>
                  </Link>
                ))}
              </div>

              <div className="my-4 flex items-center justify-center gap-1.5 text-xs text-muted-foreground">
                <GitFork className="h-3.5 w-3.5" /> then, either
              </div>

              <div className="grid grid-cols-2 gap-3">
                {FIRST_TRADE_BRANCHES.map((branch) => (
                  <Link
                    key={branch.title}
                    to={branch.to}
                    onClick={go}
                    className="group flex flex-col items-center gap-2 rounded-lg border border-border p-3.5 text-center transition-colors hover:border-primary/50 hover:bg-surface-2"
                  >
                    <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-primary/10 text-primary">
                      <branch.icon className="h-4 w-4" />
                    </span>
                    <span className="text-sm font-medium leading-tight">{branch.title}</span>
                    <span className="text-xs text-muted-foreground">{branch.tag}</span>
                  </Link>
                ))}
              </div>
            </div>

            <p className="mt-5 flex items-center gap-1.5 text-xs text-muted-foreground">
              <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-success" /> All simulated -- no real
              money moves until you connect a broker and go live.
            </p>
          </TabsContent>

          <TabsContent value="sections" className="space-y-5 pt-5">
            {NAV_GROUPS.map((group) => (
              <div key={group.label ?? "home"}>
                {group.label && (
                  <p
                    className={cn(
                      "mb-2 text-xs font-semibold uppercase tracking-wide",
                      group.accentText,
                    )}
                  >
                    {group.label}
                  </p>
                )}
                <div className="grid gap-2.5 sm:grid-cols-2">
                  {group.items.map((item) => (
                    <Link
                      key={item.label}
                      to={item.to}
                      onClick={go}
                      className="group flex items-start gap-2.5 rounded-lg border border-border p-3 transition-colors hover:border-border-strong hover:bg-surface-2"
                    >
                      <span
                        className={cn(
                          "grid h-8 w-8 shrink-0 place-items-center rounded-md",
                          group.accentBg,
                          group.accentText,
                        )}
                      >
                        <item.icon className="h-4 w-4" />
                      </span>
                      <span>
                        <span className="block text-sm font-medium">{item.label}</span>
                        <span className="block text-xs text-muted-foreground">{item.body}</span>
                      </span>
                    </Link>
                  ))}
                </div>
              </div>
            ))}
          </TabsContent>
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}
