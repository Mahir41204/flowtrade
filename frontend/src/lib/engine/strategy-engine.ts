/**
 * Rule interpreter. Same signature works for hand-authored and marketplace strategies.
 * Given a symbol + recent candles, returns a signal { action, reason, sizingHint }.
 */
import type { Candle } from "@/lib/providers/market/types";

export type Signal = {
  action: "buy" | "sell" | "hold";
  reason: string;
  triggeredRule: string;
  marketContext: { close: number; sma20: number; sma50: number; rsi14: number };
};

function sma(values: number[], period: number): number {
  if (values.length < period) return values[values.length - 1] ?? 0;
  let sum = 0;
  for (let i = values.length - period; i < values.length; i++) sum += values[i];
  return sum / period;
}

function rsi(closes: number[], period = 14): number {
  if (closes.length < period + 1) return 50;
  let gains = 0,
    losses = 0;
  for (let i = closes.length - period; i < closes.length; i++) {
    const d = closes[i] - closes[i - 1];
    if (d > 0) gains += d;
    else losses -= d;
  }
  const rs = losses === 0 ? 100 : gains / losses;
  return 100 - 100 / (1 + rs);
}

export function evaluateStrategy(
  strategyCategory: string,
  symbol: string,
  candles: Candle[],
): Signal {
  const closes = candles.map((c) => c.close);
  const close = closes[closes.length - 1];
  const s20 = sma(closes, 20);
  const s50 = sma(closes, 50);
  const r = rsi(closes, 14);
  const ctx = { close, sma20: s20, sma50: s50, rsi14: r };

  const cat = strategyCategory.toLowerCase();
  // Momentum / Swing / Growth: trend + pullback logic
  if (cat.includes("momentum") || cat.includes("growth")) {
    if (close > s20 && s20 > s50 && r > 55 && r < 75) {
      return {
        action: "buy",
        reason: `${symbol} above 20SMA (${s20.toFixed(1)}) with RSI ${r.toFixed(1)} — trend confirmed`,
        triggeredRule: "trend_pullback_entry",
        marketContext: ctx,
      };
    }
    if (close < s20 && r < 40) {
      return {
        action: "sell",
        reason: `${symbol} broke below 20SMA with weak RSI ${r.toFixed(1)} — exit`,
        triggeredRule: "trend_break_exit",
        marketContext: ctx,
      };
    }
  }
  if (cat.includes("swing")) {
    if (r < 30)
      return {
        action: "buy",
        reason: `${symbol} oversold at RSI ${r.toFixed(1)}`,
        triggeredRule: "rsi_oversold",
        marketContext: ctx,
      };
    if (r > 70)
      return {
        action: "sell",
        reason: `${symbol} overbought at RSI ${r.toFixed(1)}`,
        triggeredRule: "rsi_overbought",
        marketContext: ctx,
      };
  }
  if (cat.includes("income") || cat.includes("capital") || cat.includes("index")) {
    if (close < s50 * 0.97)
      return {
        action: "buy",
        reason: `${symbol} pulled back below 50SMA — accumulation zone`,
        triggeredRule: "pullback_accumulate",
        marketContext: ctx,
      };
  }
  if (cat.includes("sector") || cat.includes("ai")) {
    if (close > s20 && r > 50)
      return {
        action: "buy",
        reason: `${symbol} showing relative strength`,
        triggeredRule: "rel_strength",
        marketContext: ctx,
      };
    if (r < 40)
      return {
        action: "sell",
        reason: `${symbol} losing momentum`,
        triggeredRule: "rel_weakness",
        marketContext: ctx,
      };
  }
  return {
    action: "hold",
    reason: "No qualifying setup",
    triggeredRule: "no_setup",
    marketContext: ctx,
  };
}
