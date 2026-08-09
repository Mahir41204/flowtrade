import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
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
  CheckCircle2,
} from "lucide-react";

// Static reference content, not an interactive walkthrough -- see memory
// for why: an earlier spotlight-tour version of this was built and then
// explicitly reverted per feedback ("remove the whole tour thing... make it
// as it was before"). This replaces it with something closer to what was
// actually asked for: a plain popup/card a user can read once at signup and
// come back to anytime, not a guided sequence.
const FIRST_TRADE_STEPS = [
  "Verify your mobile number in Settings -- required before any trade.",
  "Add funds to your paper account (the \"Add funds\" button on this page).",
  "Deploy a strategy from the Marketplace, or place one yourself from Manual trade.",
];

const NAV_DOCS = [
  { icon: LayoutDashboard, label: "Dashboard", body: "Your portfolio value, P/L, running strategies, and recent trades at a glance." },
  { icon: Star, label: "Watchlist", body: "Track live prices for stocks you care about, independent of anything deployed." },
  { icon: CandlestickChart, label: "Charts", body: "Full candlestick charts for any tracked stock, with custom date ranges." },
  { icon: TrendingUp, label: "Manual trade", body: "Place your own buy/sell orders directly, outside of any automated strategy." },
  { icon: History, label: "Trade history", body: "Every trade you've made, each with a full explanation of why it happened." },
  { icon: LineChart, label: "Analytics", body: "Win rate, profit factor, drawdown, and sector allocation for your account." },
  { icon: Store, label: "Marketplace", body: "Browse pre-built strategies with real backtested performance and deploy one." },
  { icon: Bot, label: "Automations", body: "See and manage every strategy you have running, with its own live P/L." },
  { icon: Beaker, label: "Paper trading", body: "Practice with simulated capital on the same engine real trading will use." },
  { icon: Plug, label: "Brokers", body: "Connect a real broker account for real trading, once that's open." },
  { icon: ShieldAlert, label: "Risk controls", body: "Your own daily loss limit, max position size, and a kill switch." },
  { icon: Bell, label: "Notifications", body: "Every trade, alert, and system event, as it happens." },
  { icon: Settings, label: "Settings", body: "Profile, phone verification, KYC, theme, and report preferences." },
] as const;

export function WelcomeGuide({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-lg">
        <DialogHeader>
          <DialogTitle>Welcome to FlowTrade</DialogTitle>
          <DialogDescription>
            A quick reference -- how to get to your first paper trade, and what every section
            does. Come back to this anytime from the dashboard.
          </DialogDescription>
        </DialogHeader>

        <div>
          <h3 className="text-sm font-semibold">Getting to your first paper trade</h3>
          <ol className="mt-2 space-y-2">
            {FIRST_TRADE_STEPS.map((step, i) => (
              <li key={i} className="flex items-start gap-2.5 text-sm">
                <span className="mt-0.5 grid h-5 w-5 shrink-0 place-items-center rounded-full bg-primary/10 text-[11px] font-semibold text-primary">
                  {i + 1}
                </span>
                <span className="text-muted-foreground">{step}</span>
              </li>
            ))}
          </ol>
          <p className="mt-2 flex items-center gap-1.5 text-xs text-muted-foreground">
            <CheckCircle2 className="h-3.5 w-3.5 shrink-0 text-success" /> All simulated -- no real
            money moves until you connect a broker and go live.
          </p>
        </div>

        <div className="mt-2 border-t border-border pt-4">
          <h3 className="text-sm font-semibold">What each section does</h3>
          <ul className="mt-2 space-y-2.5">
            {NAV_DOCS.map((item) => (
              <li key={item.label} className="flex items-start gap-2.5 text-sm">
                <item.icon className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
                <span>
                  <span className="font-medium">{item.label}</span>{" "}
                  <span className="text-muted-foreground">— {item.body}</span>
                </span>
              </li>
            ))}
          </ul>
        </div>
      </DialogContent>
    </Dialog>
  );
}
