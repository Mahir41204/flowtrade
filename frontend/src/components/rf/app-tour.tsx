import { useState } from "react";
import { AnimatePresence, motion } from "framer-motion";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
} from "@/components/ui/dialog";
import { Button } from "@/components/ui/button";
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
  Compass,
  Rocket,
  ArrowRight,
  ArrowLeft,
} from "lucide-react";
import { cn } from "@/lib/utils";

// One step per real nav item in portal-shell.tsx's NAV_GROUPS, in the same
// order, plus an intro and a closing step -- this is deliberately a tour of
// what exists, not a guided task (see FirstTradeGuide for that). Kept as a
// flat array of steps rather than re-using NAV_GROUPS directly: the tour
// needs a description per item that the nav itself has no reason to carry.
const TOUR_STEPS = [
  {
    icon: Compass,
    title: "Welcome to FlowTrade",
    body: "A quick look at what's where. Every strategy here is rules-based and explainable -- no black boxes, no hidden logic. This is entirely optional; skip ahead anytime.",
  },
  {
    icon: LayoutDashboard,
    title: "Dashboard",
    body: "Your book at a glance: portfolio value, today's P/L, running automations, and recent trades, all in one place.",
  },
  {
    icon: Star,
    title: "Watchlist",
    body: "Track live prices for the stocks you care about, independent of anything you've deployed.",
  },
  {
    icon: CandlestickChart,
    title: "Charts",
    body: "Full candlestick charts for any tracked stock, with custom date ranges.",
  },
  {
    icon: TrendingUp,
    title: "Manual trade",
    body: "Place your own buy/sell orders directly -- outside of any automated strategy, still gated by the same Risk Engine.",
  },
  {
    icon: History,
    title: "Trade history",
    body: "Every trade you've made, with a full explanation of why the engine (or you) made it.",
  },
  {
    icon: LineChart,
    title: "Analytics",
    body: "Win rate, profit factor, drawdown, and sector allocation -- how your account is actually performing, not just what it's worth right now.",
  },
  {
    icon: Store,
    title: "Marketplace",
    body: "Browse pre-built strategies with real backtested performance, deploy one, or combine a few into your own blend.",
  },
  {
    icon: Bot,
    title: "Automations",
    body: "Every strategy you have running, its live status, and its own P/L -- pause or stop any of them anytime.",
  },
  {
    icon: Beaker,
    title: "Paper trading",
    body: "Practice with simulated capital on the exact same engine real trading will use -- no real money at risk.",
  },
  {
    icon: Plug,
    title: "Brokers",
    body: "Connect a real broker account for real trading, when you're ready and it's open.",
  },
  {
    icon: ShieldAlert,
    title: "Risk controls",
    body: "Your own daily loss limit, max position size, and a kill switch -- enforced by the engine on every order, automated or manual.",
  },
  {
    icon: Bell,
    title: "Notifications",
    body: "Every trade, alert, and system event lands here as it happens.",
  },
  {
    icon: Settings,
    title: "Settings",
    body: "Profile, phone verification, KYC, theme, and report preferences.",
  },
  {
    icon: Rocket,
    title: "That's the app",
    body: "Everything above works the same in paper mode, with zero risk. Ready to make your first trade?",
  },
] as const;

export function AppTour({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [step, setStep] = useState(0);
  const isLast = step === TOUR_STEPS.length - 1;
  const isFirst = step === 0;
  const current = TOUR_STEPS[step];
  const Icon = current.icon;

  function close(open: boolean) {
    onOpenChange(open);
    if (!open) {
      // Reset for next time this is opened, rather than resuming mid-tour --
      // a tour that picks up where you left off reads as a bug ("why did it
      // skip the intro?"), not a feature, for something this short.
      setTimeout(() => setStep(0), 200);
    }
  }

  return (
    <Dialog open={open} onOpenChange={close}>
      <DialogContent className="overflow-hidden sm:max-w-md">
        <DialogHeader className="sr-only">
          <DialogTitle>App tour</DialogTitle>
          <DialogDescription>A guided look at every part of FlowTrade.</DialogDescription>
        </DialogHeader>
        {/* No `exit` prop: an exit animation makes AnimatePresence delay
            removing the OLD step until that animation's onComplete fires,
            which needs animation frames to actually run -- a backgrounded/
            unfocused tab throttles rAF, so a user who alt-tabs mid-tour and
            comes back could see the old and new step's text stacked
            together indefinitely. Entrance-only means the old element is
            removed the instant `step` changes; the new one still gets a
            nice fade/slide in. */}
        <AnimatePresence initial={false}>
          <motion.div
            key={step}
            initial={{ opacity: 0, x: 12 }}
            animate={{ opacity: 1, x: 0 }}
            transition={{ duration: 0.18 }}
          >
            <div className="grid h-12 w-12 place-items-center rounded-lg bg-primary/10 text-primary">
              <Icon className="h-6 w-6" />
            </div>
            <h3 className="mt-4 text-lg font-semibold">{current.title}</h3>
            <p className="mt-1.5 text-sm text-muted-foreground">{current.body}</p>
          </motion.div>
        </AnimatePresence>

        <div className="mt-6 flex items-center justify-between">
          <div className="flex gap-1">
            {TOUR_STEPS.map((_, i) => (
              <span
                key={i}
                className={cn(
                  "h-1.5 rounded-full transition-all",
                  i === step ? "w-4 bg-primary" : "w-1.5 bg-border",
                )}
              />
            ))}
          </div>
          <div className="flex items-center gap-2">
            {!isFirst && (
              <Button variant="ghost" size="sm" onClick={() => setStep((s) => s - 1)}>
                <ArrowLeft className="mr-1 h-3.5 w-3.5" /> Back
              </Button>
            )}
            {!isLast ? (
              <>
                <Button variant="ghost" size="sm" onClick={() => close(false)}>
                  Skip
                </Button>
                <Button size="sm" onClick={() => setStep((s) => s + 1)}>
                  Next <ArrowRight className="ml-1 h-3.5 w-3.5" />
                </Button>
              </>
            ) : (
              <Button size="sm" onClick={() => close(false)}>
                Done
              </Button>
            )}
          </div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
