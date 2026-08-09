import { useCallback, useEffect, useState } from "react";
import { ArrowLeft, ArrowRight, Sparkles, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { NAV_GROUPS } from "@/lib/nav-groups";
import { cn } from "@/lib/utils";

// Persisted per-browser, same convention as lib/theme.ts and
// first-trade-guide.tsx's own dismiss key -- a low-stakes UI preference,
// not account data. Covers both "dismissed the nudge without starting" and
// "finished or closed the tour" -- either way, don't ask again.
const NUDGE_KEY = "rf-app-tour-nudge-dismissed";

function isNudgeDismissed(): boolean {
  try {
    return localStorage.getItem(NUDGE_KEY) === "1";
  } catch {
    return false;
  }
}

function setNudgeDismissed() {
  try {
    localStorage.setItem(NUDGE_KEY, "1");
  } catch {
    // Storage unavailable -- the nudge just reappears next visit, harmless.
  }
}

// Short on purpose: this is a spotlight on the REAL sidebar link (see the
// ring in the render below), not a feature-description modal. The nav
// item's own label already says what it's called -- this only adds the one
// thing the label doesn't.
const STEP_BODY: Record<string, string> = {
  "/app": "Your portfolio, at a glance.",
  "/app/watchlist": "Track prices you care about.",
  "/app/charts": "Full charts, any tracked stock.",
  "/app/trade": "Buy or sell it yourself.",
  "/app/trades": "Every trade you've made.",
  "/app/analytics": "Win rate, P&L, drawdown.",
  "/app/marketplace": "Browse and deploy strategies.",
  "/app/automations": "Manage what's running.",
  "/app/paper": "Practice first, zero risk.",
  "/app/brokers": "Connect a real broker.",
  "/app/risk": "Set your own safety limits.",
  "/app/notifications": "Every alert, in one place.",
  "/app/settings": "Profile, phone, KYC, theme.",
};

// NAV_GROUPS' items are `as const`, so each group's tuple has a distinct,
// narrow literal type -- flatMap across groups needs a common shape spelled
// out explicitly, or TS infers an unhelpful union it can't flatten.
interface NavItem {
  to: string;
  label: string;
}

const STEPS: { to: string; label: string; body: string }[] = NAV_GROUPS.flatMap(
  (g) => g.items as readonly NavItem[],
).map((item) => ({
  to: item.to,
  label: item.label,
  body: STEP_BODY[item.to] ?? "",
}));

interface SpotlightRect {
  top: number;
  left: number;
  width: number;
  height: number;
}

function measure(to: string): SpotlightRect | null {
  const el = document.querySelector<HTMLElement>(`[data-tour="${to}"]`);
  if (!el) return null;
  const r = el.getBoundingClientRect();
  return { top: r.top, left: r.left, width: r.width, height: r.height };
}

// A spotlight walkthrough of the REAL sidebar, not a standalone modal --
// each step highlights the actual nav link (see portal-shell.tsx's
// data-tour attribute and its aside's z-40, which lifts the sidebar above
// this component's dim overlay so the highlighted item stays crisp while
// everything else dims). Desktop-only: the sidebar these steps point at is
// `lg:flex`-only chrome, hidden behind the mobile drawer below that
// breakpoint, so there's nothing to spotlight on a phone.
//
// Two distinct pieces of state, not one: `nudgeDismissed` (seen-it-or-
// skipped-it, persisted) is independent of `active` (mid-tour right now) --
// closing the tour mid-way still counts as "don't ask again," but the two
// are checked separately because the nudge and the active tour render
// completely different UI in the same bottom-right corner.
export function AppTour() {
  const [isDesktop, setIsDesktop] = useState(false);
  // Starts true (nudge hidden) to match SSR, which has no matchMedia --
  // corrected client-side in the effect below, same hydration-safety
  // pattern first-trade-guide.tsx already uses for its own dismiss flag.
  const [nudgeDismissed, setNudgeDismissedState] = useState(true);
  const [active, setActive] = useState(false);
  const [step, setStep] = useState(0);
  const [rect, setRect] = useState<SpotlightRect | null>(null);

  useEffect(() => {
    const mq = window.matchMedia("(min-width: 1024px)");
    setIsDesktop(mq.matches);
    setNudgeDismissedState(isNudgeDismissed());
    const onChange = (e: MediaQueryListEvent) => setIsDesktop(e.matches);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  const recompute = useCallback(() => {
    setRect(measure(STEPS[step].to));
  }, [step]);

  useEffect(() => {
    if (!active) return;
    recompute();
    window.addEventListener("resize", recompute);
    return () => window.removeEventListener("resize", recompute);
  }, [active, recompute]);

  useEffect(() => {
    if (!active) return;
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === "Escape") setActive(false);
    }
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [active]);

  if (!isDesktop) return null;

  function start() {
    setNudgeDismissed();
    setNudgeDismissedState(true);
    setStep(0);
    setActive(true);
  }

  function dismissNudge() {
    setNudgeDismissed();
    setNudgeDismissedState(true);
  }

  function end() {
    setNudgeDismissed();
    setNudgeDismissedState(true);
    setActive(false);
  }

  // Falls back to the first step rather than trusting `step` is always
  // in-bounds -- setStep is clamped everywhere it's called, but a fallback
  // here is cheap insurance against `current.label` throwing if that
  // invariant is ever violated some other way (a crash on an onboarding
  // widget is a worse outcome than one frame of the wrong step number).
  const current = STEPS[step] ?? STEPS[0];
  const isLast = step === STEPS.length - 1;

  return (
    <>
      {!active && !nudgeDismissed && (
        <div className="fixed bottom-6 right-6 z-50 w-64 rounded-xl border border-border bg-card p-4 shadow-lg">
          <div className="flex items-start justify-between gap-2">
            <div className="flex items-center gap-1.5 text-sm font-medium">
              <Sparkles className="h-4 w-4 text-primary" /> New here?
            </div>
            <button
              onClick={dismissNudge}
              aria-label="Dismiss"
              className="shrink-0 text-muted-foreground hover:text-foreground"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          </div>
          <p className="mt-1.5 text-xs text-muted-foreground">
            Take a 30-second tour of what's where.
          </p>
          <Button size="sm" className="mt-3 w-full" onClick={start}>
            Take the tour
          </Button>
        </div>
      )}

      {active && (
        <>
          <div className="fixed inset-0 z-30 bg-black/50" onClick={end} />
          {rect && (
            <div
              className="pointer-events-none fixed z-[45] rounded-md border-2 border-primary ring-4 ring-primary/25 transition-all duration-200"
              style={{
                top: rect.top - 4,
                left: rect.left - 4,
                width: rect.width + 8,
                height: rect.height + 8,
              }}
            />
          )}
          <div className="fixed bottom-6 right-6 z-50 w-72 rounded-xl border border-border bg-card p-4 shadow-lg">
            <div className="flex items-center justify-between gap-2">
              <p className="text-xs font-medium text-muted-foreground">
                Step {step + 1} of {STEPS.length}
              </p>
              <button
                onClick={end}
                aria-label="Close tour"
                className="shrink-0 text-muted-foreground hover:text-foreground"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
            <h4 className="mt-1.5 text-sm font-semibold">{current.label}</h4>
            <p className="mt-1 text-xs text-muted-foreground">{current.body}</p>
            <div className="mt-3 flex items-center justify-between">
              <div className="flex gap-1">
                {STEPS.map((_, i) => (
                  <span
                    key={i}
                    className={cn(
                      "h-1 rounded-full transition-all",
                      i === step ? "w-3 bg-primary" : "w-1 bg-border",
                    )}
                  />
                ))}
              </div>
              <div className="flex items-center gap-1.5">
                {step > 0 && (
                  <Button
                    variant="ghost"
                    size="sm"
                    className="h-7 px-2"
                    onClick={() => setStep((s) => Math.max(s - 1, 0))}
                    aria-label="Back"
                  >
                    <ArrowLeft className="h-3.5 w-3.5" />
                  </Button>
                )}
                {!isLast ? (
                  <Button
                    size="sm"
                    className="h-7 px-2"
                    onClick={() => setStep((s) => Math.min(s + 1, STEPS.length - 1))}
                  >
                    Next <ArrowRight className="ml-1 h-3.5 w-3.5" />
                  </Button>
                ) : (
                  <Button size="sm" className="h-7 px-2" onClick={end}>
                    Done
                  </Button>
                )}
              </div>
            </div>
          </div>
        </>
      )}
    </>
  );
}
