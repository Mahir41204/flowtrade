import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { tradesApi } from "@/lib/api/resources";
import { strategyOf, todaysActivity } from "@/lib/trades";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Side, PnL } from "@/components/rf/badges";
import {
  Table,
  TableHeader,
  TableBody,
  TableRow,
  TableHead,
  TableCell,
} from "@/components/ui/table";
import { Skeleton } from "@/components/ui/skeleton";
import { Button } from "@/components/ui/button";
import { useIsMobile } from "@/hooks/use-mobile";
import { inr, price, dateTime } from "@/lib/format";
import { X, ArrowUp, ArrowDown, ArrowUpDown } from "lucide-react";

type SortKey = "date" | "pnl";

function SortIcon({ active, dir }: { active: boolean; dir: "asc" | "desc" }) {
  if (!active) return <ArrowUpDown className="h-3 w-3 text-muted-foreground/50" />;
  return dir === "asc" ? <ArrowUp className="h-3 w-3" /> : <ArrowDown className="h-3 w-3" />;
}

export const Route = createFileRoute("/_authenticated/app/trades")({
  component: Trades,
});

function Trades() {
  const { user } = useAuthUser();
  const isMobile = useIsMobile();
  const [modeFilter, setModeFilter] = useState<string>("all");
  const [side, setSide] = useState<string>("all");
  const [selected, setSelected] = useState<string | null>(null);
  const [sortKey, setSortKey] = useState<SortKey>("date");
  const [sortDir, setSortDir] = useState<"asc" | "desc">("desc");
  // Starts at the same 200-row cap as before (the "Executed today" stats
  // below are computed off this same unfiltered fetch, so shrinking the
  // default would make them undercount on an unusually active day) -- but
  // now the cap is visible and liftable instead of a silent ceiling.
  const PAGE_SIZE = 200;
  const [limit, setLimit] = useState(PAGE_SIZE);

  const {
    data: trades,
    isLoading,
    isFetching,
  } = useQuery({
    queryKey: ["trades-full", user?.id, limit],
    queryFn: () => tradesApi.list({ limit }),
    enabled: !!user,
  });
  const hasMore = (trades ?? []).length >= limit;

  const filtered = (trades ?? []).filter(
    (t) => (modeFilter === "all" || t.mode === modeFilter) && (side === "all" || t.side === side),
  );

  function toggleSort(key: SortKey) {
    if (sortKey === key) {
      setSortDir((d) => (d === "asc" ? "desc" : "asc"));
    } else {
      setSortKey(key);
      setSortDir("desc");
    }
  }
  const sorted = [...filtered].sort((a, b) => {
    const mult = sortDir === "asc" ? 1 : -1;
    return sortKey === "date"
      ? mult * (new Date(a.executed_at).getTime() - new Date(b.executed_at).getTime())
      : mult * (Number(a.pnl) - Number(b.pnl));
  });

  const selectedTrade = filtered.find((t) => t.id === selected);
  const exp = selectedTrade?.explanation;

  // Realized P&L across the filtered set, split into its two halves rather
  // than shown only as a net figure. Every closing trade carries a signed
  // pnl, so the net below IS after losses are deducted -- showing the gross
  // sides alongside it is what makes that visible instead of something the
  // user has to take on trust.
  const grossProfit = filtered.reduce((s, t) => (Number(t.pnl) > 0 ? s + Number(t.pnl) : s), 0);
  const grossLoss = filtered.reduce((s, t) => (Number(t.pnl) < 0 ? s + Number(t.pnl) : s), 0);
  const netPnl = grossProfit + grossLoss;
  const closingTrades = filtered.filter((t) => Number(t.pnl) !== 0).length;

  // Counted off the UNFILTERED list on purpose: this answers "how much did
  // the engine do today", which a side or mode filter would quietly
  // understate.
  const today = todaysActivity(trades ?? []);

  return (
    <>
      <PageHeader
        title="Trade history"
        subtitle="Every trade the engine made, with a full explanation."
      />
      <PageBody>
        <Section
          title="Executed today"
          subtitle={`${today.trades.length} trade${today.trades.length === 1 ? "" : "s"} across ${today.byStrategy.length} source${today.byStrategy.length === 1 ? "" : "s"} — a high total spread over many strategies is not the same as one strategy overtrading.`}
        >
          <div className="grid gap-4 p-5 md:grid-cols-3">
            <div className="rounded-lg border border-border bg-surface p-4">
              <p className="text-xs uppercase text-muted-foreground">Total trades today</p>
              <p className="num mt-1 text-2xl font-semibold">{today.trades.length}</p>
            </div>
            <div className="rounded-lg border border-border bg-surface p-4">
              <p className="text-xs uppercase text-muted-foreground">Buys</p>
              <p className="num mt-1 text-2xl font-semibold text-success">{today.buys}</p>
            </div>
            <div className="rounded-lg border border-border bg-surface p-4">
              <p className="text-xs uppercase text-muted-foreground">Sells</p>
              <p className="num mt-1 text-2xl font-semibold text-destructive">{today.sells}</p>
            </div>
          </div>
          {today.byStrategy.length > 0 ? (
            <div className="overflow-x-auto border-t border-border">
              <table className="w-full text-sm">
                <thead className="text-xs uppercase text-muted-foreground">
                  <tr>
                    <th className="px-5 py-2 text-left">Strategy</th>
                    <th className="px-5 py-2 text-right">Buys</th>
                    <th className="px-5 py-2 text-right">Sells</th>
                    <th className="px-5 py-2 text-right">Total</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {today.byStrategy.map((r) => (
                    <tr key={r.name}>
                      <td className="px-5 py-2">{r.name}</td>
                      <td className="num px-5 py-2 text-right text-success">{r.buys}</td>
                      <td className="num px-5 py-2 text-right text-destructive">{r.sells}</td>
                      <td className="num px-5 py-2 text-right font-medium">{r.total}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : (
            <p className="border-t border-border px-5 py-4 text-sm text-muted-foreground">
              No trades executed today yet.
            </p>
          )}
        </Section>

        <div className="flex items-center gap-2 text-sm">
          <select
            value={modeFilter}
            onChange={(e) => setModeFilter(e.target.value)}
            className="rounded-md border border-input bg-surface px-3 py-1.5"
          >
            <option value="all">All modes</option>
            <option value="paper">Paper</option>
            <option value="live">Live</option>
          </select>
          <select
            value={side}
            onChange={(e) => setSide(e.target.value)}
            className="rounded-md border border-input bg-surface px-3 py-1.5"
          >
            <option value="all">Buy & Sell</option>
            <option value="buy">Buy only</option>
            <option value="sell">Sell only</option>
          </select>
        </div>

        <div className="grid gap-4 md:grid-cols-3">
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Gross profit</p>
            <PnL value={grossProfit} className="mt-2 block text-xl font-semibold" />
            <p className="mt-1 text-xs text-muted-foreground">Winning trades only</p>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Gross loss</p>
            <PnL value={grossLoss} className="mt-2 block text-xl font-semibold" />
            <p className="mt-1 text-xs text-muted-foreground">Losing trades only</p>
          </div>
          <div className="rounded-xl border border-primary/40 bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">Net realized P/L</p>
            <PnL value={netPnl} className="mt-2 block text-xl font-semibold" />
            <p className="mt-1 text-xs text-muted-foreground">
              Profit minus loss, across {closingTrades} closing trade
              {closingTrades === 1 ? "" : "s"}
              {modeFilter !== "all" ? ` (${modeFilter} only)` : ""}
              {hasMore
                ? // This is the currently loaded/filtered page, not necessarily
                  // every trade you've ever made -- without this, it silently
                  // disagrees with Analytics' all-time, paper-only total the
                  // moment trade count exceeds this page's limit, and there's
                  // no other signal on screen that the two numbers even answer
                  // different questions.
                  `, most recent ${limit.toLocaleString("en-IN")} loaded -- not your full history (see Analytics for an all-time total)`
                : ""}
            </p>
          </div>
        </div>

        <Section
          title={`${filtered.length} trades`}
          subtitle="Buys show the price paid; sells show the price received and the P/L realized against average cost. Click Date or P/L to sort, click a row for the full explanation."
        >
          {isLoading ? (
            <div className="space-y-3 p-5">
              {Array.from({ length: 6 }).map((_, i) => (
                <Skeleton key={i} className="h-8 w-full" />
              ))}
            </div>
          ) : filtered.length > 0 && isMobile ? (
            <div>
              <div className="flex items-center gap-2 border-b border-border px-4 py-2 text-xs">
                <span className="text-muted-foreground">Sort:</span>
                <button
                  onClick={() => toggleSort("date")}
                  className="flex items-center gap-1 rounded-md px-2 py-1 hover:bg-surface-2"
                >
                  Date <SortIcon active={sortKey === "date"} dir={sortDir} />
                </button>
                <button
                  onClick={() => toggleSort("pnl")}
                  className="flex items-center gap-1 rounded-md px-2 py-1 hover:bg-surface-2"
                >
                  P/L <SortIcon active={sortKey === "pnl"} dir={sortDir} />
                </button>
              </div>
              <div className="divide-y divide-border">
                {sorted.map((t) => (
                  <button
                    key={t.id}
                    onClick={() => setSelected(t.id)}
                    className="flex w-full flex-col gap-1.5 px-4 py-3 text-left text-sm hover:bg-surface-2"
                  >
                    <div className="flex items-center justify-between">
                      <span className="font-medium">{t.symbol}</span>
                      <Side side={t.side} />
                    </div>
                    <div className="flex items-center justify-between text-xs text-muted-foreground">
                      <span className="truncate">{strategyOf(t)}</span>
                      <span className="num shrink-0">{dateTime(t.executed_at)}</span>
                    </div>
                    <div className="flex items-center justify-between">
                      <span className="num text-xs text-muted-foreground">
                        {Number(t.qty)} @ {price(Number(t.price))}
                      </span>
                      <PnL value={Number(t.pnl)} zeroDash className="text-xs" />
                    </div>
                    <span className="text-[10px] uppercase text-muted-foreground">
                      {t.mode.replace("_", "-")}
                    </span>
                  </button>
                ))}
              </div>
            </div>
          ) : filtered.length > 0 ? (
            <Table>
              <TableHeader>
                <TableRow className="hover:bg-transparent">
                  <TableHead className="px-5 text-xs uppercase">
                    <button
                      onClick={() => toggleSort("date")}
                      className="flex items-center gap-1 hover:text-foreground"
                    >
                      Date &amp; time <SortIcon active={sortKey === "date"} dir={sortDir} />
                    </button>
                  </TableHead>
                  <TableHead className="px-5 text-xs uppercase">Symbol</TableHead>
                  <TableHead className="px-5 text-xs uppercase">Strategy</TableHead>
                  <TableHead className="px-5 text-xs uppercase">Side</TableHead>
                  <TableHead className="px-5 text-right text-xs uppercase">Qty</TableHead>
                  <TableHead className="px-5 text-right text-xs uppercase">Price</TableHead>
                  <TableHead className="px-5 text-right text-xs uppercase">Trade value</TableHead>
                  <TableHead className="px-5 text-right text-xs uppercase">
                    <button
                      onClick={() => toggleSort("pnl")}
                      className="ml-auto flex items-center gap-1 hover:text-foreground"
                    >
                      Realized P/L <SortIcon active={sortKey === "pnl"} dir={sortDir} />
                    </button>
                  </TableHead>
                  <TableHead className="px-5 text-xs uppercase">Mode</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {sorted.map((t) => (
                  <TableRow
                    key={t.id}
                    onClick={() => setSelected(t.id)}
                    className="cursor-pointer hover:bg-surface-2"
                  >
                    <TableCell className="num whitespace-nowrap px-5 py-3 text-xs text-muted-foreground">
                      {dateTime(t.executed_at)}
                    </TableCell>
                    <TableCell className="px-5 py-3 font-medium">{t.symbol}</TableCell>
                    <TableCell className="px-5 py-3 text-xs">{strategyOf(t)}</TableCell>
                    <TableCell className="px-5 py-3">
                      <Side side={t.side} />
                    </TableCell>
                    <TableCell className="num px-5 py-3 text-right">{Number(t.qty)}</TableCell>
                    <TableCell className="num px-5 py-3 text-right">
                      <span className="text-[10px] uppercase text-muted-foreground">
                        {t.side === "buy" ? "bought @ " : "sold @ "}
                      </span>
                      {price(Number(t.price))}
                    </TableCell>
                    <TableCell className="num px-5 py-3 text-right">
                      {inr(Number(t.qty) * Number(t.price))}
                    </TableCell>
                    <TableCell className="px-5 py-3 text-right">
                      <PnL value={Number(t.pnl)} zeroDash />
                    </TableCell>
                    <TableCell className="px-5 py-3 text-xs uppercase text-muted-foreground">
                      {t.mode.replace("_", "-")}
                    </TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          ) : (
            <Empty
              title="No trades yet"
              body="Deploy an automation or place a manual order to populate this list."
            />
          )}
          {hasMore && (
            <div className="flex justify-center border-t border-border p-4">
              <Button
                variant="outline"
                size="sm"
                disabled={isFetching}
                onClick={() => setLimit((l) => l + PAGE_SIZE)}
              >
                {isFetching ? "Loading…" : `Load ${PAGE_SIZE} more`}
              </Button>
            </div>
          )}
        </Section>

        {selectedTrade && exp && (
          <div
            className="fixed inset-0 z-50 flex items-center justify-center bg-black/60 p-4"
            onClick={() => setSelected(null)}
          >
            <div
              onClick={(e) => e.stopPropagation()}
              className="w-full max-w-lg rounded-xl border border-border bg-card p-6"
            >
              <div className="mb-4 flex items-start justify-between">
                <div>
                  <p className="text-lg font-semibold">
                    {selectedTrade.side.toUpperCase()} {Number(selectedTrade.qty)}{" "}
                    {selectedTrade.symbol} @ {price(Number(selectedTrade.price))}
                  </p>
                  <p className="num mt-0.5 text-xs text-muted-foreground">
                    {dateTime(selectedTrade.executed_at)} ·{" "}
                    {inr(Number(selectedTrade.qty) * Number(selectedTrade.price))} total
                  </p>
                </div>
                <button onClick={() => setSelected(null)} aria-label="Close">
                  <X className="h-5 w-5" />
                </button>
              </div>
              <div className="space-y-4 text-sm">
                <div>
                  <p className="text-xs uppercase text-muted-foreground">Strategy</p>
                  <p>{strategyOf(selectedTrade)}</p>
                  {exp.universeSource && (
                    <p className="mt-0.5 text-xs text-muted-foreground">
                      Selected from{" "}
                      {exp.universeSource === "automation"
                        ? `the stock list chosen for this automation${exp.universeSize ? ` (${exp.universeSize} stocks)` : ""}`
                        : exp.universeSource === "watchlist"
                          ? `your watchlist${exp.universeSize ? ` (${exp.universeSize} stocks)` : ""}`
                          : `the full tracked universe${exp.universeSize ? ` (${exp.universeSize} stocks)` : ""} — narrow this from the automation's own settings`}
                    </p>
                  )}
                </div>
                <div>
                  <p className="text-xs uppercase text-muted-foreground">Why this trade</p>
                  <p>{exp.reason}</p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Triggered rule: <code>{exp.triggeredRule}</code>
                  </p>
                </div>
                {exp.marketContext && (
                  <div>
                    <p className="text-xs uppercase text-muted-foreground">Market context</p>
                    <div className="mt-1 grid grid-cols-2 gap-2 text-xs">
                      <div>
                        Close: <span className="num">₹{exp.marketContext.close?.toFixed(2)}</span>
                      </div>
                      <div>
                        SMA20: <span className="num">₹{exp.marketContext.sma20?.toFixed(2)}</span>
                      </div>
                      <div>
                        SMA50: <span className="num">₹{exp.marketContext.sma50?.toFixed(2)}</span>
                      </div>
                      <div>
                        RSI14: <span className="num">{exp.marketContext.rsi14?.toFixed(1)}</span>
                      </div>
                    </div>
                  </div>
                )}
                {exp.riskEvaluation && (
                  <div>
                    <p className="text-xs uppercase text-muted-foreground">Risk decision</p>
                    <p className="text-xs text-muted-foreground">{exp.riskEvaluation.reason}</p>
                    {exp.riskEvaluation.sizingReason && (
                      <p className="text-xs text-muted-foreground">
                        {exp.riskEvaluation.sizingReason}
                      </p>
                    )}
                  </div>
                )}
                <div className="border-t border-border pt-3 text-xs text-muted-foreground">
                  Realized P/L:{" "}
                  <span
                    className={`num ${Number(selectedTrade.pnl) >= 0 ? "text-success" : "text-destructive"}`}
                  >
                    {Number(selectedTrade.pnl) === 0
                      ? "— (opening trade, P/L realizes on exit)"
                      : inr(Number(selectedTrade.pnl), { sign: true })}
                  </span>
                  {exp.executionTs && <> · executed {dateTime(exp.executionTs)}</>}
                </div>
              </div>
            </div>
          </div>
        )}
      </PageBody>
    </>
  );
}
