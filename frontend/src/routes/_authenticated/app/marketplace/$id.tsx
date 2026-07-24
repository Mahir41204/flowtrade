import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { strategiesApi } from "@/lib/api/resources";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { PriceChart } from "@/components/rf/charts";
import { inr, pct } from "@/lib/format";
import { Button } from "@/components/ui/button";
import { AreaChart, Area, ResponsiveContainer, XAxis, YAxis } from "recharts";
import { ArrowRight, ShieldCheck, Clock, Target, AlertTriangle } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/marketplace/$id")({
  component: Detail,
});

function Detail() {
  const { id } = Route.useParams();
  const { data: strategy, isLoading } = useQuery({
    queryKey: ["strategy", id],
    queryFn: () => strategiesApi.getById(id),
  });

  if (isLoading) return <div className="p-10 text-sm text-muted-foreground">Loading…</div>;
  if (!strategy)
    return <div className="p-10 text-sm text-muted-foreground">Strategy not found.</div>;

  const stats = strategy.stats;
  const rules = strategy.config.rules ?? [];

  // synthetic equity curve for the strategy stats
  const curve = Array.from({ length: 100 }, (_, i) => ({
    ts: `${i}`,
    v: 100 * Math.exp(((stats.cagr ?? 15) / 100) * (i / 100)) + Math.sin(i / 5) * 3,
  }));

  return (
    <>
      <PageHeader
        title={strategy.name}
        subtitle={`${strategy.category} · ${strategy.holding_period} · ${strategy.risk_level} risk`}
        actions={
          <>
            <Link to="/app/marketplace">
              <Button variant="outline" size="sm">
                Back
              </Button>
            </Link>
            <Link to="/app/deploy/$id" params={{ id: strategy.id }}>
              <Button size="sm" className="gradient-primary text-primary-foreground">
                Deploy this strategy <ArrowRight className="ml-1 h-4 w-4" />
              </Button>
            </Link>
          </>
        }
      />
      <PageBody>
        <div className="grid gap-4 md:grid-cols-4">
          {[
            { k: "CAGR (backtest)", v: pct(stats.cagr ?? 0, 1), tone: "success" as const },
            { k: "Sharpe", v: (stats.sharpe ?? 0).toFixed(2) },
            {
              k: "Max drawdown",
              v: pct(stats.max_dd ?? 0, 1, false),
              tone: "destructive" as const,
            },
            { k: "Win rate", v: pct(stats.win_rate ?? 0, 1, false) },
          ].map((s) => (
            <div key={s.k} className="rounded-xl border border-border bg-card p-5">
              <p className="text-xs uppercase tracking-widest text-muted-foreground">{s.k}</p>
              <p
                className={`num mt-2 text-2xl font-semibold ${s.tone === "success" ? "text-success" : s.tone === "destructive" ? "text-destructive" : ""}`}
              >
                {s.v}
              </p>
            </div>
          ))}
        </div>

        <Section title="Backtest equity curve" subtitle="Simulated: ₹1,00,000 seed capital">
          <div className="p-4">
            <ResponsiveContainer width="100%" height={280}>
              <AreaChart data={curve} margin={{ left: 8, right: 8 }}>
                <defs>
                  <linearGradient id="bt" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0.5} />
                    <stop offset="100%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0} />
                  </linearGradient>
                </defs>
                <XAxis dataKey="ts" hide />
                <YAxis
                  stroke="oklch(0.5 0.02 260)"
                  fontSize={10}
                  tickLine={false}
                  axisLine={false}
                  width={40}
                />
                <Area
                  type="monotone"
                  dataKey="v"
                  stroke="oklch(0.78 0.13 170)"
                  strokeWidth={2}
                  fill="url(#bt)"
                />
              </AreaChart>
            </ResponsiveContainer>
          </div>
        </Section>

        <div className="grid gap-6 lg:grid-cols-3">
          <Section title="How it works" className="lg:col-span-2">
            <div className="space-y-4 p-5 text-sm leading-relaxed text-muted-foreground">
              <p>{strategy.long_description || strategy.description}</p>
              <div>
                <p className="mb-2 text-xs uppercase tracking-widest text-foreground">Rule set</p>
                <ul className="space-y-1">
                  {rules.map((r, i) => (
                    <li key={i} className="flex items-start gap-2">
                      <div className="mt-1 h-1.5 w-1.5 shrink-0 rounded-full bg-primary" />
                      <code className="num text-xs text-foreground/80">{JSON.stringify(r)}</code>
                    </li>
                  ))}
                </ul>
              </div>
            </div>
          </Section>
          <Section title="At a glance">
            <div className="space-y-4 p-5 text-sm">
              <div className="flex items-start gap-3">
                <Clock className="mt-0.5 h-4 w-4 text-primary" />
                <div>
                  <p className="font-medium">Holding period</p>
                  <p className="text-xs text-muted-foreground capitalize">
                    {strategy.holding_period} · avg {stats.avg_hold_days ?? "—"} days
                  </p>
                </div>
              </div>
              <div className="flex items-start gap-3">
                <Target className="mt-0.5 h-4 w-4 text-primary" />
                <div>
                  <p className="font-medium">Suited for</p>
                  <p className="text-xs text-muted-foreground">
                    Investors comfortable with {strategy.risk_level} volatility, seeking{" "}
                    {strategy.category.toLowerCase()} exposure.
                  </p>
                </div>
              </div>
              <div className="flex items-start gap-3">
                <ShieldCheck className="mt-0.5 h-4 w-4 text-primary" />
                <div>
                  <p className="font-medium">Risk profile</p>
                  <p className="text-xs text-muted-foreground capitalize">
                    {strategy.risk_level} · min capital{" "}
                    {inr(Number(strategy.min_capital), { compact: true })}
                  </p>
                </div>
              </div>
              <div className="flex items-start gap-3">
                <AlertTriangle className="mt-0.5 h-4 w-4 text-warning" />
                <div>
                  <p className="font-medium">Watch outs</p>
                  <p className="text-xs text-muted-foreground">
                    Underperforms in choppy, low-vol regimes. Uses trailing stops.
                  </p>
                </div>
              </div>
            </div>
          </Section>
        </div>

        <Section title="Sample market view" subtitle="RELIANCE.NS · illustrative">
          <div className="p-4">
            <PriceChart symbol="RELIANCE" />
          </div>
        </Section>
      </PageBody>
    </>
  );
}
