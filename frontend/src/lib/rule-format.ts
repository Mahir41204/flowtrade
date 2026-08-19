/**
 * Shared plain-English formatter for a custom_rule_v1 strategy's rule tree
 * (backend: engine.CustomRuleDefinition, internal/engine/custom_rule.go).
 * Used by both the builder's live preview (marketplace/build.tsx) and the
 * marketplace detail view's "Rule set" section (components/rf/strategy-detail.tsx)
 * so the two never drift into describing the same tree two different ways.
 */

export type RuleIndicator =
  | "PRICE"
  | "CONST"
  | "SMA"
  | "EMA"
  | "RSI"
  | "ATR"
  | "MACD_LINE"
  | "MACD_SIGNAL"
  | "BB_UPPER"
  | "BB_MIDDLE"
  | "BB_LOWER"
  | "VOLUME_SMA"
  | "VOLUME_RATIO"
  | "DONCHIAN_HIGH"
  | "DONCHIAN_LOW"
  | "ADX";

export type RuleComparator = "<" | "<=" | ">" | ">=" | "==" | "crossed_above" | "crossed_below";

export interface RuleExpr {
  indicator: RuleIndicator;
  period?: number;
  period2?: number;
  period3?: number;
  multiplier?: number;
  value?: number;
}

export interface RuleCondition {
  left: RuleExpr;
  comparator: RuleComparator;
  right: RuleExpr;
}

export interface RuleGroup {
  operator?: "AND" | "OR";
  conditions: RuleCondition[];
}

export interface CustomRuleDefinition {
  entry: RuleGroup;
  exit: RuleGroup;
  maxPositions?: number;
  positionSizePct?: number;
  stopLossType?: "" | "atr" | "percent";
  stopLossAtrMultiple?: number;
  stopLossPct?: number;
}

const INDICATOR_LABELS: Record<RuleIndicator, string> = {
  PRICE: "price",
  CONST: "",
  SMA: "SMA",
  EMA: "EMA",
  RSI: "RSI",
  ATR: "ATR",
  MACD_LINE: "MACD line",
  MACD_SIGNAL: "MACD signal",
  BB_UPPER: "upper Bollinger band",
  BB_MIDDLE: "middle Bollinger band",
  BB_LOWER: "lower Bollinger band",
  VOLUME_SMA: "average volume",
  VOLUME_RATIO: "volume vs. average",
  DONCHIAN_HIGH: "highest high",
  DONCHIAN_LOW: "lowest low",
  ADX: "ADX",
};

const COMPARATOR_LABELS: Record<RuleComparator, string> = {
  "<": "is below",
  "<=": "is at or below",
  ">": "is above",
  ">=": "is at or above",
  "==": "equals",
  crossed_above: "crosses above",
  crossed_below: "crosses below",
};

export function describeExpr(e: RuleExpr | undefined): string {
  if (!e) return "";
  if (e.indicator === "CONST") return String(e.value ?? 0);
  if (e.indicator === "PRICE") return "price";
  if (e.indicator === "MACD_LINE" || e.indicator === "MACD_SIGNAL") {
    return `${INDICATOR_LABELS[e.indicator]}(${e.period ?? 12},${e.period2 ?? 26},${e.period3 ?? 9})`;
  }
  return `${INDICATOR_LABELS[e.indicator]}(${e.period ?? 14})`;
}

export function describeCondition(c: RuleCondition | undefined): string {
  if (!c) return "";
  return `${describeExpr(c.left)} ${COMPARATOR_LABELS[c.comparator] ?? c.comparator} ${describeExpr(c.right)}`;
}

export function describeGroup(g: RuleGroup | undefined): string {
  if (!g || !g.conditions || g.conditions.length === 0) return "";
  const joiner = g.operator === "OR" ? " OR " : " AND ";
  return g.conditions.map(describeCondition).join(joiner);
}

/** One line per clause -- entry, exit, stop-loss, position cap -- skipping whichever aren't set. */
export function describeCustomRule(def: CustomRuleDefinition | undefined): string[] {
  if (!def) return [];
  const lines: string[] = [];
  const entry = describeGroup(def.entry);
  if (entry) lines.push(`Buy when ${entry}.`);
  const exit = describeGroup(def.exit);
  if (exit) lines.push(`Sell when ${exit}.`);
  if (def.stopLossType === "atr") {
    lines.push(`Stop-loss: ${def.stopLossAtrMultiple ?? 2}x ATR below entry.`);
  } else if (def.stopLossType === "percent") {
    lines.push(`Stop-loss: ${def.stopLossPct ?? 5}% below entry.`);
  }
  if (def.maxPositions) {
    lines.push(
      `Holds up to ${def.maxPositions} position${def.maxPositions === 1 ? "" : "s"} at a time.`,
    );
  }
  return lines;
}

/** True if `config` looks like a CustomRuleDefinition (has an entry/exit shape) -- used to decide whether strategy-detail.tsx should render the plain-English form instead of the legacy raw rules list. */
export function isCustomRuleConfig(config: unknown): config is CustomRuleDefinition {
  if (!config || typeof config !== "object") return false;
  const c = config as Record<string, unknown>;
  return (
    typeof c.entry === "object" &&
    c.entry !== null &&
    Array.isArray((c.entry as RuleGroup).conditions)
  );
}
