import { useEffect, useState } from "react";
import { Link } from "@tanstack/react-router";
import { CheckCircle2, Circle, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

// Persisted per-browser, same pattern as lib/theme.ts's own localStorage
// key -- this is a low-stakes UI preference, not account data, so it
// doesn't need a backend field or to survive a device switch. Shown again
// on read failure (private browsing, storage disabled) since "guide a
// new user" is the safer default than "silently never show it."
const DISMISS_KEY = "rf-first-trade-guide-dismissed";

function isDismissed(): boolean {
  try {
    return localStorage.getItem(DISMISS_KEY) === "1";
  } catch {
    return false;
  }
}

function setDismissed() {
  try {
    localStorage.setItem(DISMISS_KEY, "1");
  } catch {
    // Storage unavailable -- the card just reappears next visit, harmless.
  }
}

interface FirstTradeGuideProps {
  phoneVerified: boolean;
  hasFunds: boolean;
  // True once there's EITHER an actual paper trade OR a deployed paper
  // automation -- deploying a strategy is the completed action this step
  // asks for; a strategy that hasn't found a signal yet (market closed, no
  // entry condition met) shouldn't leave this step looking un-started when
  // the user has already done everything they can do.
  hasTradedOrDeployed: boolean;
  onAddFunds: () => void;
}

// A checklist card, not a modal -- it should be glanceable and skippable in
// the same motion, not something blocking the dashboard behind it. Shown by
// default (unlike AppTour, which is opt-in only) but never forced: dismiss
// persists, and completing all three steps for real hides it without
// needing an explicit dismiss at all. Each step reads real account state
// (phone_verified, paper cash, an actual paper trade) rather than tracking
// its own "have they clicked through this" progress, so it can't drift out
// of sync with what's actually true.
export function FirstTradeGuide({
  phoneVerified,
  hasFunds,
  hasTradedOrDeployed,
  onAddFunds,
}: FirstTradeGuideProps) {
  // Starts false (matching what SSR always renders -- there's no
  // localStorage on the server) rather than reading isDismissed() straight
  // into the initializer, which would make the client's first render
  // disagree with the server-rendered HTML for anyone who'd previously
  // dismissed this and trip a hydration mismatch -- same class of problem
  // lib/theme.ts's THEME_INIT_SCRIPT exists to avoid for the theme class,
  // just without a pre-hydration script since a brief flash of this card
  // for a returning dismisser is a low-stakes, one-time cost.
  const [dismissed, setDismissedState] = useState(false);
  useEffect(() => {
    if (isDismissed()) setDismissedState(true);
  }, []);

  const allDone = phoneVerified && hasFunds && hasTradedOrDeployed;
  if (dismissed || allDone) return null;

  function dismiss() {
    setDismissed();
    setDismissedState(true);
  }

  const steps = [
    {
      done: phoneVerified,
      title: "Verify your mobile number",
      body: "Required before any trade, paper or live -- one tap, no OTP wait.",
      action: (
        <Link to="/app/settings">
          <Button size="sm" variant="outline">
            Go to Settings
          </Button>
        </Link>
      ),
    },
    {
      done: hasFunds,
      title: "Add funds to your paper account",
      body: "Simulated capital -- no real money moves. Every new account starts at ₹0 on purpose.",
      action: (
        <Button size="sm" variant="outline" onClick={onAddFunds}>
          Add funds
        </Button>
      ),
    },
    {
      done: hasTradedOrDeployed,
      title: "Make your first trade",
      body: "Deploy a strategy from the Marketplace, or place one yourself from Manual Trade.",
      action: (
        <Link to="/app/marketplace">
          <Button size="sm" variant="outline">
            Browse strategies
          </Button>
        </Link>
      ),
    },
  ];

  return (
    <div className="mb-6 rounded-xl border border-primary/20 bg-primary/5 p-5">
      <div className="flex items-start justify-between gap-4">
        <div>
          <h3 className="text-sm font-semibold">Get to your first paper trade</h3>
          <p className="mt-0.5 text-xs text-muted-foreground">
            Three steps, no real money involved. Skip this anytime -- it won't come back once
            dismissed.
          </p>
        </div>
        <button
          onClick={dismiss}
          aria-label="Dismiss guide"
          className="shrink-0 text-muted-foreground hover:text-foreground"
        >
          <X className="h-4 w-4" />
        </button>
      </div>
      <ul className="mt-4 space-y-3">
        {steps.map((s) => (
          <li
            key={s.title}
            className={cn(
              "flex items-center justify-between gap-4 rounded-lg border bg-card p-3",
              s.done ? "border-success/30" : "border-border",
            )}
          >
            <div className="flex items-start gap-3">
              {s.done ? (
                <CheckCircle2 className="mt-0.5 h-4 w-4 shrink-0 text-success" />
              ) : (
                <Circle className="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
              )}
              <div>
                <p className={cn("text-sm font-medium", s.done && "text-muted-foreground line-through")}>
                  {s.title}
                </p>
                {!s.done && <p className="mt-0.5 text-xs text-muted-foreground">{s.body}</p>}
              </div>
            </div>
            {!s.done && <div className="shrink-0">{s.action}</div>}
          </li>
        ))}
      </ul>
    </div>
  );
}
