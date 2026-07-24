import { createFileRoute } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { tradesApi, positionsApi } from "@/lib/api/resources";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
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
import { NSE_SYMBOLS } from "@/lib/nse";
import { marketFeed } from "@/lib/providers/market/simulated";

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

  const t = trades ?? [];
  const totalPnl = t.reduce((s, x) => s + Number(x.pnl), 0);
  const winners = t.filter((x) => Number(x.pnl) > 0).length;
  const losers = t.filter((x) => Number(x.pnl) < 0).length;
  const winRate = winners + losers > 0 ? (winners / (winners + losers)) * 100 : 0;
  const avgWin =
    winners > 0
      ? t.filter((x) => Number(x.pnl) > 0).reduce((s, x) => s + Number(x.pnl), 0) / winners
      : 0;
  const avgLoss =
    losers > 0
      ? t.filter((x) => Number(x.pnl) < 0).reduce((s, x) => s + Number(x.pnl), 0) / losers
      : 0;

  // synthetic monthly returns
  const months = [
    "Jan",
    "Feb",
    "Mar",
    "Apr",
    "May",
    "Jun",
    "Jul",
    "Aug",
    "Sep",
    "Oct",
    "Nov",
    "Dec",
  ];
  const monthly = months.map((m, i) => ({
    month: m,
    ret: (Math.sin(i * 0.9) * 3 + Math.cos(i * 0.5) * 2 + 1.2).toFixed(2),
  }));

  // drawdown chart
  const dd = Array.from({ length: 60 }, (_, i) => ({
    x: i,
    v: -(Math.abs(Math.sin(i / 4)) * 6 + Math.abs(Math.cos(i / 8)) * 3),
  }));

  // sector allocation
  const bySector = (positions ?? []).reduce<Record<string, number>>((acc, p) => {
    const sym = NSE_SYMBOLS.find((s) => s.ticker === p.symbol);
    const key = sym?.sector ?? "Other";
    const q = marketFeed.getQuote(p.symbol);
    acc[key] = (acc[key] ?? 0) + Number(p.qty) * q.price;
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
        <div className="grid gap-4 md:grid-cols-4">
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Realized P/L</p>
            <p
              className={`num mt-2 text-2xl font-semibold ${totalPnl >= 0 ? "text-success" : "text-destructive"}`}
            >
              {inr(totalPnl, { sign: true, compact: true })}
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Win rate</p>
            <p className="num mt-2 text-2xl font-semibold">{pct(winRate, 1, false)}</p>
            <p className="text-xs text-muted-foreground">
              {winners}W / {losers}L
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Avg win</p>
            <p className="num mt-2 text-2xl font-semibold text-success">
              {inr(avgWin, { sign: true, compact: true })}
            </p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Avg loss</p>
            <p className="num mt-2 text-2xl font-semibold text-destructive">
              {inr(avgLoss, { sign: true, compact: true })}
            </p>
          </div>
        </div>

        <div className="grid gap-6 lg:grid-cols-3">
          <Section title="Monthly returns" className="lg:col-span-2">
            <div className="p-4">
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
                    unit="%"
                  />
                  <Tooltip
                    contentStyle={{
                      background: "oklch(0.21 0.013 260)",
                      border: "1px solid oklch(1 0 0 / 12%)",
                      borderRadius: 8,
                      fontSize: 12,
                    }}
                  />
                  <Bar dataKey="ret" fill="oklch(0.78 0.13 170)" radius={[4, 4, 0, 0]} />
                </BarChart>
              </ResponsiveContainer>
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
                      formatter={(v: number) => inr(v, { compact: true })}
                    />
                  </PieChart>
                </ResponsiveContainer>
              ) : (
                <div className="p-6 text-xs text-muted-foreground">No positions to analyse.</div>
              )}
            </div>
          </Section>
        </div>

        <Section title="Drawdown (illustrative)">
          <div className="p-4">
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
          </div>
        </Section>
      </PageBody>
    </>
  );
}
