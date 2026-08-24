import { useEffect, useMemo, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { strategiesApi, adminApi } from "@/lib/api/resources";
import { inr, price, dateOnly } from "@/lib/format";
import { TradingChart, type TradeMarker } from "@/components/rf/trading-chart";
import { ApiError } from "@/lib/api/http";
import { cn } from "@/lib/utils";
import type {
  Strategy,
  StrategyExampleTrade,
  StrategyExplainResponse,
  StrategyExplainer,
} from "@/lib/api/types";

// A note is flagged as a warning callout (rather than a plain caveat) when it
// opens with one of these all-caps markers -- written that way in
// backend/internal/engine/explain.go specifically so this heuristic can spot
// them without a second, parallel "severity" field to keep in sync.
const WARNING_MARKERS = [
  "TRADE SECRET",
  "CRITICAL DATA-QUALITY CAVEAT",
  "STRUCTURAL LIMIT",
  "THREE HONEST CAVEATS",
  "THIS DOES NOT READ",
];

function isWarningNote(note: string): boolean {
  return WARNING_MARKERS.some((m) => note.startsWith(m));
}

/**
 * Admin-only Strategy Guide: exact entry/exit rules, the formulas behind
 * every indicator, and real default parameters for every marketplace
 * strategy -- transcribed from the Go strategy source itself (see backend
 * engine.StrategyExplainers), not a marketing paraphrase of it. Pairs each
 * strategy with a real backtest-derived example -- an actual traded
 * symbol's chart with its own buy/sell fills marked on it -- so the numbers
 * above aren't abstract.
 *
 * Deliberately separate from StrategiesTab (P&L + moderation): this is a
 * study/reference surface, not an operational one.
 */
export function StrategyGuideTab() {
  const { data: strategies, isLoading } = useQuery({
    queryKey: ["adm-strategy-guide-list"],
    queryFn: () => strategiesApi.listPublic(),
  });

  const sorted = useMemo(
    () => [...(strategies ?? [])].sort((a, b) => a.name.localeCompare(b.name)),
    [strategies],
  );

  const [selectedId, setSelectedId] = useState<string | null>(null);
  const selected = sorted.find((s) => s.id === selectedId) ?? sorted[0] ?? null;

  // A strategy's example is a fresh, full-universe backtest -- genuinely
  // expensive (the underlying loadUniverse does one sequential DB round
  // trip per tracked symbol before any simulation even starts). Nothing
  // cancels the previous request when the selection changes (this app's
  // apiRequest doesn't wire an AbortSignal, matching every other useQuery
  // call here), so clicking through several strategies before each one
  // finishes loading piles up multiple full backtests running concurrently
  // server-side for no benefit -- only the last one's result is ever shown.
  // Disabling the picker while one is in flight is cheap insurance against
  // that pile-up.
  const [detailLoading, setDetailLoading] = useState(false);

  return (
    <div className="grid gap-4 lg:grid-cols-[280px_1fr]">
      <div className="max-h-[75vh] overflow-y-auto rounded-xl border border-border bg-card lg:sticky lg:top-4">
        <p className="border-b border-border p-3 text-xs uppercase tracking-widest text-muted-foreground">
          Strategies ({sorted.length})
        </p>
        {isLoading && <p className="p-4 text-sm text-muted-foreground">Loading…</p>}
        <ul className="divide-y divide-border">
          {sorted.map((s) => (
            <li key={s.id}>
              <button
                onClick={() => setSelectedId(s.id)}
                disabled={detailLoading}
                className={cn(
                  "block w-full px-3 py-2.5 text-left text-sm disabled:cursor-not-allowed disabled:opacity-50",
                  selected?.id === s.id ? "bg-primary/10 text-primary" : "hover:bg-surface-2",
                )}
              >
                <p className="font-medium">{s.name}</p>
                <p className="text-xs text-muted-foreground">
                  {s.category} · {s.engine_key}
                </p>
              </button>
            </li>
          ))}
        </ul>
      </div>
      <div className="min-w-0">
        {!isLoading && selected && (
          <StrategyGuideDetail key={selected.id} strategy={selected} onLoadingChange={setDetailLoading} />
        )}
        {!isLoading && !selected && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            No strategies found.
          </div>
        )}
      </div>
    </div>
  );
}

function StrategyGuideDetail({
  strategy,
  onLoadingChange,
}: {
  strategy: Strategy;
  onLoadingChange: (loading: boolean) => void;
}) {
  const [symbol, setSymbol] = useState<string | undefined>(undefined);
  const { data, isLoading, isFetching, error } = useQuery({
    queryKey: ["adm-strategy-explain", strategy.id, symbol],
    queryFn: () => adminApi.strategyExplain(strategy.id, symbol),
  });

  // isFetching (not isLoading) also covers a symbol-dropdown change on the
  // SAME strategy re-running the backtest -- that's just as expensive and
  // just as worth guarding the picker against.
  useEffect(() => {
    onLoadingChange(isFetching);
    return () => onLoadingChange(false);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isFetching]);

  const explainer = data?.explainer;

  return (
    <div className="space-y-4">
      <div className="rounded-xl border border-border bg-card p-5">
        <div className="flex flex-wrap items-start justify-between gap-3">
          <div>
            <h2 className="text-lg font-semibold">{strategy.name}</h2>
            <p className="mt-1 text-xs text-muted-foreground">
              {strategy.category} · {strategy.holding_period} · engine key{" "}
              <code className="rounded bg-surface px-1 py-0.5">{strategy.engine_key}</code>
            </p>
          </div>
          <div className="flex flex-wrap gap-2 text-xs">
            <span className="rounded-full border border-border px-2 py-1">
              Risk: {strategy.risk_level}
            </span>
            <span className="rounded-full border border-border px-2 py-1">
              Min capital: {inr(strategy.min_capital)}
            </span>
            {strategy.data_quality === "simulated_fundamentals" && (
              <span className="rounded-full border border-destructive/40 bg-destructive/10 px-2 py-1 text-destructive">
                Simulated fundamentals -- paper only
              </span>
            )}
          </div>
        </div>
        {explainer && <p className="mt-3 text-sm text-muted-foreground">{explainer.overview}</p>}
        {!explainer && !isLoading && (
          <p className="mt-3 text-sm text-muted-foreground">
            No admin documentation exists for this strategy's engine key yet.
          </p>
        )}
      </div>

      {isLoading && (
        <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
          Running a fresh backtest to pull real example trades…
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-destructive/40 bg-destructive/5 p-4 text-sm text-destructive">
          {error instanceof ApiError ? error.message : "Failed to load this strategy's guide."}
        </div>
      )}

      {explainer && data && (
        <>
          <RuleSections explainer={explainer} />
          <ExampleChartSection data={data} onSymbolChange={setSymbol} />
        </>
      )}
    </div>
  );
}

function RuleSections({ explainer }: { explainer: StrategyExplainer }) {
  return (
    <div className="grid gap-4 md:grid-cols-2">
      <Section title="Formulas -- how it's calculated">
        <ul className="space-y-2 text-sm">
          {explainer.formulas.map((f, i) => (
            <li key={i} className="rounded-md bg-surface p-2.5 font-mono text-xs leading-relaxed">
              {f}
            </li>
          ))}
        </ul>
      </Section>

      <Section title="Parameters (real defaults)">
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead className="text-muted-foreground">
              <tr>
                <th className="pb-1.5 pr-3 text-left">Name</th>
                <th className="pb-1.5 pr-3 text-left">Default</th>
                <th className="pb-1.5 text-left">Meaning</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {explainer.parameters.map((p) => (
                <tr key={p.name}>
                  <td className="py-1.5 pr-3 font-mono">{p.name}</td>
                  <td className="num py-1.5 pr-3 font-mono">{p.default}</td>
                  <td className="py-1.5 text-muted-foreground">{p.meaning}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Section>

      <Section title="Entry rule">
        <p className="text-sm leading-relaxed">{explainer.entry_rule}</p>
      </Section>

      <Section title="Exit rule">
        <p className="text-sm leading-relaxed">{explainer.exit_rule}</p>
      </Section>

      <Section title="Position sizing">
        <p className="text-sm leading-relaxed">{explainer.position_sizing}</p>
      </Section>

      <Section title="Rebalance cadence">
        <p className="text-sm leading-relaxed">{explainer.rebalance}</p>
      </Section>

      {explainer.notes.length > 0 && (
        <Section title="Notes & caveats" full>
          <ul className="space-y-2">
            {explainer.notes.map((n, i) => (
              <li
                key={i}
                className={cn(
                  "rounded-md p-2.5 text-sm leading-relaxed",
                  isWarningNote(n)
                    ? "border border-destructive/40 bg-destructive/5 text-destructive"
                    : "bg-surface text-muted-foreground",
                )}
              >
                {n}
              </li>
            ))}
          </ul>
        </Section>
      )}
    </div>
  );
}

function Section({
  title,
  children,
  full,
}: {
  title: string;
  children: React.ReactNode;
  full?: boolean;
}) {
  return (
    <div className={cn("rounded-xl border border-border bg-card p-4", full && "md:col-span-2")}>
      <p className="mb-2 text-xs uppercase tracking-widest text-muted-foreground">{title}</p>
      {children}
    </div>
  );
}

function ExampleChartSection({
  data,
  onSymbolChange,
}: {
  data: StrategyExplainResponse;
  onSymbolChange: (symbol: string) => void;
}) {
  if (data.trades_unavailable_reason) {
    return (
      <div className="rounded-xl border border-border bg-card p-5">
        <p className="text-xs uppercase tracking-widest text-muted-foreground">Example chart</p>
        <p className="mt-2 text-sm text-muted-foreground">
          No backtest-derived example is available for this strategy:{" "}
          {data.trades_unavailable_reason}
        </p>
      </div>
    );
  }

  const chosenSymbol = data.selected_symbol;
  const trades = data.trades;
  const markers: TradeMarker[] = trades.map((t) => ({
    time: t.date,
    side: t.side,
    price: t.price,
  }));

  return (
    <div className="space-y-3">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card p-4">
        <div>
          <p className="text-xs uppercase tracking-widest text-muted-foreground">
            Example: real backtest trades
          </p>
          <p className="mt-1 text-sm text-muted-foreground">
            Buy/sell points this strategy's own rules generated on {chosenSymbol || "—"}, replayed
            against real stored price history ({data.bars_available.toLocaleString("en-IN")} bars
            across the universe, {inr(data.capital)} starting capital).
          </p>
        </div>
        {data.symbols.length > 1 && (
          <select
            value={chosenSymbol}
            onChange={(e) => onSymbolChange(e.target.value)}
            className="rounded-md border border-border bg-surface px-2 py-1.5 text-sm"
          >
            {data.symbols.map((s) => (
              <option key={s.symbol} value={s.symbol}>
                {s.symbol} ({s.trade_count} trades)
              </option>
            ))}
          </select>
        )}
      </div>

      {chosenSymbol ? (
        <TradingChart symbol={chosenSymbol} markers={markers} />
      ) : (
        <div className="rounded-xl border border-border bg-card p-5 text-sm text-muted-foreground">
          This strategy's own rules generated no trades against the currently collected history --
          nothing to chart yet.
        </div>
      )}

      {trades.length > 0 && (
        <div className="overflow-x-auto rounded-xl border border-border bg-card">
          <table className="w-full text-xs">
            <thead className="text-muted-foreground">
              <tr>
                <th className="p-3 text-left">Date</th>
                <th className="p-3 text-left">Side</th>
                <th className="p-3 text-right">Qty</th>
                <th className="p-3 text-right">Price</th>
                <th className="p-3 text-right">P&amp;L</th>
                <th className="p-3 text-right">Hold days</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {trades.map((t: StrategyExampleTrade, i: number) => (
                <tr key={i}>
                  <td className="p-3">{dateOnly(t.date)}</td>
                  <td className={cn("p-3", t.side === "buy" ? "text-success" : "text-destructive")}>
                    {t.side.toUpperCase()}
                  </td>
                  <td className="num p-3 text-right">{t.qty.toFixed(2)}</td>
                  <td className="num p-3 text-right">{price(t.price)}</td>
                  <td
                    className={cn(
                      "num p-3 text-right",
                      t.side === "sell" ? (t.pnl >= 0 ? "text-success" : "text-destructive") : "",
                    )}
                  >
                    {t.side === "sell" ? inr(t.pnl, { sign: true }) : "—"}
                  </td>
                  <td className="num p-3 text-right">{t.side === "sell" ? t.hold_days : "—"}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {data.assumptions.length > 0 && (
        <div className="rounded-xl border border-border bg-card p-4">
          <p className="mb-2 text-xs uppercase tracking-widest text-muted-foreground">
            Backtest assumptions
          </p>
          <ul className="space-y-1 text-xs text-muted-foreground">
            {data.assumptions.map((a, i) => (
              <li key={i}>{a}</li>
            ))}
          </ul>
        </div>
      )}
    </div>
  );
}
