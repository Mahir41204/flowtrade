export interface RiskInput {
  side: "buy" | "sell";
  symbol: string;
  qty: number;
  price: number;
  portfolioValue: number;
  cash: number;
  currentDailyPnlPct: number;
  openPositionsCount: number;
  risk: {
    max_daily_loss_pct: number;
    max_position_pct: number;
    max_open_positions: number;
    kill_switch: boolean;
  };
}

export interface RiskDecision {
  approved: boolean;
  reason: string;
  sizingReason: string;
  suggestedQty: number;
}

export function evaluateRisk(input: RiskInput): RiskDecision {
  const { risk } = input;
  if (risk.kill_switch) {
    return { approved: false, reason: "Kill switch active", sizingReason: "n/a", suggestedQty: 0 };
  }
  if (input.currentDailyPnlPct <= -risk.max_daily_loss_pct) {
    return {
      approved: false,
      reason: `Daily loss cap ${risk.max_daily_loss_pct}% breached`,
      sizingReason: "n/a",
      suggestedQty: 0,
    };
  }
  if (input.side === "buy") {
    if (input.openPositionsCount >= risk.max_open_positions) {
      return {
        approved: false,
        reason: `Max ${risk.max_open_positions} open positions reached`,
        sizingReason: "n/a",
        suggestedQty: 0,
      };
    }
    const notional = input.qty * input.price;
    const cap = input.portfolioValue * (risk.max_position_pct / 100);
    let qty = input.qty;
    let sizingReason = `Requested ${input.qty} × ₹${input.price.toFixed(2)} = ${((notional / input.portfolioValue) * 100).toFixed(1)}% of portfolio`;
    if (notional > cap) {
      qty = Math.max(1, Math.floor(cap / input.price));
      sizingReason = `Trimmed to ${qty} to respect ${risk.max_position_pct}% single-position cap`;
    }
    if (qty * input.price > input.cash) {
      qty = Math.max(0, Math.floor(input.cash / input.price));
      sizingReason = `Trimmed to ${qty} due to available cash`;
    }
    if (qty <= 0)
      return { approved: false, reason: "Insufficient cash", sizingReason, suggestedQty: 0 };
    return { approved: true, reason: "Passed risk checks", sizingReason, suggestedQty: qty };
  }
  return {
    approved: true,
    reason: "Sell approved",
    sizingReason: `Closing ${input.qty} units`,
    suggestedQty: input.qty,
  };
}
