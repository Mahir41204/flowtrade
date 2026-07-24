import { describe, it, expect } from "vitest";
import { evaluateStrategy } from "../../frontend/src/lib/engine/strategy-engine";
import type { Candle } from "../../frontend/src/lib/providers/market/types";

/** Build candles from a closing-price sequence; only `close` drives the logic under test. */
function candles(closes: number[]): Candle[] {
  return closes.map((close, i) => ({
    ts: Date.UTC(2026, 0, 1) + i * 86_400_000,
    open: close,
    high: close,
    low: close,
    close,
    volume: 1000,
  }));
}

/**
 * Calibrated against the actual sma()/rsi() implementation: a clean 40-day
 * uptrend (so sma50 sits well below price) followed by a 15-day tail that
 * keeps drifting up overall but has enough down-days mixed in to pull RSI
 * out of overbought territory and into the 55-75 buy band.
 */
function momentumUptrend(): number[] {
  const closes: number[] = [];
  let v = 100;
  for (let i = 0; i < 40; i++) {
    v += 1.5;
    closes.push(v);
  }
  for (let i = 0; i < 15; i++) {
    v += i % 3 === 0 ? -3 : 2;
    closes.push(v);
  }
  return closes;
}

describe("evaluateStrategy — hold / insufficient setup", () => {
  it("holds when no category-specific condition is met", () => {
    const flat = candles(Array(60).fill(100));
    const signal = evaluateStrategy("unknown-category", "TEST", flat);
    expect(signal.action).toBe("hold");
    expect(signal.triggeredRule).toBe("no_setup");
  });
});

describe("evaluateStrategy — momentum / growth", () => {
  it("buys on a confirmed uptrend with RSI in the 55-75 band", () => {
    const signal = evaluateStrategy("momentum", "TEST", candles(momentumUptrend()));
    expect(signal.marketContext.rsi14).toBeGreaterThan(55);
    expect(signal.marketContext.rsi14).toBeLessThan(75);
    expect(signal.action).toBe("buy");
    expect(signal.triggeredRule).toBe("trend_pullback_entry");
  });

  it("sells when price breaks below the 20SMA with weak RSI", () => {
    const down = Array.from({ length: 55 }, (_, i) => 200 - i * 1.5);
    const signal = evaluateStrategy("growth", "TEST", candles(down));
    expect(signal.action).toBe("sell");
    expect(signal.triggeredRule).toBe("trend_break_exit");
  });
});

describe("evaluateStrategy — swing", () => {
  it("buys when RSI signals oversold (< 30)", () => {
    // Sharp, sustained decline pins RSI near 0.
    const down = Array.from({ length: 20 }, (_, i) => 200 - i * 5);
    const signal = evaluateStrategy("swing-trading", "TEST", candles(down));
    expect(signal.action).toBe("buy");
    expect(signal.triggeredRule).toBe("rsi_oversold");
  });

  it("sells when RSI signals overbought (> 70)", () => {
    const up = Array.from({ length: 20 }, (_, i) => 100 + i * 5);
    const signal = evaluateStrategy("swing-trading", "TEST", candles(up));
    expect(signal.action).toBe("sell");
    expect(signal.triggeredRule).toBe("rsi_overbought");
  });
});

describe("evaluateStrategy — income / capital preservation / index", () => {
  it("buys the dip when price is more than 3% below the 50SMA", () => {
    const flatThenDrop = [...Array(50).fill(100), 90, 89];
    const signal = evaluateStrategy("income", "TEST", candles(flatThenDrop));
    expect(signal.action).toBe("buy");
    expect(signal.triggeredRule).toBe("pullback_accumulate");
  });

  it("holds when price is within 3% of the 50SMA", () => {
    const flat = Array(52).fill(100);
    const signal = evaluateStrategy("capital-preservation", "TEST", candles(flat));
    expect(signal.action).toBe("hold");
  });
});

describe("evaluateStrategy — sector / AI themes", () => {
  it("buys on relative strength (price above 20SMA with RSI > 50)", () => {
    const up = Array.from({ length: 25 }, (_, i) => 100 + i * 2);
    const signal = evaluateStrategy("ai-sector", "TEST", candles(up));
    expect(signal.action).toBe("buy");
    expect(signal.triggeredRule).toBe("rel_strength");
  });

  it("sells on relative weakness (RSI < 40)", () => {
    const down = Array.from({ length: 25 }, (_, i) => 200 - i * 5);
    const signal = evaluateStrategy("sector-rotation", "TEST", candles(down));
    expect(signal.action).toBe("sell");
    expect(signal.triggeredRule).toBe("rel_weakness");
  });
});

describe("evaluateStrategy — category matching is case-insensitive", () => {
  it("matches 'Momentum' the same as 'momentum'", () => {
    const signal = evaluateStrategy("MOMENTUM Alpha", "TEST", candles(momentumUptrend()));
    expect(signal.action).toBe("buy");
  });
});

describe("evaluateStrategy — edge cases", () => {
  it("does not throw on a single candle (insufficient history for SMA/RSI)", () => {
    expect(() => evaluateStrategy("momentum", "TEST", candles([100]))).not.toThrow();
  });

  it("does not throw on an empty candle array", () => {
    expect(() => evaluateStrategy("momentum", "TEST", [])).not.toThrow();
  });
});
