import { createFileRoute, Link } from "@tanstack/react-router";
import { motion, AnimatePresence } from "framer-motion";
import { useState } from "react";
import {
  ArrowRight,
  ArrowUpRight,
  Menu,
  Shield,
  Square,
  X,
  Zap,
  TrendingUp,
  Layers,
} from "lucide-react";
import { LandingHeroChart } from "@/components/rf/landing-hero-chart";
import { MarketTextureCanvas } from "@/components/rf/market-texture-canvas";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/")({
  component: Landing,
});

const fadeUp = {
  hidden: { opacity: 0, y: 18 },
  show: { opacity: 1, y: 0, transition: { duration: 0.5 } },
};

const stagger = {
  hidden: {},
  show: { transition: { staggerChildren: 0.09 } },
};

// Order matches the actual on-page section order (how -> engine -> strategies
// -> trust) -- this is the only table of contents a visitor gets before
// clicking, so it needs to tell the truth about what comes first.
const NAV_LINKS = [
  { href: "#how", label: "How it works" },
  { href: "#engine", label: "Engine" },
  { href: "#strategies", label: "Strategies" },
  { href: "#trust", label: "Why us" },
  { href: "/faq", label: "FAQ" },
];

function Landing() {
  const [navOpen, setNavOpen] = useState(false);
  return (
    <div className="min-h-screen bg-background text-foreground">
      {/* Nav */}
      <header className="sticky top-0 z-50 border-b border-border/50 bg-background/70 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-6 py-4">
          <Link to="/" className="flex items-center gap-2">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold tracking-tight">FlowTrade</span>
          </Link>
          <nav className="hidden items-center gap-8 text-sm text-muted-foreground md:flex">
            {NAV_LINKS.map((l) =>
              l.href.startsWith("/") ? (
                <Link key={l.href} to={l.href} className="hover:text-foreground">
                  {l.label}
                </Link>
              ) : (
                <a key={l.href} href={l.href} className="hover:text-foreground">
                  {l.label}
                </a>
              ),
            )}
          </nav>
          <div className="flex items-center gap-2">
            <Link
              to="/auth"
              className="hidden rounded-md px-3 py-2 text-sm text-muted-foreground hover:text-foreground sm:block"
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
            <button
              onClick={() => setNavOpen((v) => !v)}
              aria-label={navOpen ? "Close menu" : "Open menu"}
              aria-expanded={navOpen}
              className="ml-1 rounded-md p-2 text-muted-foreground hover:bg-surface-2 hover:text-foreground md:hidden"
            >
              {navOpen ? <X className="h-5 w-5" /> : <Menu className="h-5 w-5" />}
            </button>
          </div>
        </div>
        <AnimatePresence>
          {navOpen && (
            <motion.nav
              initial={{ height: 0, opacity: 0 }}
              animate={{ height: "auto", opacity: 1 }}
              exit={{ height: 0, opacity: 0 }}
              transition={{ duration: 0.2 }}
              className="overflow-hidden border-t border-border/50 md:hidden"
            >
              <div className="flex flex-col px-6 py-3 text-sm text-muted-foreground">
                {NAV_LINKS.map((l) =>
                  l.href.startsWith("/") ? (
                    <Link
                      key={l.href}
                      to={l.href}
                      onClick={() => setNavOpen(false)}
                      className="border-b border-border/50 py-3 last:border-none hover:text-foreground"
                    >
                      {l.label}
                    </Link>
                  ) : (
                    <a
                      key={l.href}
                      href={l.href}
                      onClick={() => setNavOpen(false)}
                      className="border-b border-border/50 py-3 last:border-none hover:text-foreground"
                    >
                      {l.label}
                    </a>
                  ),
                )}
                <Link
                  to="/auth"
                  onClick={() => setNavOpen(false)}
                  className="py-3 hover:text-foreground"
                >
                  Sign in
                </Link>
              </div>
            </motion.nav>
          )}
        </AnimatePresence>
      </header>

      {/* Hero */}
      <section className="relative overflow-hidden border-b border-border">
        <div className="relative mx-auto max-w-6xl px-6 pt-24 pb-8 text-center">
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.6 }}
            className="mx-auto mb-6 inline-flex items-center gap-2 rounded-full border border-border bg-surface px-3 py-1 text-xs text-muted-foreground"
          >
            <span className="relative flex h-1.5 w-1.5">
              <span className="absolute inline-flex h-full w-full animate-ping rounded-full bg-primary opacity-75 motion-reduce:hidden" />
              <span className="relative inline-flex h-1.5 w-1.5 rounded-full bg-primary" />
            </span>
            <span>Live-simulated engine · NSE India</span>
          </motion.div>
          <motion.h1
            initial={{ opacity: 0, y: 16 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.7, delay: 0.05 }}
            className="mx-auto max-w-4xl text-5xl font-semibold leading-[1.05] tracking-tight md:text-7xl"
          >
            Stop panic-selling.
            <br />
            <span className="text-gradient">Let a rule decide.</span>
          </motion.h1>
          <motion.p
            initial={{ opacity: 0 }}
            animate={{ opacity: 1 }}
            transition={{ delay: 0.2 }}
            className="mx-auto mt-6 max-w-2xl text-lg text-muted-foreground"
          >
            A rules-based engine trades Indian equities exactly as written -- no fear, no
            hesitation, no second-guessing at the worst possible moment. Every decision explained.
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
              className="group inline-flex items-center gap-2 rounded-md gradient-primary px-6 py-3 text-sm font-medium text-primary-foreground shadow-lg shadow-primary/20 transition-transform duration-200 motion-safe:hover:-translate-y-0.5 motion-safe:hover:shadow-xl motion-safe:hover:shadow-primary/30"
            >
              Start paper trading free{" "}
              <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
            </Link>
            <Link
              to="/auth"
              className="inline-flex items-center gap-2 rounded-md border border-border bg-surface px-6 py-3 text-sm font-medium transition-transform duration-200 hover:bg-surface-2 motion-safe:hover:-translate-y-0.5"
            >
              Sign in
            </Link>
          </motion.div>
          <p className="mt-4 text-xs text-muted-foreground">
            No card required · Real NSE market data · Paper trading by default
          </p>
        </div>

        {/* Hero panel -- a real lightweight-charts render (sample series, no
            auth dependency) next to a compact stat rail, instead of the old
            fake Math.sin bars under three glass-cards. Ambient canvas lines
            behind it replace the single static blur blob. */}
        <motion.div
          initial={{ opacity: 0, y: 28 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ delay: 0.5, duration: 0.7 }}
          className="relative mx-auto mb-24 max-w-6xl px-6"
        >
          <div className="pointer-events-none absolute -inset-x-12 -inset-y-24 -z-10 opacity-70">
            <MarketTextureCanvas className="h-full w-full" />
          </div>

          <div className="overflow-hidden rounded-2xl border border-border-strong bg-surface-2/70 shadow-2xl backdrop-blur">
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border px-6 py-3">
              <p className="text-[10px] uppercase tracking-widest text-muted-foreground">
                Illustrative sample chart · real NSE data after signup
              </p>
              <div className="flex items-center gap-4 text-[11px] text-muted-foreground">
                <span className="flex items-center gap-1.5">
                  <ArrowUpRight className="h-3 w-3 text-success" />
                  Entry — Momentum Rotation fired
                </span>
                <span className="flex items-center gap-1.5">
                  <Square className="h-2.5 w-2.5 fill-current text-destructive" />
                  Exit — trailing stop hit
                </span>
              </div>
            </div>

            <div className="grid grid-cols-1 lg:grid-cols-[1fr_240px]">
              <div className="border-b border-border p-2 lg:border-b-0 lg:border-r">
                <LandingHeroChart height={320} />
              </div>
              <div className="flex flex-col divide-y divide-border">
                {[
                  { label: "Portfolio value", value: "₹0", change: "New account" },
                  { label: "Active strategies", value: "0", change: "Deploy your first one" },
                  {
                    label: "Risk controls",
                    value: "Armed",
                    change: "Kill switch on every account",
                  },
                ].map((s) => (
                  <div key={s.label} className="flex-1 p-5">
                    <p className="text-[10px] uppercase tracking-widest text-muted-foreground">
                      {s.label}
                    </p>
                    <p className="num mt-2 text-xl font-semibold">{s.value}</p>
                    <p className="num mt-1 text-[11px] text-muted-foreground">{s.change}</p>
                  </div>
                ))}
              </div>
            </div>
          </div>
        </motion.div>
      </section>

      {/* How -- a real 4-step sequence, so it earns a numbered timeline
          instead of four identical icon-cards. */}
      <section id="how" className="border-t border-border py-24">
        <div className="mx-auto max-w-6xl px-6">
          <div className="mb-16 text-center">
            <p className="text-xs uppercase tracking-widest text-primary">How it works</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              Automation, without the black box
            </h2>
          </div>
          <motion.div
            initial="hidden"
            whileInView="show"
            viewport={{ once: true, amount: 0.3 }}
            variants={stagger}
            className="relative"
          >
            <div className="absolute left-5 top-5 hidden h-px w-[calc(100%-2.5rem)] bg-border md:block">
              <span className="pipeline-pulse-x absolute -top-[3px] h-[7px] w-[7px] rounded-full bg-primary shadow-[0_0_8px_var(--color-primary)]" />
            </div>
            <div className="grid gap-10 md:grid-cols-4 md:gap-6">
              {[
                {
                  title: "Pick a strategy",
                  body: "Browse 20 curated strategies across momentum, trend following, value, volatility, and more.",
                },
                {
                  title: "Deploy in seconds",
                  body: "Choose your broker, capital, and risk limits. The engine takes it from there.",
                },
                {
                  title: "Engine executes",
                  body: "Market feed → strategy → risk → broker → execution. Every step visible.",
                },
                {
                  title: "You stay informed",
                  body: "Every trade comes with the exact rule that fired and the market context.",
                },
              ].map((f, i) => (
                <motion.div
                  key={f.title}
                  variants={fadeUp}
                  className="relative flex flex-col gap-4"
                >
                  <div className="relative z-10 grid h-10 w-10 shrink-0 place-items-center rounded-full border border-border-strong bg-background text-sm font-semibold text-primary">
                    {i + 1}
                  </div>
                  <div>
                    <h3 className="text-base font-medium">{f.title}</h3>
                    <p className="mt-2 text-sm text-muted-foreground">{f.body}</p>
                  </div>
                </motion.div>
              ))}
            </div>
          </motion.div>
        </div>
      </section>

      {/* Engine -- a vertical connected pipeline rather than a bordered
          list, matching the "watch it work" claim visually. */}
      <section id="engine" className="border-t border-border bg-surface/40 py-24">
        <div className="mx-auto grid max-w-6xl gap-14 px-6 md:grid-cols-2 md:items-center">
          <div>
            <p className="text-xs uppercase tracking-widest text-primary">The engine</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              A trading engine you can watch work
            </h2>
            <p className="mt-4 text-muted-foreground">
              Most robo-advisors ask you to trust a black box. FlowTrade shows you the full pipeline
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
          <motion.div
            initial="hidden"
            whileInView="show"
            viewport={{ once: true, amount: 0.3 }}
            variants={stagger}
            className="relative rounded-2xl border border-border-strong bg-surface-2 p-6"
          >
            <div className="absolute left-[2.75rem] top-8 bottom-8 w-px bg-border">
              <span className="pipeline-pulse-y absolute -left-[3px] h-[7px] w-[7px] rounded-full bg-primary shadow-[0_0_8px_var(--color-primary)]" />
            </div>
            {[
              { name: "Market Feed", body: "Real NSE bars, collected on a schedule" },
              { name: "Strategy Engine", body: "Evaluates every running automation each tick" },
              { name: "Risk Engine", body: "Position, drawdown, and correlation limits" },
              { name: "Order Manager", body: "Idempotent order creation, every attempt logged" },
              { name: "Broker Adapter", body: "One interface, swappable broker underneath" },
              { name: "Portfolio", body: "Trade fills logged append-only; positions kept current" },
            ].map((m, i, arr) => (
              <motion.div
                key={m.name}
                variants={fadeUp}
                className={cn(
                  "relative flex items-center gap-4 py-3",
                  i < arr.length - 1 && "border-b border-border/60",
                )}
              >
                <div className="relative z-10 grid h-8 w-8 shrink-0 place-items-center rounded-full border border-border-strong bg-background text-xs font-semibold text-primary">
                  {i + 1}
                </div>
                <div className="flex-1">
                  <p className="text-sm font-medium">{m.name}</p>
                  <p className="text-xs text-muted-foreground">{m.body}</p>
                </div>
              </motion.div>
            ))}
          </motion.div>
        </div>
      </section>

      {/* Strategies -- a catalog, not a sequence, so it stays a grid, but
          ticket-striped by category instead of icon-card so it reads as
          "menu" rather than a repeat of the how-it-works pattern. Kept
          deliberately calm (no scroll stagger) -- the rhythm break after
          two animated sections in a row. */}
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
                accent: "var(--chart-1)",
                body: "Buys the market's current leaders, rotates out when they lose their edge.",
              },
              {
                name: "Trend Guardian",
                cat: "Trend Following",
                accent: "var(--chart-2)",
                body: "Stays invested while the market trends up, steps aside when it turns down.",
              },
              {
                name: "Breakout Rider",
                cat: "Breakout",
                accent: "var(--chart-3)",
                body: "Buys new highs, cuts losses fast, lets winners run.",
              },
              {
                name: "Magic Formula",
                cat: "Value",
                accent: "var(--chart-4)",
                body: "Buys statistically cheap businesses that are also good at making money.",
              },
              {
                name: "Dual Momentum Allocator",
                cat: "ETF Rotation",
                accent: "var(--chart-5)",
                body: "Holds whichever market is winning, and steps entirely to safety when nothing is.",
              },
              {
                name: "All-Weather Core",
                cat: "Portfolio Allocation",
                accent: "var(--chart-2)",
                body: "One-quarter each in stocks, bonds, gold, and cash; rebalanced automatically.",
              },
            ].map((s) => (
              <div
                key={s.name}
                className="rounded-lg border border-border bg-card p-5 pl-6 transition-all duration-200 hover:border-border-strong hover:bg-surface-2 motion-safe:hover:-translate-y-1 motion-safe:hover:shadow-lg"
                style={{ borderLeft: `3px solid ${s.accent}` }}
              >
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
              className="group inline-flex items-center gap-2 rounded-md gradient-primary px-5 py-3 text-sm font-medium text-primary-foreground transition-transform duration-200 motion-safe:hover:-translate-y-0.5"
            >
              Explore all strategies{" "}
              <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
            </Link>
          </div>
        </div>
      </section>

      {/* Trust -- deliberately heavier than the sections above it: a wide
          lead statement carries the core risk claim at real size, the
          three supporting cards sit inside one bordered frame instead of
          floating as equal-weight tiles, so this doesn't read as "just
          another feature grid" on a product that moves real money. */}
      <section id="trust" className="border-t border-border bg-surface/40 py-24">
        <div className="mx-auto max-w-6xl px-6">
          <div className="mb-10 text-center">
            <p className="text-xs uppercase tracking-widest text-primary">Why FlowTrade</p>
            <h2 className="mt-3 text-4xl font-semibold tracking-tight">
              Built like institutional infrastructure
            </h2>
          </div>

          <motion.blockquote
            initial={{ opacity: 0, y: 12 }}
            whileInView={{ opacity: 1, y: 0 }}
            viewport={{ once: true, amount: 0.6 }}
            transition={{ duration: 0.5 }}
            className="mx-auto mb-12 max-w-3xl text-balance text-center text-2xl font-medium leading-snug tracking-tight text-foreground md:text-3xl"
          >
            "Every order — automated or placed by hand — passes through a server-side risk engine
            before it can reach a broker."
          </motion.blockquote>

          <div className="rounded-2xl border border-border-strong bg-background/40 p-2 md:p-3">
            <div className="grid divide-y divide-border md:grid-cols-3 md:divide-x md:divide-y-0">
              {[
                {
                  icon: Shield,
                  title: "Risk-first architecture",
                  body: "Kill switch on your dashboard, position and daily-loss caps enforced server-side, on every account.",
                },
                {
                  icon: Zap,
                  title: "Broker-agnostic",
                  body: "Motilal Oswal is live today; Upstox is built and ready to switch on. One adapter interface underneath both.",
                },
                {
                  icon: TrendingUp,
                  title: "Fully transparent",
                  body: "Every trade has an explanation panel: rule triggered, market context, risk decision.",
                },
              ].map((f) => (
                <div
                  key={f.title}
                  className="group p-6 transition-colors duration-200 hover:bg-surface/60 md:p-8"
                >
                  <div className="mb-4 grid h-11 w-11 place-items-center rounded-full bg-primary/10 text-primary transition-transform duration-200 motion-safe:group-hover:scale-110">
                    <f.icon className="h-5 w-5" />
                  </div>
                  <h3 className="text-lg font-medium">{f.title}</h3>
                  <p className="mt-2 text-sm text-muted-foreground">{f.body}</p>
                </div>
              ))}
            </div>
          </div>
        </div>
      </section>

      {/* CTA -- calm on purpose, same as Strategies; the page shouldn't
          end on another motion beat right after Trust's. */}
      <section className="border-t border-border py-24">
        <div className="mx-auto max-w-3xl px-6 text-center">
          <h2 className="text-4xl font-semibold tracking-tight">
            Trade the plan, not the emotion.
          </h2>
          <p className="mt-4 text-muted-foreground">
            Create an account and explore the platform in under two minutes.
          </p>
          <Link
            to="/auth"
            search={{ mode: "signup" }}
            className="group mt-8 inline-flex items-center gap-2 rounded-md gradient-primary px-6 py-3 text-sm font-medium text-primary-foreground transition-transform duration-200 motion-safe:hover:-translate-y-0.5 motion-safe:hover:shadow-xl motion-safe:hover:shadow-primary/30"
          >
            Create your account{" "}
            <ArrowRight className="h-4 w-4 transition-transform duration-200 group-hover:translate-x-0.5" />
          </Link>
        </div>
      </section>

      <footer className="border-t border-border py-10">
        <div className="mx-auto flex max-w-6xl flex-col gap-4 px-6 text-xs text-muted-foreground sm:flex-row sm:items-center sm:justify-between">
          <div className="flex items-center gap-2">
            <div className="grid h-6 w-6 place-items-center rounded gradient-primary text-primary-foreground">
              <Layers className="h-3 w-3" />
            </div>
            <span>© 2026 FlowTrade · Simulated MVP</span>
          </div>
          <nav className="flex items-center gap-4">
            <Link to="/faq" className="hover:text-foreground">
              FAQ
            </Link>
            <Link to="/legal/terms" className="hover:text-foreground">
              Terms
            </Link>
            <Link to="/legal/privacy" className="hover:text-foreground">
              Privacy
            </Link>
            <Link to="/legal/risk-disclosure" className="hover:text-foreground">
              Risk disclosure
            </Link>
            <Link to="/status" className="hover:text-foreground">
              Status
            </Link>
          </nav>
          <p>Not investment advice. For demonstration only.</p>
        </div>
      </footer>
    </div>
  );
}
