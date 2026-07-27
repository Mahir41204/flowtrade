import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { tradesApi, positionsApi, marketApi, portfoliosApi } from "@/lib/api/resources";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { inr, pct } from "@/lib/format";
import {
  AreaChart,
  Area,
  ResponsiveContainer,
  BarChart,
  Bar,
  Tooltip,
  XAxis,
  YAxis,
  PieChart,
  Pie,
  Cell,
} from "recharts";

export const Route = createFileRoute("/_authenticated/app/analytics")({
  component: Analytics,
});

function Analytics() {
  const { user } = useAuthUser();
  const { data: trades } = useQuery({
    queryKey: ["a-trades", user?.id],
    queryFn: () => tradesApi.list(),
    enabled: !!user,
  });
  const { data: positions } = useQuery({
    queryKey: ["a-positions", user?.id],
    queryFn: () => positionsApi.list(),
    enabled: !!user,
  });
  const { data: history } = useQuery({
    queryKey: ["a-history", user?.id],
    queryFn: () => portfoliosApi.history(),
    enabled: !!user,
  });
  const symbols = [...new Set((positions ?? []).map((p) => p.symbol))];
  const { data: quoteMap } = useQuery({
    queryKey: ["a-quotes", symbols.join(",")],
    queryFn: () => marketApi.quotes(symbols),
    enabled: symbols.length > 0,
    refetchInterval: 15_000,
  });
  const { data: symbolMeta } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });

  const t = trades ?? [];
  // Gross profit and gross loss are shown alongside the net rather than
  // instead of it. Trade.pnl is signed per closing trade, so summing it
  // already deducts losses -- but "Realized P/L: +₹4,120" alone doesn't say
  // whether that's ₹4,120 of pure profit or ₹18,000 of wins against ₹13,880
  // of losses, and those are very different results.
  const grossProfit = t.reduce((s, x) => (Number(x.pnl) > 0 ? s + Number(x.pnl) : s), 0);
  const grossLoss = t.reduce((s, x) => (Number(x.pnl) < 0 ? s + Number(x.pnl) : s), 0);
  const totalPnl = grossProfit + grossLoss;
  const winners = t.filter((x) => Number(x.pnl) > 0).length;
  const losers = t.filter((x) => Number(x.pnl) < 0).length;
  // Gross profit divided by gross loss -- above 1.0 means wins outweigh
  // losses. Undefined with no losses yet, which reads honestly as "—".
  const profitFactor = grossLoss < 0 ? grossProfit / Math.abs(grossLoss) : null;
  const winRate = winners + losers > 0 ? (winners / (winners + losers)) * 100 : 0;
  const avgWin =
    winners > 0
      ? t.filter((x) => Number(x.pnl) > 0).reduce((s, x) => s + Number(x.pnl), 0) / winners
      : 0;
  const avgLoss =
    losers > 0
      ? t.filter((x) => Number(x.pnl) < 0).reduce((s, x) => s + Number(x.pnl), 0) / losers
      : 0;

  // Real monthly realized P/L, grouped from actual closing trades -- not a
  // % "return" (that needs a stable starting capital per month, which
  // doesn't exist here), just the sum of what was actually realized.
  const monthlyPnl = new Map<string, number>();
  for (const trade of t) {
    const d = new Date(trade.executed_at);
    const key = d.toLocaleDateString("en-IN", { month: "short", year: "2-digit" });
    monthlyPnl.set(key, (monthlyPnl.get(key) ?? 0) + Number(trade.pnl));
  }
  const monthly = [...monthlyPnl.entries()].map(([month, pnl]) => ({ month, pnl }));

  // Real drawdown from recorded equity snapshots: % below the running peak
  // at each point. Needs at least a few snapshots to mean anything.
  const sortedHistory = [...(history ?? [])].sort(
    (a, b) => new Date(a.ts).getTime() - new Date(b.ts).getTime(),
  );
  let peak = -Infinity;
  const dd = sortedHistory.map((h, i) => {
    const equity = Number(h.equity);
    peak = Math.max(peak, equity);
    return { x: i, v: peak > 0 ? ((equity - peak) / peak) * 100 : 0 };
  });

  // sector allocation, using real sector metadata and real live prices
  const bySector = (positions ?? []).reduce<Record<string, number>>((acc, p) => {
    const sector = symbolMeta?.find((s) => s.ticker === p.symbol)?.sector ?? "Other";
    const price = quoteMap?.[p.symbol]?.price ?? Number(p.avg_cost);
    acc[sector] = (acc[sector] ?? 0) + Number(p.qty) * price;
    return acc;
  }, {});
  const allocData = Object.entries(bySector).map(([name, value]) => ({ name, value }));
  const colors = [
    "oklch(0.78 0.13 170)",
    "oklch(0.72 0.15 220)",
    "oklch(0.78 0.14 90)",
    "oklch(0.68 0.2 300)",
    "oklch(0.72 0.18 30)",
  ];

  return (
    <>
      <PageHeader title="Analytics" subtitle="Performance, risk exposure, and behavioral stats." />
      <PageBody>
        <div className="grid gap-4 md:grid-cols-3">
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Gross profit</p>
            <p className="num mt-2 text-2xl font-semibold text-success">
              {inr(grossProfit, { sign: true })}
            </p>
            <p className="mt-1 text-xs text-muted-foreground">{winners} winning trades</p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Gross loss</p>
            <p className="num mt-2 text-2xl font-semibold text-destructive">{inr(grossLoss)}</p>
            <p className="mt-1 text-xs text-muted-foreground">{losers} losing trades</p>
          </div>
          <div className="rounded-xl border border-primary/40 bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Net realized P/L</p>
            <p
              className={`num mt-2 text-2xl font-semibold ${totalPnl >= 0 ? "text-success" : "text-destructive"}`}
            >
              {inr(totalPnl, { sign: true })}
            </p>
            <p className="mt-1 text-xs text-muted-foreground">
              Gross profit minus gross loss — losses already deducted
            </p>
          </div>
        </div>

        <div className="grid gap-4 md:grid-cols-4">
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Win rate</p>
            <p className="num mt-2 text-2xl font-semibold">{pct(winRate, 1, false)}</p>
            <p className="text-xs text-muted-foreground">
              {winners}W / {losers}L
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Profit factor</p>
            <p className="num mt-2 text-2xl font-semibold">
              {profitFactor === null ? "—" : profitFactor.toFixed(2)}
            </p>
            <p className="text-xs text-muted-foreground">
              {profitFactor === null ? "No losing trades yet" : "Gross profit ÷ gross loss"}
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Avg win</p>
            <p className="num mt-2 text-2xl font-semibold text-success">
              {inr(avgWin, { sign: true })}
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Avg loss</p>
            <p className="num mt-2 text-2xl font-semibold text-destructive">
              {inr(avgLoss, { sign: true })}
            </p>
          </div>
        </div>

        <div className="grid gap-6 lg:grid-cols-3">
          <Section title="Monthly realized P/L" className="lg:col-span-2">
            <div className="p-4">
              {monthly.length > 0 ? (
                <ResponsiveContainer width="100%" height={260}>
                  <BarChart data={monthly}>
                    <XAxis
                      dataKey="month"
                      stroke="oklch(0.5 0.02 260)"
                      fontSize={10}
                      tickLine={false}
                      axisLine={false}
                    />
                    <YAxis
                      stroke="oklch(0.5 0.02 260)"
                      fontSize={10}
                      tickLine={false}
                      axisLine={false}
                      tickFormatter={(v) => inr(v, { compact: true })}
                    />
                    <Tooltip
                      contentStyle={{
                        background: "oklch(0.21 0.013 260)",
                        border: "1px solid oklch(1 0 0 / 12%)",
                        borderRadius: 8,
                        fontSize: 12,
                      }}
                      formatter={(v: number) => [inr(v, { sign: true }), "P/L"]}
                    />
                    <Bar dataKey="pnl" fill="oklch(0.78 0.13 170)" radius={[4, 4, 0, 0]} />
                  </BarChart>
                </ResponsiveContainer>
              ) : (
                <Empty
                  title="No realized trades yet"
                  body="Monthly P/L builds up as automations close positions."
                />
              )}
            </div>
          </Section>
          <Section title="Sector allocation">
            <div className="p-4">
              {allocData.length > 0 ? (
                <ResponsiveContainer width="100%" height={220}>
                  <PieChart>
                    <Pie
                      data={allocData}
                      dataKey="value"
                      innerRadius={45}
                      outerRadius={80}
                      paddingAngle={2}
                    >
                      {allocData.map((_, i) => (
                        <Cell key={i} fill={colors[i % colors.length]} />
                      ))}
                    </Pie>
                    <Tooltip
                      contentStyle={{
                        background: "oklch(0.21 0.013 260)",
                        border: "1px solid oklch(1 0 0 / 12%)",
                        borderRadius: 8,
                        fontSize: 12,
                      }}
                      formatter={(v: number) => inr(v)}
                    />
                  </PieChart>
                </ResponsiveContainer>
              ) : (
                <div className="p-6 text-xs text-muted-foreground">No positions to analyse.</div>
              )}
            </div>
          </Section>
        </div>

        <Section title="Drawdown">
          <div className="p-4">
            {dd.length >= 3 ? (
              <ResponsiveContainer width="100%" height={200}>
                <AreaChart data={dd}>
                  <defs>
                    <linearGradient id="dd" x1="0" y1="0" x2="0" y2="1">
                      <stop offset="0%" stopColor="oklch(0.65 0.24 25)" stopOpacity={0.5} />
                      <stop offset="100%" stopColor="oklch(0.65 0.24 25)" stopOpacity={0} />
                    </linearGradient>
                  </defs>
                  <XAxis dataKey="x" hide />
                  <YAxis
                    stroke="oklch(0.5 0.02 260)"
                    fontSize={10}
                    tickLine={false}
                    axisLine={false}
                    unit="%"
                  />
                  <Tooltip
                    contentStyle={{
                      background: "oklch(0.21 0.013 260)",
                      border: "1px solid oklch(1 0 0 / 12%)",
                      borderRadius: 8,
                      fontSize: 12,
                    }}
                    formatter={(v: number) => [`${v.toFixed(2)}%`, "Below peak"]}
                  />
                  <Area
                    type="monotone"
                    dataKey="v"
                    stroke="oklch(0.65 0.24 25)"
                    fill="url(#dd)"
                    strokeWidth={2}
                  />
                </AreaChart>
              </ResponsiveContainer>
            ) : (
              <Empty
                title="Not enough history yet"
                body="Drawdown is computed from equity snapshots as your automations run."
              />
            )}
          </div>
        </Section>
      </PageBody>
    </>
  );
}
