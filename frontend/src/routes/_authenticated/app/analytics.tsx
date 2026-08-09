import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { positionsApi, marketApi, portfoliosApi, tradesApi } from "@/lib/api/resources";
import { useAuthUser } from "@/lib/use-auth";
import { useMarketOpen } from "@/lib/use-market-status";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { inr, pct, dateTime, IST_TIME_ZONE } from "@/lib/format";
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

// Live trading never writes a local Trade/Position row (broker-derived
// only, see CLAUDE.md) -- there's nothing for this page's queries to read
// for that mode, so unlike the dashboard's three-way book selector this one
// only offers the two books this page can actually analyze.
type AnalyticsMode = "paper" | "live_sim";

// Drawdown reads the same equity-snapshot table the dashboard does, capped
// at the server's own maximum (roughly 3 months at the engine's 5-minute
// snapshot cadence -- see portfolio.go's maxHistoryLimit) rather than the
// dashboard's smaller default window, since this chart's whole purpose is
// showing the full run, not just a recent slice.
const DRAWDOWN_HISTORY_LIMIT = 5000;

function monthLabel(key: string): string {
  const [year, month] = key.split("-").map(Number);
  return new Date(year, month - 1, 1).toLocaleDateString("en-IN", {
    timeZone: IST_TIME_ZONE,
    month: "short",
    year: "2-digit",
  });
}

function Analytics() {
  const { user } = useAuthUser();
  const { isOpen: marketOpen } = useMarketOpen();
  const [mode, setMode] = useState<AnalyticsMode>("paper");

  // Server-computed over the mode's FULL trade history -- never capped like
  // a raw trade list would be, so win rate/profit factor/monthly P&L cover
  // every trade since the first automation of this mode was deployed, not
  // just a recent page of them. See handlers.TradeHandler.GetStats.
  const { data: stats } = useQuery({
    queryKey: ["a-trade-stats", user?.id, mode],
    queryFn: () => tradesApi.stats(mode),
    enabled: !!user,
  });
  const { data: positions } = useQuery({
    queryKey: ["a-positions", user?.id, mode],
    queryFn: () => positionsApi.list({ mode }),
    enabled: !!user,
  });
  const { data: history } = useQuery({
    queryKey: ["a-history", user?.id, mode],
    queryFn: () => portfoliosApi.history({ mode, limit: DRAWDOWN_HISTORY_LIMIT }),
    enabled: !!user,
  });
  const symbols = [...new Set((positions ?? []).map((p) => p.symbol))];
  const { data: quoteMap } = useQuery({
    queryKey: ["a-quotes", symbols.join(",")],
    queryFn: () => marketApi.quotes(symbols),
    enabled: symbols.length > 0,
    refetchInterval: marketOpen ? 15_000 : false,
  });
  const { data: symbolMeta } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });

  // Gross profit and gross loss are shown alongside the net rather than
  // instead of it. "Realized P/L: +₹4,120" alone doesn't say whether that's
  // ₹4,120 of pure profit or ₹18,000 of wins against ₹13,880 of losses, and
  // those are very different results.
  const grossProfit = stats?.gross_profit ?? 0;
  const grossLoss = stats?.gross_loss ?? 0;
  const totalPnl = stats?.net_pnl ?? 0;
  const winners = stats?.wins ?? 0;
  const losers = stats?.losses ?? 0;
  const profitFactor = stats?.profit_factor ?? null;
  const winRate = stats?.win_rate_pct ?? 0;
  const avgWin = stats?.avg_win ?? 0;
  const avgLoss = stats?.avg_loss ?? 0;
  const monthly = (stats?.monthly ?? []).map((m) => ({ month: monthLabel(m.month), pnl: m.pnl }));

  // Real drawdown from recorded equity snapshots: % below the running peak
  // at each point. Needs at least a few snapshots to mean anything.
  const sortedHistory = [...(history ?? [])].sort(
    (a, b) => new Date(a.ts).getTime() - new Date(b.ts).getTime(),
  );
  let peak = -Infinity;
  const dd = sortedHistory.map((h) => {
    const equity = Number(h.equity);
    peak = Math.max(peak, equity);
    return {
      x: new Date(h.ts).toLocaleString("en-IN", {
        timeZone: IST_TIME_ZONE,
        day: "2-digit",
        month: "short",
        hour: "2-digit",
        minute: "2-digit",
      }),
      v: peak > 0 ? ((equity - peak) / peak) * 100 : 0,
    };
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
      <PageHeader
        title="Analytics"
        subtitle={
          stats?.since
            ? `Full history since ${dateTime(stats.since)} -- ${stats.total_trades} trade(s).`
            : "Performance, risk exposure, and behavioral stats."
        }
        actions={
          <div className="flex items-center rounded-md border border-border bg-surface p-0.5 text-xs">
            {(["paper", "live_sim"] as const).map((m) => (
              <button
                key={m}
                onClick={() => setMode(m)}
                className={`rounded px-3 py-1.5 font-medium transition-colors ${
                  mode === m
                    ? "bg-primary/10 text-primary"
                    : "text-muted-foreground hover:text-foreground"
                }`}
              >
                {m === "paper" ? "Paper" : "Live-sim"}
              </button>
            ))}
          </div>
        }
      />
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
                  <XAxis
                    dataKey="x"
                    stroke="oklch(0.5 0.02 260)"
                    fontSize={10}
                    tickLine={false}
                    axisLine={false}
                    minTickGap={40}
                  />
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
