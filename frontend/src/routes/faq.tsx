import { createFileRoute, Link } from "@tanstack/react-router";
import { ArrowRight, Layers } from "lucide-react";
import {
  Accordion,
  AccordionContent,
  AccordionItem,
  AccordionTrigger,
} from "@/components/ui/accordion";

export const Route = createFileRoute("/faq")({
  component: FaqPage,
});

// Answers describe what the platform actually does today. Also
// deliberately makes no return/performance claim anywhere (see
// growth-strategy notes on SEBI's stance against implied-return promises).
//
// 2026-08-21: refreshed two answers that had gone stale -- backtesting and
// the rule-based custom strategy builder both shipped since this file was
// first written, but the builder is still admin-only pending the standing
// Phase 2 rollout rule, so its answer doesn't advertise general
// availability yet.
const FAQS = [
  {
    q: "Is this legal?",
    a: "FlowTrade isn't a broker. You connect your own SEBI-registered broker (Motilal Oswal is live today) and every order routes through your own account, never ours. We're also not a Research Analyst or Investment Adviser -- the strategies are general-purpose rulesets available to every user on the same terms, not advice tailored to you. FlowTrade itself is currently a demonstration-stage platform and is not yet SEBI-registered -- read the Terms and Risk Disclosure links below before enabling live trading.",
  },
  {
    q: "Can I lose money?",
    a: "Yes. Once a strategy moves from paper to live, it places real orders with real money through your broker. Every order -- automated or placed by hand -- passes through a server-side risk engine with position size, daily loss, and drawdown caps, and a kill switch on your dashboard can stop everything instantly. But no rule-based system removes market risk, and no strategy on FlowTrade promises or implies a return. You're seeing real, unfiltered outcomes, good and bad.",
  },
  {
    q: "What happens if the engine or a data feed goes down?",
    a: "Nothing gets filled on a guess. FlowTrade requires a real market price before it will size or execute any order -- if the live feed is down, the system simply doesn't trade rather than falling back to a stale or simulated price. Admins can also halt trading platform-wide or per account, and every halt or rejection is logged with the exact reason.",
  },
  {
    q: "Is my broker login safe?",
    a: "Broker credentials and identity documents (PAN, date of birth) are encrypted at rest and never returned in full through the API -- the interface only ever shows a masked version.",
  },
  {
    q: "Do I need to know how to code?",
    a: "No. You choose from a marketplace of ready-built strategies grouped into plain-language families -- momentum, breakout, mean reversion, and more -- pick one, set your capital and risk limits, and the engine runs it.",
  },
  {
    q: "What's the difference between paper and live trading?",
    a: "Paper trading runs the exact same engine against real NSE market data, with no real money and no broker connection required. Live trading places real orders through your connected broker account. Every account starts in paper mode.",
  },
  {
    q: "Are the strategies backtested?",
    a: "Yes -- open any strategy's detail page and run a real backtest against historical NSE data on the spot, showing CAGR, Sharpe ratio, max drawdown, and win rate for the full period plus a walk-forward breakdown by window. You can also just watch a strategy run against real market data in paper mode from the moment you sign up, no backtest required.",
  },
  {
    q: "Which brokers do you support?",
    a: "Motilal Oswal is live today. Upstox is built on the same adapter interface and ready to switch on.",
  },
  {
    q: "Can I stop everything instantly?",
    a: "Yes -- every account has a kill switch that halts a running automation and can liquidate its open positions immediately, independent of the strategy's own exit rules.",
  },
] as const;

function FaqPage() {
  return (
    <div className="min-h-screen bg-background text-foreground">
      <header className="sticky top-0 z-50 border-b border-border/50 bg-background/70 backdrop-blur">
        <div className="mx-auto flex max-w-3xl items-center justify-between px-6 py-4">
          <Link to="/" className="flex items-center gap-2">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold tracking-tight">FlowTrade</span>
          </Link>
          <nav className="flex items-center gap-4 text-sm text-muted-foreground">
            <Link to="/legal/terms" className="hover:text-foreground">
              Terms
            </Link>
            <Link to="/legal/privacy" className="hover:text-foreground">
              Privacy
            </Link>
            <Link to="/legal/risk-disclosure" className="hover:text-foreground">
              Risk disclosure
            </Link>
            <Link to="/auth" className="hidden hover:text-foreground sm:block">
              Sign in
            </Link>
            <Link
              to="/auth"
              search={{ mode: "signup" }}
              className="rounded-md gradient-primary px-4 py-2 text-sm font-medium text-primary-foreground"
            >
              Get started
            </Link>
          </nav>
        </div>
      </header>

      <main className="mx-auto max-w-3xl px-6 py-16">
        <p className="text-xs uppercase tracking-widest text-primary">FAQ</p>
        <h1 className="mt-3 text-4xl font-semibold tracking-tight">
          Questions people actually ask
        </h1>
        <p className="mt-4 text-muted-foreground">
          Before you connect a broker or risk a rupee, here's the honest version of how FlowTrade
          works.
        </p>

        <Accordion type="single" collapsible className="mt-10">
          {FAQS.map((f) => (
            <AccordionItem key={f.q} value={f.q}>
              <AccordionTrigger className="text-base">{f.q}</AccordionTrigger>
              <AccordionContent className="text-sm leading-relaxed text-muted-foreground">
                {f.a}
              </AccordionContent>
            </AccordionItem>
          ))}
        </Accordion>

        <div className="mt-14 rounded-2xl border border-border-strong bg-surface/40 p-8 text-center">
          <h2 className="text-lg font-medium">Still have a question?</h2>
          <p className="mt-2 text-sm text-muted-foreground">
            The best way to find out is to see it running against real data yourself.
          </p>
          <Link
            to="/auth"
            search={{ mode: "signup" }}
            className="group mt-6 inline-flex items-center gap-2 rounded-md gradient-primary px-6 py-3 text-sm font-medium text-primary-foreground transition-transform duration-200 motion-safe:hover:-translate-y-0.5"
          >
            Start paper trading free{" "}
            <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
          </Link>
        </div>
      </main>

      <footer className="border-t border-border py-10">
        <div className="mx-auto flex max-w-3xl items-center justify-between px-6 text-xs text-muted-foreground">
          <span>© 2026 FlowTrade · Simulated MVP</span>
          <p>Not investment advice. For demonstration only.</p>
        </div>
      </footer>
    </div>
  );
}
