import { createFileRoute, Link } from "@tanstack/react-router";
import { motion } from "framer-motion";
import {
  ArrowRight,
  Bot,
  LineChart,
  Shield,
  Sparkles,
  Zap,
  TrendingUp,
  Layers,
  Cpu,
} from "lucide-react";

export const Route = createFileRoute("/")({
  component: Landing,
});

function Landing() {
  return (
    <div className="min-h-screen bg-background text-foreground">
      {/* Nav */}
      <header className="sticky top-0 z-50 border-b border-border/50 bg-background/70 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-6 py-4">
          <Link to="/" className="flex items-center gap-2">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold tracking-tight">RuleForge</span>
          </Link>
          <nav className="hidden items-center gap-8 text-sm text-muted-foreground md:flex">
            <a href="#how" className="hover:text-foreground">
              How it works
            </a>
            <a href="#strategies" className="hover:text-foreground">
              Strategies
            </a>
            <a href="#engine" className="hover:text-foreground">
              Engine
            </a>
            <a href="#trust" className="hover:text-foreground">
              Why us
            </a>
          </nav>
          <div className="flex items-center gap-2">
            <Link
              to="/auth"
              className="rounded-md px-3 py-2 text-sm text-muted-foreground hover:text-foreground"
            >
              Sign in
            </Link>
            <Link
              to="/auth"
              search={{ mode: "signup" }}
              className="rounded-md gradient-primary px-4 py-2 text-sm font-medium text-primary-foreground"
            >
              Get started
            </Link>
          </div>
        </div>
      </header>

      {/* Hero */}
      <section className="relative overflow-hidden">
        <div className="absolute inset-0 -z-10">
          <div className="absolute left-1/2 top-0 h-[700px] w-[900px] -translate-x-1/2 rounded-full bg-primary/10 blur-3xl" />
        </div>
        <div className="mx-auto max-w-6xl px-6 pt-24 pb-16 text-center">
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.6 }}
            className="mx-auto mb-6 inline-flex items-center gap-2 rounded-full border border-border bg-surface px-3 py-1 text-xs text-muted-foreground"
          >
            <Sparkles className="h-3 w-3 text-primary" />
            <span>Live-simulated engine · NSE India</span>
          </motion.div>
          <motion.h1
            initial={{ opacity: 0, y: 16 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.7, delay: 0.05 }}
            className="mx-auto max-w-4xl text-5xl font-semibold leading-[1.05] tracking-tight md:text-7xl"
          >
            Rules-based investing,
            <br />
            <span className="text-gradient">on autopilot.</span>
          </motion.h1>
          <motion.p
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ delay: 0.2 }}
            className="mx-auto mt-6 max-w-2xl text-lg text-muted-foreground"
          >
            Deploy institutional-grade strategies on Indian equities. Zero emotion. Transparent
            rules. Full risk controls. Every trade explained.
          </motion.p>
          <motion.div
            initial={{ opacity: 0, y: 8 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ delay: 0.35 }}
            className="mt-10 flex flex-col items-center justify-center gap-3 sm:flex-row"
          >
            <Link
              to="/auth"
              search={{ mode: "signup" }}
              className="inline-flex items-center gap-2 rounded-md gradient-primary px-6 py-3 text-sm font-medium text-primary-foreground shadow-lg shadow-primary/20"
            >
              Start paper trading free <ArrowRight className="h-4 w-4" />
            </Link>
            <Link
              to="/auth"
              className="inline-flex items-center gap-2 rounded-md border border-border bg-surface px-6 py-3 text-sm font-medium hover:bg-surface-2"
            >
              Sign in
            </Link>
          </motion.div>
          <p className="mt-4 text-xs text-muted-foreground">
            No card required · Real NSE market data · Paper trading by default
          </p>
        </div>

        {/* Hero mock -- illustrative UI preview, not a live account's real numbers */}
        <motion.div
          initial={{ opacity: 0, y: 24 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ delay: 0.5, duration: 0.7 }}
          className="mx-auto mb-24 max-w-6xl px-6"
        >
          <div className="glass-card overflow-hidden rounded-2xl border border-border-strong shadow-2xl">
            <p className="border-b border-border px-6 py-2 text-center text-[10px] uppercase tracking-widest text-muted-foreground">
              Illustrative preview -- your real dashboard after signup
            </p>
            <div className="grid grid-cols-1 gap-0 md:grid-cols-3">
              {[
                { label: "Portfolio value", value: "₹10,00,000", change: "Starting paper capital" },
                { label: "Active strategies", value: "0", change: "Deploy your first one" },
                { label: "Risk controls", value: "Armed", change: "Kill switch on every account" },
              ].map((s) => (
                <div
                  key={s.label}
                  className="border-b border-border p-6 md:border-b-0 md:border-r last:border-none"
                >
                  <p className="text-xs uppercase tracking-widest text-muted-foreground">
                    {s.label}
                  </p>
                  <p className="mt-2 num text-2xl font-semibold">{s.value}</p>
                  <p className="mt-1 num text-xs text-muted-foreground">{s.change}</p>
                </div>
              ))}
            </div>
            <div className="grid h-64 grid-cols-30 items-end gap-1 border-t border-border bg-surface/30 p-6">
              {Array.from({ length: 60 }).map((_, i) => {
                const h = 30 + Math.sin(i / 3) * 20 + Math.cos(i / 5) * 15 + i * 0.6;
                return (
                  <div
                    key={i}
                    className="rounded-t bg-gradient-to-t from-primary/60 to-primary/10"
                    style={{ height: `${Math.max(10, h)}%` }}
                  />
                );
              })}
            </div>
          </div>
        </motion.div>
      </section>

      {/* How */}
      <section id="how" className="border-t border-border py-24">
        <div className="mx-auto max-w-6xl px-6">
          <div className="mb-14 text-center">
            <p className="text-xs uppercase tracking-widest text-primary">How it works</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              Automation, without the black box
            </h2>
          </div>
          <div className="grid gap-6 md:grid-cols-4">
            {[
              {
                icon: Layers,
                title: "Pick a strategy",
                body: "Browse 20 curated strategies across momentum, trend following, value, volatility, and more.",
              },
              {
                icon: Bot,
                title: "Deploy in seconds",
                body: "Choose your broker, capital, and risk limits. The engine takes it from there.",
              },
              {
                icon: Cpu,
                title: "Engine executes",
                body: "Market feed → strategy → risk → broker → execution. Every step visible.",
              },
              {
                icon: LineChart,
                title: "You stay informed",
                body: "Every trade comes with the exact rule that fired and the market context.",
              },
            ].map((f) => (
              <div key={f.title} className="glass-card rounded-xl p-6">
                <div className="mb-4 grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                  <f.icon className="h-5 w-5" />
                </div>
                <h3 className="text-base font-medium">{f.title}</h3>
                <p className="mt-2 text-sm text-muted-foreground">{f.body}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* Engine */}
      <section id="engine" className="border-t border-border bg-surface/40 py-24">
        <div className="mx-auto grid max-w-6xl gap-14 px-6 md:grid-cols-2 md:items-center">
          <div>
            <p className="text-xs uppercase tracking-widest text-primary">The engine</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              A trading engine you can watch work
            </h2>
            <p className="mt-4 text-muted-foreground">
              Most robo-advisors ask you to trust a black box. RuleForge shows you the full pipeline
              — market data, signal generation, risk checks, order routing, execution, portfolio
              update — all in real time.
            </p>
            <ul className="mt-6 space-y-3 text-sm">
              {[
                "Deterministic strategy interpreter — same rules, same trades",
                "Server-side risk engine enforces position and daily-loss caps",
                "Every rejection logged with the exact reason",
                "Motilal Oswal live; more brokers behind the same adapter interface",
              ].map((t) => (
                <li key={t} className="flex items-start gap-2">
                  <div className="mt-1 h-1.5 w-1.5 shrink-0 rounded-full bg-primary" /> {t}
                </li>
              ))}
            </ul>
          </div>
          <div className="glass-card rounded-2xl border border-border-strong p-6">
            {[
              { name: "Market Feed", body: "Real NSE bars, collected on a schedule" },
              { name: "Strategy Engine", body: "Evaluates every running automation each tick" },
              { name: "Risk Engine", body: "Position, drawdown, and correlation limits" },
              { name: "Order Manager", body: "Idempotent order creation, every attempt logged" },
              { name: "Broker Adapter", body: "One interface, swappable broker underneath" },
              { name: "Portfolio", body: "Trade fills logged append-only; positions kept current" },
            ].map((m, i) => (
              <div
                key={m.name}
                className="flex items-center gap-3 border-b border-border py-3 last:border-none"
              >
                <div className="grid h-8 w-8 place-items-center rounded-md bg-primary/10 text-xs text-primary">
                  {i + 1}
                </div>
                <div className="flex-1">
                  <p className="text-sm font-medium">{m.name}</p>
                  <p className="text-xs text-muted-foreground">{m.body}</p>
                </div>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* Strategies preview */}
      <section id="strategies" className="border-t border-border py-24">
        <div className="mx-auto max-w-6xl px-6">
          <div className="mb-14 text-center">
            <p className="text-xs uppercase tracking-widest text-primary">Strategies</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              Curated for every objective
            </h2>
          </div>
          <div className="grid gap-4 md:grid-cols-3">
            {[
              {
                name: "Momentum Rotation",
                cat: "Momentum",
                body: "Buys the market's current leaders, rotates out when they lose their edge.",
              },
              {
                name: "Trend Guardian",
                cat: "Trend Following",
                body: "Stays invested while the market trends up, steps aside when it turns down.",
              },
              {
                name: "Breakout Rider",
                cat: "Breakout",
                body: "Buys new highs, cuts losses fast, lets winners run.",
              },
              {
                name: "Magic Formula",
                cat: "Value",
                body: "Buys statistically cheap businesses that are also good at making money.",
              },
              {
                name: "Dual Momentum Allocator",
                cat: "ETF Rotation",
                body: "Holds whichever market is winning, and steps entirely to safety when nothing is.",
              },
              {
                name: "All-Weather Core",
                cat: "Portfolio Allocation",
                body: "One-quarter each in stocks, bonds, gold, and cash; rebalanced automatically.",
              },
            ].map((s) => (
              <div key={s.name} className="glass-card rounded-xl p-5">
                <p className="text-xs uppercase tracking-widest text-muted-foreground">{s.cat}</p>
                <h3 className="mt-2 text-lg font-medium">{s.name}</h3>
                <p className="mt-2 text-sm text-muted-foreground">{s.body}</p>
                <p className="mt-4 text-xs text-muted-foreground">
                  Not backtested yet -- see it live after signup
                </p>
              </div>
            ))}
          </div>
          <div className="mt-10 text-center">
            <Link
              to="/auth"
              search={{ mode: "signup" }}
              className="inline-flex items-center gap-2 rounded-md gradient-primary px-5 py-3 text-sm font-medium text-primary-foreground"
            >
              Explore all strategies <ArrowRight className="h-4 w-4" />
            </Link>
          </div>
        </div>
      </section>

      {/* Trust */}
      <section id="trust" className="border-t border-border bg-surface/40 py-24">
        <div className="mx-auto max-w-6xl px-6">
          <div className="mb-14 text-center">
            <p className="text-xs uppercase tracking-widest text-primary">Why RuleForge</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              Built like institutional infrastructure
            </h2>
          </div>
          <div className="grid gap-6 md:grid-cols-3">
            {[
              {
                icon: Shield,
                title: "Risk-first architecture",
                body: "Every order — automated or placed by hand — passes through a server-side risk engine before it can reach a broker. Kill switch on your dashboard.",
              },
              {
                icon: Zap,
                title: "Broker-agnostic",
                body: "Motilal Oswal is live today. Zerodha, Groww, Upstox, Angel One and Dhan are on the roadmap behind the same adapter interface — not yet connectable.",
              },
              {
                icon: TrendingUp,
                title: "Fully transparent",
                body: "Every trade has an explanation panel: rule triggered, market context, risk decision.",
              },
            ].map((f) => (
              <div key={f.title} className="rounded-xl border border-border bg-card p-6">
                <div className="mb-4 grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                  <f.icon className="h-5 w-5" />
                </div>
                <h3 className="text-lg font-medium">{f.title}</h3>
                <p className="mt-2 text-sm text-muted-foreground">{f.body}</p>
              </div>
            ))}
          </div>
        </div>
      </section>

      {/* CTA */}
      <section className="border-t border-border py-24">
        <div className="mx-auto max-w-3xl px-6 text-center">
          <h2 className="text-4xl font-semibold tracking-tight">
            Trade the plan, not the emotion.
          </h2>
          <p className="mt-4 text-muted-foreground">
            Start with ₹10,00,000 in paper capital. Deploy your first strategy in under two minutes.
          </p>
          <Link
            to="/auth"
            search={{ mode: "signup" }}
            className="mt-8 inline-flex items-center gap-2 rounded-md gradient-primary px-6 py-3 text-sm font-medium text-primary-foreground"
          >
            Create your account <ArrowRight className="h-4 w-4" />
          </Link>
        </div>
      </section>

      <footer className="border-t border-border py-10">
        <div className="mx-auto flex max-w-6xl flex-col gap-4 px-6 text-xs text-muted-foreground sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-center gap-2">
            <div className="grid h-6 w-6 place-items-center rounded gradient-primary text-primary-foreground">
              <Layers className="h-3 w-3" />
            </div>
            <span>© 2026 RuleForge · Simulated MVP</span>
          </div>
          <nav className="flex items-center gap-4">
            <Link to="/legal/terms" className="hover:text-foreground">
              Terms
            </Link>
            <Link to="/legal/privacy" className="hover:text-foreground">
              Privacy
            </Link>
            <Link to="/legal/risk-disclosure" className="hover:text-foreground">
              Risk disclosure
            </Link>
          </nav>
          <p>Not investment advice. For demonstration only.</p>
        </div>
      </footer>
    </div>
  );
}
