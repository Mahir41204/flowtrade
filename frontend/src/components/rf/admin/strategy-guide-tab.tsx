import { useMemo, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { strategiesApi, adminApi } from "@/lib/api/resources";
import { inr, price, dateOnly } from "@/lib/format";
import { ExampleTradeChart } from "@/components/rf/admin/example-trade-chart";
import { ApiError } from "@/lib/api/http";
import { cn } from "@/lib/utils";
import type { Strategy, StrategyExampleTrade, StrategyExplainer } from "@/lib/api/types";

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
 * strategy with two real, hand-picked backtest examples -- its own most
 * recent WINNING close and most recent LOSING close, each charted on the
 * actual traded symbol with entry/exit marked -- so the numbers above
 * aren't abstract.
 *
 * The explainer and the examples load independently and neither ever
 * triggers a backtest inline (see handlers.BacktestHandler.ExampleTrades'
 * own doc comment) -- the examples are pre-computed by the canonical
 * backtest sweep that already runs daily and refreshes the marketplace's
 * own stats, this just reads what it produced.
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
                className={cn(
                  "block w-full px-3 py-2.5 text-left text-sm",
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
        {!isLoading && selected && <StrategyGuideDetail key={selected.id} strategy={selected} />}
        {!isLoading && !selected && (
          <div className="rounded-xl border border-border bg-card p-8 text-center text-sm text-muted-foreground">
            No strategies found.
          </div>
        )}
      </div>
    </div>
  );
}

function StrategyGuideDetail({ strategy }: { strategy: Strategy }) {
  const { data, isLoading, error } = useQuery({
    queryKey: ["adm-strategy-explain", strategy.id],
    queryFn: () => adminApi.strategyExplain(strategy.id),
  });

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
          Loading…
        </div>
      )}

      {error && (
        <div className="rounded-xl border border-destructive/40 bg-destructive/5 p-4 text-sm text-destructive">
          {error instanceof ApiError ? error.message : "Failed to load this strategy's guide."}
        </div>
      )}

      {explainer && <RuleSections explainer={explainer} />}

      {data && (
        <ExampleTradesSection
          strategyId={strategy.id}
          winningTrade={data.winning_trade}
          losingTrade={data.losing_trade}
          unavailableReason={data.trades_unavailable_reason}
        />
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

function ExampleTradesSection({
  strategyId,
  winningTrade,
  losingTrade,
  unavailableReason,
}: {
  strategyId: string;
  winningTrade: StrategyExampleTrade | null;
  losingTrade: StrategyExampleTrade | null;
  unavailableReason: string;
}) {
  const queryClient = useQueryClient();
  const recompute = useMutation({
    mutationFn: () => adminApi.recomputeBacktests(),
  });

  if (!winningTrade && !losingTrade) {
    // "structurally unsupported" reasons are written in Go and start with
    // "backtest:" (see backtest.ErrNotBacktestable) -- the recompute button
    // would just fail the same way again, so it's only offered for the
    // "hasn't run yet" case.
    const structurallyUnsupported = unavailableReason.startsWith("backtest:");
    return (
      <div className="rounded-xl border border-border bg-card p-5">
        <p className="text-xs uppercase tracking-widest text-muted-foreground">Example trades</p>
        <p className="mt-2 text-sm text-muted-foreground">{unavailableReason}</p>
        {!structurallyUnsupported && (
          <button
            onClick={() => recompute.mutate()}
            disabled={recompute.isPending}
            className="mt-3 rounded-md bg-primary/15 px-3 py-1.5 text-xs font-medium text-primary hover:bg-primary/25 disabled:opacity-50"
          >
            {recompute.isPending ? "Starting sweep…" : "Run backtest sweep now"}
          </button>
        )}
        {recompute.isSuccess && (
          <p className="mt-2 text-xs text-muted-foreground">
            Sweep started in the background across every strategy -- it can take a while (one
            full-universe backtest per strategy). Reopen this strategy in a few minutes.
          </p>
        )}
      </div>
    );
  }

  return (
    <div className="grid gap-4 md:grid-cols-2">
      <ExampleTradeCard trade={winningTrade} kind="win" />
      <ExampleTradeCard trade={losingTrade} kind="loss" />
      <button
        onClick={() => {
          recompute.mutate(undefined, {
            onSuccess: () =>
              queryClient.invalidateQueries({ queryKey: ["adm-strategy-explain", strategyId] }),
          });
        }}
        disabled={recompute.isPending}
        className="text-left text-xs text-muted-foreground underline decoration-dotted hover:text-foreground disabled:opacity-50 md:col-span-2"
      >
        {recompute.isPending
          ? "Starting sweep…"
          : recompute.isSuccess
            ? "Sweep started -- examples refresh once it completes (can take a while)."
            : "Recompute every strategy's examples now"}
      </button>
    </div>
  );
}

function ExampleTradeCard({
  trade,
  kind,
}: {
  trade: StrategyExampleTrade | null;
  kind: "win" | "loss";
}) {
  const label = kind === "win" ? "Winning trade" : "Losing trade";
  if (!trade) {
    return (
      <div className="rounded-xl border border-border bg-card p-4">
        <p className="text-xs uppercase tracking-widest text-muted-foreground">{label}</p>
        <p className="mt-2 text-sm text-muted-foreground">
          No {kind === "win" ? "winning" : "losing"} close recorded yet in this strategy's backtest
          history.
        </p>
      </div>
    );
  }

  return (
    <div className="space-y-3 rounded-xl border border-border bg-card p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <p className="text-xs uppercase tracking-widest text-muted-foreground">
          {label} -- {trade.symbol}
        </p>
        <span
          className={cn(
            "rounded-full px-2 py-1 text-xs font-medium",
            kind === "win" ? "bg-success/10 text-success" : "bg-destructive/10 text-destructive",
          )}
        >
          {inr(trade.pnl, { sign: true })} ({trade.pnl_pct >= 0 ? "+" : ""}
          {trade.pnl_pct.toFixed(1)}%)
        </span>
      </div>

      <ExampleTradeChart
        symbol={trade.symbol}
        entryDate={trade.entry_date}
        entryPrice={trade.entry_price}
        exitDate={trade.exit_date}
        exitPrice={trade.exit_price}
        kind={kind}
      />

      <div className="grid grid-cols-2 gap-3 text-xs">
        <div>
          <p className="text-muted-foreground">Entry</p>
          <p className="font-mono">{dateOnly(trade.entry_date)}</p>
          <p className="num font-mono">{price(trade.entry_price)}</p>
        </div>
        <div>
          <p className="text-muted-foreground">Exit</p>
          <p className="font-mono">{dateOnly(trade.exit_date)}</p>
          <p className="num font-mono">{price(trade.exit_price)}</p>
        </div>
        <div>
          <p className="text-muted-foreground">Qty</p>
          <p className="num font-mono">{trade.qty.toFixed(2)}</p>
        </div>
        <div>
          <p className="text-muted-foreground">Hold period</p>
          <p className="font-mono">{trade.hold_days} days</p>
        </div>
      </div>
      <p className="text-xs text-muted-foreground">
        Dates are daily-bar closes from the real replayed history (see this strategy's own backtest
        assumptions) -- this harness has no intraday fill timestamp.
      </p>
    </div>
  );
}
