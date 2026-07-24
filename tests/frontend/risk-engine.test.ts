import { describe, it, expect } from "vitest";
import { evaluateRisk, type RiskInput } from "../../frontend/src/lib/engine/risk-engine";

function baseInput(
  overrides: Partial<Omit<RiskInput, "risk">> & { risk?: Partial<RiskInput["risk"]> } = {},
): RiskInput {
  const { risk: riskOverrides, ...rest } = overrides;
  return {
    side: "buy",
    symbol: "RELIANCE",
    qty: 10,
    price: 2500,
    portfolioValue: 1_000_000,
    cash: 500_000,
    currentDailyPnlPct: 0,
    openPositionsCount: 2,
    risk: {
      max_daily_loss_pct: 3,
      max_position_pct: 10,
      max_open_positions: 5,
      kill_switch: false,
      ...riskOverrides,
    },
    ...rest,
  };
}

describe("evaluateRisk — kill switch", () => {
  it("rejects every order, buy or sell, when the kill switch is on", () => {
    const buy = evaluateRisk(baseInput({ risk: { kill_switch: true } }));
    expect(buy.approved).toBe(false);
    expect(buy.reason).toMatch(/kill switch/i);

    const sell = evaluateRisk(baseInput({ side: "sell", risk: { kill_switch: true } }));
    expect(sell.approved).toBe(false);
  });
});

describe("evaluateRisk — daily loss cap", () => {
  it("rejects buys once the daily loss cap is breached", () => {
    const result = evaluateRisk(baseInput({ currentDailyPnlPct: -3 }));
    expect(result.approved).toBe(false);
    expect(result.reason).toMatch(/daily loss cap/i);
  });

  it("allows a buy just inside the cap", () => {
    const result = evaluateRisk(baseInput({ currentDailyPnlPct: -2.99 }));
    expect(result.approved).toBe(true);
  });

  it("blocks sells too once the daily loss cap is breached", () => {
    // This documents current behavior: the loss-cap check runs before the
    // buy/sell branch, so it also blocks exits. Worth flagging as a product
    // question (should a trader be able to close a losing position after
    // the kill switch trips on daily loss?) -- see docs/SECURITY.md.
    const result = evaluateRisk(baseInput({ side: "sell", currentDailyPnlPct: -5 }));
    expect(result.approved).toBe(false);
  });
});

describe("evaluateRisk — max open positions", () => {
  it("rejects a new buy once the open-position cap is reached", () => {
    const result = evaluateRisk(baseInput({ openPositionsCount: 5 }));
    expect(result.approved).toBe(false);
    expect(result.reason).toMatch(/max 5 open positions/i);
  });

  it("allows a buy just under the cap", () => {
    const result = evaluateRisk(baseInput({ openPositionsCount: 4 }));
    expect(result.approved).toBe(true);
  });
});

describe("evaluateRisk — position sizing cap", () => {
  it("trims quantity down to the max-position-pct cap", () => {
    // portfolioValue 1,000,000 * 10% = 100,000 cap. At price 2500, that's 40 shares max.
    const result = evaluateRisk(baseInput({ qty: 100 }));
    expect(result.approved).toBe(true);
    expect(result.suggestedQty).toBe(40);
    expect(result.sizingReason).toMatch(/trimmed/i);
  });

  it("does not trim when the requested notional is already within the cap", () => {
    const result = evaluateRisk(baseInput({ qty: 10 }));
    expect(result.suggestedQty).toBe(10);
    expect(result.sizingReason).not.toMatch(/trimmed/i);
  });

  it("never suggests fewer than 1 share purely from the position cap (cash allowing)", () => {
    const result = evaluateRisk(
      baseInput({ qty: 1000, price: 500_000, portfolioValue: 1_000_000, cash: 10_000_000 }),
    );
    // cap = 100,000; floor(100000/500000) = 0 -> clamped to 1 by Math.max(1, ...)
    expect(result.suggestedQty).toBeGreaterThanOrEqual(1);
  });
});

describe("evaluateRisk — cash cap", () => {
  it("trims quantity to what available cash can actually buy", () => {
    const result = evaluateRisk(
      baseInput({ qty: 10, price: 2500, cash: 6000, portfolioValue: 10_000_000 }),
    );
    // position cap wouldn't bind here (10% of 10M = 1M), but cash of 6000
    // only buys floor(6000/2500) = 2 shares.
    expect(result.suggestedQty).toBe(2);
    expect(result.sizingReason).toMatch(/cash/i);
  });

  it("rejects with 'Insufficient cash' when cash can't cover even one share", () => {
    const result = evaluateRisk(
      baseInput({ qty: 10, price: 2500, cash: 100, portfolioValue: 10_000_000 }),
    );
    expect(result.approved).toBe(false);
    expect(result.reason).toBe("Insufficient cash");
    expect(result.suggestedQty).toBe(0);
  });
});

describe("evaluateRisk — sells", () => {
  it("always approves a sell (position exit) at the full requested quantity", () => {
    const result = evaluateRisk(baseInput({ side: "sell", qty: 25 }));
    expect(result.approved).toBe(true);
    expect(result.suggestedQty).toBe(25);
    expect(result.reason).toMatch(/sell approved/i);
  });

  it("does not apply the position-size or cash caps to sells", () => {
    const result = evaluateRisk(
      baseInput({ side: "sell", qty: 10_000, price: 2500, cash: 0, portfolioValue: 1000 }),
    );
    expect(result.approved).toBe(true);
    expect(result.suggestedQty).toBe(10_000);
  });
});
