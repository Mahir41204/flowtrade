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
            No card required · Full simulated NSE market · 5 broker integrations
          </p>
        </div>

        {/* Hero mock */}
        <motion.div
          initial={{ opacity: 0, y: 24 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ delay: 0.5, duration: 0.7 }}
          className="mx-auto mb-24 max-w-6xl px-6"
        >
          <div className="glass-card overflow-hidden rounded-2xl border border-border-strong shadow-2xl">
            <div className="grid grid-cols-1 gap-0 md:grid-cols-3">
              {[
                { label: "Portfolio value", value: "₹14,82,340", change: "+2.4% today", up: true },
                { label: "Active strategies", value: "3", change: "12 trades today", up: true },
                { label: "Sharpe (30d)", value: "1.48", change: "vs 0.92 benchmark", up: true },
              ].map((s) => (
                <div
                  key={s.label}
                  className="border-b border-border p-6 md:border-b-0 md:border-r last:border-none"
                >
                  <p className="text-xs uppercase tracking-widest text-muted-foreground">
                    {s.label}
                  </p>
                  <p className="mt-2 num text-2xl font-semibold">{s.value}</p>
                  <p className={`mt-1 num text-xs ${s.up ? "text-success" : "text-destructive"}`}>
                    {s.change}
                  </p>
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
                body: "Browse 14 curated strategies across momentum, income, capital preservation, and more.",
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
                "5 broker integrations with independent connection state",
              ].map((t) => (
                <li key={t} className="flex items-start gap-2">
                  <div className="mt-1 h-1.5 w-1.5 shrink-0 rounded-full bg-primary" /> {t}
                </li>
              ))}
            </ul>
          </div>
          <div className="glass-card rounded-2xl border border-border-strong p-6">
            {[
              { name: "Market Feed", events: 4820, latency: "12ms" },
              { name: "Strategy Engine", events: 342, latency: "8ms" },
              { name: "Risk Engine", events: 340, latency: "4ms" },
              { name: "Order Manager", events: 118, latency: "5ms" },
              { name: "Broker Adapter", events: 118, latency: "127ms" },
              { name: "Portfolio", events: 118, latency: "6ms" },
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
                  <p className="num text-xs text-muted-foreground">
                    {m.events.toLocaleString()} events · {m.latency}
                  </p>
                </div>
                <div className="flex items-center gap-1 text-xs text-success">
                  <div className="h-1.5 w-1.5 rounded-full bg-success animate-pulse" /> live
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
              { name: "Momentum Breakout", cat: "Momentum", sharpe: 1.42, cagr: 24.3 },
              { name: "Mean Reversion Alpha", cat: "Swing", sharpe: 1.61, cagr: 18.7 },
              { name: "Capital Guard", cat: "Preservation", sharpe: 1.83, cagr: 10.2 },
              { name: "AI Assisted Momentum", cat: "AI", sharpe: 1.55, cagr: 26.1 },
              { name: "Dividend Accumulator", cat: "Income", sharpe: 1.72, cagr: 13.9 },
              { name: "Sector Rotation", cat: "Rotation", sharpe: 1.36, cagr: 17.5 },
            ].map((s) => (
              <div key={s.name} className="glass-card rounded-xl p-5">
                <p className="text-xs uppercase tracking-widest text-muted-foreground">{s.cat}</p>
                <h3 className="mt-2 text-lg font-medium">{s.name}</h3>
                <div className="mt-4 flex items-center justify-between text-xs">
                  <div>
                    <p className="text-muted-foreground">CAGR</p>
                    <p className="num text-sm text-success">+{s.cagr}%</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">Sharpe</p>
                    <p className="num text-sm">{s.sharpe}</p>
                  </div>
                </div>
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
                body: "Every order passes through a server-side risk engine. Kill-switch on your dashboard.",
              },
              {
                icon: Zap,
                title: "Broker-agnostic",
                body: "Zerodha, Groww, Upstox, Angel One, Dhan. Swap without touching your strategies.",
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
        <div className="mx-auto flex max-w-6xl items-center justify-between px-6 text-xs text-muted-foreground">
          <div className="flex items-center gap-2">
            <div className="grid h-6 w-6 place-items-center rounded gradient-primary text-primary-foreground">
              <Layers className="h-3 w-3" />
            </div>
            <span>© 2026 RuleForge · Simulated MVP</span>
          </div>
          <p>Not investment advice. For demonstration only.</p>
        </div>
      </footer>
    </div>
  );
}
