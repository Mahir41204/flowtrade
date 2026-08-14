import type { Trade } from "@/lib/api/types";
import { dateOnly } from "@/lib/format";

/**
 * Which strategy produced a trade.
 *
 * The engine stamps the strategy name into `Trade.explanation` at fill time
 * (see engine.go / live.go), rather than the row carrying a strategy_id — so
 * a trade keeps naming the strategy it was actually made under even if that
 * strategy is later renamed or its automation is deleted. Manual orders carry
 * `source: "manual"` and no strategy.
 *
 * "Unattributed" is a real state, not a placeholder: it means a trade row
 * exists whose explanation names neither, which is worth seeing rather than
 * silently folding into "Manual".
 */
export function strategyOf(t: Trade): string {
  if (t.explanation?.strategy) return t.explanation.strategy;
  if (t.explanation?.source === "manual") return "Manual";
  return "Unattributed";
}

export interface StrategyActivity {
  name: string;
  buys: number;
  sells: number;
  total: number;
}

export interface DailyActivity {
  trades: Trade[];
  buys: number;
  sells: number;
  byStrategy: StrategyActivity[];
}

/**
 * Today's executed trades, split by side and by originating strategy.
 *
 * The per-strategy split is the point: a total of 187 trades reads as
 * runaway trading until you can see it was 10 deployed strategies, one of
 * which accounted for most of it. Without the breakdown, "too many trades"
 * and "many strategies each trading a little" are indistinguishable.
 *
 * `now` is injectable so tests don't depend on the wall clock. Comparison is
 * on the IST calendar date (via dateOnly), not the viewer's own device
 * timezone -- a plain toDateString() compares in local time, so "today"
 * would silently shift for a user whose browser/OS clock isn't set to IST.
 */
export function todaysActivity(trades: Trade[], now: Date = new Date()): DailyActivity {
  const today = dateOnly(now);
  const todays = trades.filter((t) => dateOnly(t.executed_at) === today);

  const grouped = new Map<string, StrategyActivity>();
  for (const t of todays) {
    const name = strategyOf(t);
    const row = grouped.get(name) ?? { name, buys: 0, sells: 0, total: 0 };
    if (t.side === "buy") row.buys++;
    else row.sells++;
    row.total++;
    grouped.set(name, row);
  }

  return {
    trades: todays,
    buys: todays.filter((t) => t.side === "buy").length,
    sells: todays.filter((t) => t.side === "sell").length,
    // Busiest first — the strategy responsible for most of the volume is the
    // one worth looking at when the total seems high.
    byStrategy: [...grouped.values()].sort((a, b) => b.total - a.total),
  };
}
