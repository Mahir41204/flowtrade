import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { BacktestRunWithWindows } from "@/lib/api/types";
import { Section, Empty } from "@/components/rf/primitives";
import { inr, pct, relTime, IST_TIME_ZONE } from "@/lib/format";
import { describeCustomRule, isCustomRuleConfig } from "@/lib/rule-format";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useFeatureFlag } from "@/lib/use-auth";
import { FLAG_COMMUNITY_STRATEGIES } from "@/lib/feature-flags";
import {
  ShieldCheck,
  Clock,
  Target,
  AlertTriangle,
  PlayCircle,
  Star,
  Flag,
  User,
} from "lucide-react";
import { toast } from "sonner";

/**
 * The full strategy-detail content -- stat tiles, walk-forward breakdown,
 * rule set, at-a-glance panel -- with no page chrome of its own, dropped
 * into the marketplace list's "Details" modal (marketplace/index.tsx).
 */
export function StrategyDetailBody({ strategyId }: { strategyId: string }) {
  const qc = useQueryClient();
  const [running, setRunning] = useState(false);
  const canSeeCommunity = useFeatureFlag(FLAG_COMMUNITY_STRATEGIES);

  const { data: strategy, isLoading } = useQuery({
    queryKey: ["strategy", strategyId],
    queryFn: () => strategiesApi.getById(strategyId),
  });
  const { data: history } = useQuery({
    queryKey: ["backtest-history", strategyId],
    queryFn: () => strategiesApi.backtestHistory(strategyId),
  });

  async function runBacktest() {
    setRunning(true);
    try {
      await strategiesApi.runBacktest(strategyId);
      qc.invalidateQueries({ queryKey: ["backtest-history", strategyId] });
      qc.invalidateQueries({ queryKey: ["strategy", strategyId] });
      qc.invalidateQueries({ queryKey: ["marketplace"] });
      toast.success("Backtest complete");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Backtest failed");
    } finally {
      setRunning(false);
    }
  }

  if (isLoading) return <div className="p-10 text-sm text-muted-foreground">Loading…</div>;
  if (!strategy)
    return <div className="p-10 text-sm text-muted-foreground">Strategy not found.</div>;

  const stats = strategy.stats;
  const rules = strategy.config.rules ?? [];
  // custom_rule_v1 strategies (the Phase 2 rule-based builder) store a real
  // entry/exit tree in config, not the legacy flat `rules` array -- render
  // it in plain English via the same formatter the builder's own preview
  // uses (lib/rule-format.ts), instead of the JSON.stringify dump below.
  const customRuleLines = isCustomRuleConfig(strategy.config)
    ? describeCustomRule(strategy.config)
    : null;
  // Every strategy is seeded with stats = {"backtest_status":"pending"} --
  // no cagr/sharpe/max_dd/win_rate keys at all -- so treat their absence as
  // "not backtested", not as real zeros (a 0.00 Sharpe reads as a verified
  // bad result, not as "nobody's checked yet").
  const backtested = stats.cagr !== undefined && stats.sharpe !== undefined;
  // A third state, distinct from "backtested" and "not backtested yet": the
  // daily-bar harness structurally cannot price this strategy, so a result
  // will never arrive however many times anyone clicks. Offering the same
  // "Run backtest now" button under copy promising results "once a backtest
  // exists" would be a small lie that only resolves into an error toast.
  const backtestNotApplicable = stats.backtest_status === "not_applicable";
  const latestRun = history?.[0];

  return (
    <div className="space-y-6">
      {canSeeCommunity && (
        <CommunitySection
          strategyId={strategyId}
          authorName={strategy.author_name}
          avgRating={strategy.avg_rating}
          ratingCount={strategy.rating_count}
          onRated={() => qc.invalidateQueries({ queryKey: ["strategy", strategyId] })}
        />
      )}
      {backtested ? (
        <div className="space-y-4">
          <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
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
          <BacktestDetail run={latestRun} onRerun={runBacktest} running={running} />
        </div>
      ) : backtestNotApplicable ? (
        <Section title="Backtest">
          <div className="space-y-4 p-5">
            <Empty
              title="Can't be backtested here"
              body={
                stats.backtest_note ??
                "This strategy makes decisions inside a trading session, and the backtester replays one daily bar at a time. Running it would produce a number that looks like a result but measures nothing."
              }
            />
            <p className="text-xs leading-relaxed text-muted-foreground">
              This is a limit of the backtester, not a verdict on the strategy -- measuring it
              properly needs an intraday replay, which doesn't exist yet. Paper-trade it instead:
              every decision it makes is journalled with its reasoning, the same as a backtested
              strategy.
            </p>
          </div>
        </Section>
      ) : (
        <Section title="Backtest">
          <div className="space-y-4 p-5">
            <Empty
              title="Not backtested yet"
              body="This strategy hasn't been run against historical data. CAGR, Sharpe, drawdown, and win rate will appear here once a backtest exists -- shown honestly as unavailable rather than as a fabricated result."
            />
            <Button onClick={runBacktest} disabled={running} size="sm">
              <PlayCircle className="mr-1.5 h-4 w-4" />
              {running ? "Running backtest…" : "Run backtest now"}
            </Button>
          </div>
        </Section>
      )}

      <div className="grid gap-6 lg:grid-cols-3">
        <Section title="How it works" className="lg:col-span-2">
          <div className="space-y-4 p-5 text-sm leading-relaxed text-muted-foreground">
            <p>{strategy.long_description || strategy.description}</p>
            <div>
              <p className="mb-2 text-xs uppercase tracking-widest text-foreground">Rule set</p>
              <ul className="space-y-1">
                {customRuleLines
                  ? customRuleLines.map((line, i) => (
                      <li key={i} className="flex items-start gap-2">
                        <div className="mt-1 h-1.5 w-1.5 shrink-0 rounded-full bg-primary" />
                        <span className="text-xs text-foreground/80">{line}</span>
                      </li>
                    ))
                  : rules.map((r, i) => (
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
                  {strategy.risk_level} · min capital {inr(Number(strategy.min_capital))}
                </p>
              </div>
            </div>
            <div className="flex items-start gap-3">
              <AlertTriangle className="mt-0.5 h-4 w-4 text-warning" />
              <div>
                <p className="font-medium">Watch outs</p>
                <p className="text-xs text-muted-foreground">
                  {backtested
                    ? "Past performance shown above is historical and not a guarantee of future results."
                    : "No backtest exists yet, so behavior across different market regimes hasn't been verified."}
                </p>
              </div>
            </div>
          </div>
        </Section>
      </div>
    </div>
  );
}

// BacktestDetail shows the walk-forward window breakdown and the run's own
// stated assumptions/caveats (see backend internal/backtest's package doc
// comment) -- the numbers in the stat tiles above are the full-period
// aggregate; this is where "does it hold up consistently, and what does
// this NOT model" live.
function BacktestDetail({
  run,
  onRerun,
  running,
}: {
  run: BacktestRunWithWindows | undefined;
  onRerun: () => void;
  running: boolean;
}) {
  if (!run) return null;
  const assumptions = Array.isArray(run.assumptions) ? run.assumptions : [];

  return (
    <Section
      title="Walk-forward breakdown"
      subtitle={`Last run ${relTime(run.created_at)} · ${run.bars_available.toLocaleString("en-IN")} bars of history used`}
    >
      <div className="space-y-4 p-5">
        {run.windows.length > 0 ? (
          <div className="overflow-x-auto">
            <table className="w-full text-sm">
              <thead className="text-xs uppercase text-muted-foreground">
                <tr>
                  <th className="p-2 text-left">Window</th>
                  <th className="p-2 text-right">CAGR</th>
                  <th className="p-2 text-right">Sharpe</th>
                  <th className="p-2 text-right">Max DD</th>
                  <th className="p-2 text-right">Win rate</th>
                  <th className="p-2 text-right">Trades</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {run.windows.map((w) => (
                  <tr key={w.id}>
                    <td className="p-2">
                      {new Date(w.window_start).toLocaleDateString("en-IN", {
                        timeZone: IST_TIME_ZONE,
                      })}{" "}
                      –{" "}
                      {new Date(w.window_end).toLocaleDateString("en-IN", {
                        timeZone: IST_TIME_ZONE,
                      })}
                    </td>
                    <td
                      className={`num p-2 text-right ${w.cagr_pct >= 0 ? "text-success" : "text-destructive"}`}
                    >
                      {pct(w.cagr_pct, 1)}
                    </td>
                    <td className="num p-2 text-right">{w.sharpe.toFixed(2)}</td>
                    <td className="num p-2 text-right text-destructive">
                      {pct(w.max_drawdown_pct, 1, false)}
                    </td>
                    <td className="num p-2 text-right">{pct(w.win_rate_pct, 1, false)}</td>
                    <td className="num p-2 text-right">{w.total_trades}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        ) : (
          <p className="text-xs text-muted-foreground">
            Not enough history to split into walk-forward windows -- only the full-period aggregate
            above is available.
          </p>
        )}

        {assumptions.length > 0 && (
          <div className="rounded-md border border-dashed border-border p-3">
            <p className="mb-1 text-xs font-medium text-muted-foreground">
              What this backtest does and doesn't model
            </p>
            <ul className="space-y-1 text-xs text-muted-foreground">
              {assumptions.map((a, i) => (
                <li key={i}>· {a}</li>
              ))}
            </ul>
          </div>
        )}

        <Button variant="outline" size="sm" onClick={onRerun} disabled={running}>
          <PlayCircle className="mr-1.5 h-3.5 w-3.5" />
          {running ? "Running…" : "Re-run backtest"}
        </Button>
      </div>
    </Section>
  );
}

// CommunitySection surfaces "who made this" (never a full legal name -- see
// handlers.authorDisplayName's own doc comment for why the backend already
// reduces it to "First L."), the aggregate star rating, a click-to-rate
// widget, and a report flow. Only rendered when FLAG_COMMUNITY_STRATEGIES is
// on (checked by the caller) -- the backend still enforces this
// independently on the rate/report endpoints (requirePhase2Gate), this is
// just what decides whether to offer the controls at all.
function CommunitySection({
  strategyId,
  authorName,
  avgRating,
  ratingCount,
  onRated,
}: {
  strategyId: string;
  authorName?: string | null;
  avgRating?: number | null;
  ratingCount?: number;
  onRated: () => void;
}) {
  const [rating, setRating] = useState(false);
  const [reporting, setReporting] = useState(false);
  const [reportOpen, setReportOpen] = useState(false);
  const [reportReason, setReportReason] = useState("");

  async function submitRating(stars: number) {
    setRating(true);
    try {
      await strategiesApi.rate(strategyId, stars);
      onRated();
      toast.success(`Rated ${stars} star${stars === 1 ? "" : "s"}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to submit rating");
    } finally {
      setRating(false);
    }
  }

  async function submitReport() {
    if (!reportReason.trim()) return;
    setReporting(true);
    try {
      await strategiesApi.report(strategyId, reportReason.trim());
      toast.success("Report submitted -- an admin will review it");
      setReportReason("");
      setReportOpen(false);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to submit report");
    } finally {
      setReporting(false);
    }
  }

  return (
    <Section title="Community">
      <div className="space-y-4 p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-4">
            {authorName && (
              <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
                <User className="h-3.5 w-3.5" />
                Created by {authorName}
              </div>
            )}
            <div className="flex items-center gap-1.5">
              {Array.from({ length: 5 }, (_, i) => i + 1).map((star) => (
                <button
                  key={star}
                  type="button"
                  aria-label={`Rate ${star} star${star === 1 ? "" : "s"}`}
                  disabled={rating}
                  onClick={() => submitRating(star)}
                  className="disabled:opacity-50"
                >
                  <Star
                    className={`h-4 w-4 ${
                      avgRating && star <= Math.round(avgRating)
                        ? "fill-warning text-warning"
                        : "text-muted-foreground"
                    }`}
                  />
                </button>
              ))}
              <span className="ml-1 text-xs text-muted-foreground">
                {avgRating ? `${avgRating.toFixed(1)} (${ratingCount ?? 0})` : "No ratings yet"}
              </span>
            </div>
          </div>
          <Button variant="ghost" size="sm" onClick={() => setReportOpen((v) => !v)}>
            <Flag className="mr-1.5 h-3.5 w-3.5" /> Report
          </Button>
        </div>
        {reportOpen && (
          <div className="space-y-2 rounded-md border border-dashed border-border p-3">
            <Textarea
              value={reportReason}
              onChange={(e) => setReportReason(e.target.value)}
              placeholder="What's wrong with this strategy? (spam, misleading claims, looks unsafe to deploy...)"
              rows={3}
            />
            <Button size="sm" onClick={submitReport} disabled={reporting || !reportReason.trim()}>
              {reporting ? "Submitting…" : "Submit report"}
            </Button>
          </div>
        )}
      </div>
    </Section>
  );
}
