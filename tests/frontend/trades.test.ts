import { describe, it, expect } from "vitest";
import { strategyOf, todaysActivity } from "../../frontend/src/lib/trades";
import type { Trade, TradeExplanation } from "../../frontend/src/lib/api/types";

function trade(over: Partial<Trade> & { explanation?: TradeExplanation }): Trade {
  return {
    id: Math.random().toString(36).slice(2),
    user_id: "u1",
    order_id: null,
    automation_id: null,
    mode: "paper",
    symbol: "INFY",
    side: "buy",
    qty: 10,
    price: 1500,
    pnl: 0,
    explanation: {},
    executed_at: "2026-07-27T09:30:00Z",
    ...over,
  } as Trade;
}

describe("strategyOf", () => {
  it("names the strategy the engine stamped on the fill", () => {
    expect(strategyOf(trade({ explanation: { strategy: "Quick Rebound" } }))).toBe("Quick Rebound");
  });

  it("labels manually placed orders", () => {
    expect(strategyOf(trade({ explanation: { source: "manual" } }))).toBe("Manual");
  });

  it("reports an unattributable trade rather than folding it into Manual", () => {
    // A trade whose explanation names neither is a real anomaly worth
    // surfacing -- silently calling it "Manual" would misattribute it.
    expect(strategyOf(trade({ explanation: {} }))).toBe("Unattributed");
  });

  it("prefers the strategy name when both fields are somehow present", () => {
    expect(strategyOf(trade({ explanation: { strategy: "Magic Formula", source: "manual" } }))).toBe(
      "Magic Formula",
    );
  });
});

describe("todaysActivity", () => {
  const now = new Date("2026-07-27T18:00:00Z");

  it("counts only trades from the current local calendar day", () => {
    const result = todaysActivity(
      [
        trade({ executed_at: "2026-07-27T09:30:00Z" }),
        trade({ executed_at: "2026-07-27T14:15:00Z" }),
        trade({ executed_at: "2026-07-25T10:00:00Z" }), // two days earlier
      ],
      now,
    );
    expect(result.trades).toHaveLength(2);
  });

  it("splits buys and sells", () => {
    const result = todaysActivity(
      [
        trade({ side: "buy" }),
        trade({ side: "buy" }),
        trade({ side: "sell" }),
      ],
      now,
    );
    expect(result.buys).toBe(2);
    expect(result.sells).toBe(1);
  });

  it("groups by strategy so a high total can be attributed", () => {
    // The whole point of the breakdown: 5 trades looks like overtrading until
    // you can see it was three different strategies.
    const result = todaysActivity(
      [
        trade({ side: "buy", explanation: { strategy: "Quick Rebound" } }),
        trade({ side: "sell", explanation: { strategy: "Quick Rebound" } }),
        trade({ side: "buy", explanation: { strategy: "Quick Rebound" } }),
        trade({ side: "buy", explanation: { strategy: "Magic Formula" } }),
        trade({ side: "sell", explanation: { source: "manual" } }),
      ],
      now,
    );

    // Busiest source first.
    expect(result.byStrategy.map((r) => r.name)).toEqual([
      "Quick Rebound",
      "Magic Formula",
      "Manual",
    ]);
    expect(result.byStrategy[0]).toMatchObject({ buys: 2, sells: 1, total: 3 });
    expect(result.byStrategy[1]).toMatchObject({ buys: 1, sells: 0, total: 1 });
    expect(result.byStrategy[2]).toMatchObject({ buys: 0, sells: 1, total: 1 });

    // Per-strategy totals must reconcile with the headline count, or the
    // breakdown would quietly contradict the number above it.
    const summed = result.byStrategy.reduce((s, r) => s + r.total, 0);
    expect(summed).toBe(result.trades.length);
    expect(result.buys + result.sells).toBe(result.trades.length);
  });

  it("returns empty structures when nothing traded today", () => {
    const result = todaysActivity([trade({ executed_at: "2026-07-20T09:30:00Z" })], now);
    expect(result.trades).toHaveLength(0);
    expect(result.byStrategy).toEqual([]);
    expect(result.buys).toBe(0);
    expect(result.sells).toBe(0);
  });
});
