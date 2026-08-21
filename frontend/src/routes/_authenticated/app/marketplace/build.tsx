import { createFileRoute, useNavigate, Link } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useFeatureFlag } from "@/lib/use-auth";
import { FLAG_CUSTOM_STRATEGY_BUILDER } from "@/lib/feature-flags";
import {
  describeCustomRule,
  type CustomRuleDefinition,
  type RuleCondition,
  type RuleExpr,
  type RuleGroup,
  type RuleIndicator,
  type RuleComparator,
} from "@/lib/rule-format";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { ArrowRight, Plus, X } from "lucide-react";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/marketplace/build")({
  component: BuildStrategy,
});

type ParamKind = "none" | "const" | "period" | "period_mult" | "macd";

const INDICATOR_PARAMS: Record<RuleIndicator, ParamKind> = {
  PRICE: "none",
  CONST: "const",
  SMA: "period",
  EMA: "period",
  RSI: "period",
  ATR: "period",
  MACD_LINE: "macd",
  MACD_SIGNAL: "macd",
  BB_UPPER: "period_mult",
  BB_MIDDLE: "period_mult",
  BB_LOWER: "period_mult",
  VOLUME_SMA: "period",
  VOLUME_RATIO: "period",
  DONCHIAN_HIGH: "period",
  DONCHIAN_LOW: "period",
  ADX: "period",
};

const INDICATOR_OPTIONS: { value: RuleIndicator; label: string }[] = [
  { value: "PRICE", label: "Price" },
  { value: "SMA", label: "SMA" },
  { value: "EMA", label: "EMA" },
  { value: "RSI", label: "RSI" },
  { value: "ATR", label: "ATR" },
  { value: "MACD_LINE", label: "MACD line" },
  { value: "MACD_SIGNAL", label: "MACD signal" },
  { value: "BB_UPPER", label: "Bollinger upper band" },
  { value: "BB_MIDDLE", label: "Bollinger middle band" },
  { value: "BB_LOWER", label: "Bollinger lower band" },
  { value: "VOLUME_SMA", label: "Average volume" },
  { value: "VOLUME_RATIO", label: "Volume vs. average" },
  { value: "DONCHIAN_HIGH", label: "Highest high" },
  { value: "DONCHIAN_LOW", label: "Lowest low" },
  { value: "ADX", label: "ADX (trend strength)" },
  { value: "CONST", label: "Fixed number" },
];

const COMPARATOR_OPTIONS: { value: RuleComparator; label: string }[] = [
  { value: "<", label: "is below" },
  { value: "<=", label: "is at or below" },
  { value: ">", label: "is above" },
  { value: ">=", label: "is at or above" },
  { value: "==", label: "equals" },
  { value: "crossed_above", label: "crosses above" },
  { value: "crossed_below", label: "crosses below" },
];

function defaultExprFor(indicator: RuleIndicator): RuleExpr {
  switch (indicator) {
    case "CONST":
      return { indicator, value: 0 };
    case "PRICE":
      return { indicator };
    case "MACD_LINE":
    case "MACD_SIGNAL":
      return { indicator, period: 12, period2: 26, period3: 9 };
    case "BB_UPPER":
    case "BB_MIDDLE":
    case "BB_LOWER":
      return { indicator, period: 20, multiplier: 2 };
    default:
      return { indicator, period: 14 };
  }
}

function defaultCondition(comparator: RuleComparator = "<", threshold = 30): RuleCondition {
  return {
    left: { indicator: "RSI", period: 14 },
    comparator,
    right: { indicator: "CONST", value: threshold },
  };
}

const selectClass =
  "rounded-md border border-input bg-surface px-2 py-1.5 text-xs focus:outline-none focus:ring-1 focus:ring-ring";
const numClass = "h-8 w-16 text-xs";

function ExprEditor({ expr, onChange }: { expr: RuleExpr; onChange: (e: RuleExpr) => void }) {
  const kind = INDICATOR_PARAMS[expr.indicator];
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <select
        value={expr.indicator}
        onChange={(e) => onChange(defaultExprFor(e.target.value as RuleIndicator))}
        className={selectClass}
      >
        {INDICATOR_OPTIONS.map((opt) => (
          <option key={opt.value} value={opt.value}>
            {opt.label}
          </option>
        ))}
      </select>
      {kind === "const" && (
        <Input
          type="number"
          value={expr.value ?? 0}
          onChange={(e) => onChange({ ...expr, value: Number(e.target.value) })}
          className={numClass}
          aria-label="value"
        />
      )}
      {(kind === "period" || kind === "period_mult") && (
        <Input
          type="number"
          min={2}
          max={250}
          value={expr.period ?? 14}
          onChange={(e) => onChange({ ...expr, period: Number(e.target.value) })}
          className={numClass}
          aria-label="period"
          title="lookback period (days)"
        />
      )}
      {kind === "period_mult" && (
        <Input
          type="number"
          step="0.1"
          min={0.5}
          max={5}
          value={expr.multiplier ?? 2}
          onChange={(e) => onChange({ ...expr, multiplier: Number(e.target.value) })}
          className={numClass}
          aria-label="std dev multiplier"
          title="standard deviation multiplier"
        />
      )}
      {kind === "macd" && (
        <>
          <Input
            type="number"
            value={expr.period ?? 12}
            onChange={(e) => onChange({ ...expr, period: Number(e.target.value) })}
            className={numClass}
            aria-label="fast period"
            title="fast EMA period"
          />
          <Input
            type="number"
            value={expr.period2 ?? 26}
            onChange={(e) => onChange({ ...expr, period2: Number(e.target.value) })}
            className={numClass}
            aria-label="slow period"
            title="slow EMA period"
          />
          <Input
            type="number"
            value={expr.period3 ?? 9}
            onChange={(e) => onChange({ ...expr, period3: Number(e.target.value) })}
            className={numClass}
            aria-label="signal period"
            title="signal EMA period"
          />
        </>
      )}
    </div>
  );
}

function ConditionRow({
  cond,
  onChange,
  onRemove,
}: {
  cond: RuleCondition;
  onChange: (c: RuleCondition) => void;
  onRemove: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center gap-2 rounded-md border border-border p-2.5">
      <ExprEditor expr={cond.left} onChange={(left) => onChange({ ...cond, left })} />
      <select
        value={cond.comparator}
        onChange={(e) => onChange({ ...cond, comparator: e.target.value as RuleComparator })}
        className={selectClass}
      >
        {COMPARATOR_OPTIONS.map((c) => (
          <option key={c.value} value={c.value}>
            {c.label}
          </option>
        ))}
      </select>
      <ExprEditor expr={cond.right} onChange={(right) => onChange({ ...cond, right })} />
      <Button
        variant="ghost"
        size="sm"
        onClick={onRemove}
        className="ml-auto h-7 px-2 text-xs text-muted-foreground hover:text-destructive"
        aria-label="Remove condition"
      >
        <X className="h-3.5 w-3.5" />
      </Button>
    </div>
  );
}

function RuleGroupEditor({
  title,
  hint,
  group,
  onChange,
  defaultNew,
}: {
  title: string;
  hint: string;
  group: RuleGroup;
  onChange: (g: RuleGroup) => void;
  defaultNew: () => RuleCondition;
}) {
  function addCondition() {
    onChange({ ...group, conditions: [...group.conditions, defaultNew()] });
  }
  function updateCondition(i: number, cond: RuleCondition) {
    const next = [...group.conditions];
    next[i] = cond;
    onChange({ ...group, conditions: next });
  }
  function removeCondition(i: number) {
    onChange({ ...group, conditions: group.conditions.filter((_, idx) => idx !== i) });
  }
  return (
    <Section title={title} subtitle={hint}>
      <div className="space-y-2.5 p-4">
        {group.conditions.length > 1 && (
          <div className="flex items-center gap-2 text-xs">
            <span className="text-muted-foreground">Combine with</span>
            <div className="flex overflow-hidden rounded-md border border-border">
              {(["AND", "OR"] as const).map((op) => (
                <button
                  key={op}
                  onClick={() => onChange({ ...group, operator: op })}
                  className={cn(
                    "px-2.5 py-1 transition-colors",
                    (group.operator ?? "AND") === op
                      ? "bg-primary text-primary-foreground"
                      : "bg-surface hover:bg-surface-2",
                  )}
                >
                  {op}
                </button>
              ))}
            </div>
          </div>
        )}
        {group.conditions.map((cond, i) => (
          <ConditionRow
            key={i}
            cond={cond}
            onChange={(c) => updateCondition(i, c)}
            onRemove={() => removeCondition(i)}
          />
        ))}
        {group.conditions.length === 0 && (
          <p className="text-xs text-muted-foreground">No conditions yet.</p>
        )}
        <Button variant="outline" size="sm" onClick={addCondition}>
          <Plus className="mr-1 h-3.5 w-3.5" /> Add condition
        </Button>
      </div>
    </Section>
  );
}

function BuildStrategy() {
  const navigate = useNavigate();
  const canBuild = useFeatureFlag(FLAG_CUSTOM_STRATEGY_BUILDER);

  const [entry, setEntry] = useState<RuleGroup>({
    operator: "AND",
    conditions: [defaultCondition("<", 30)],
  });
  const [exit, setExit] = useState<RuleGroup>({
    operator: "AND",
    conditions: [defaultCondition(">", 70)],
  });
  const [maxPositions, setMaxPositions] = useState("10");
  const [stopLossType, setStopLossType] = useState<"" | "atr" | "percent">("percent");
  const [stopLossValue, setStopLossValue] = useState("5");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [isPublic, setIsPublic] = useState(false);
  const [creating, setCreating] = useState(false);

  const definition: CustomRuleDefinition = useMemo(() => {
    const maxPos = Math.max(1, Math.min(50, Number(maxPositions) || 10));
    const stopVal = Number(stopLossValue) || 0;
    return {
      entry,
      exit,
      maxPositions: maxPos,
      stopLossType: stopLossType || undefined,
      stopLossAtrMultiple: stopLossType === "atr" ? stopVal : undefined,
      stopLossPct: stopLossType === "percent" ? stopVal : undefined,
    };
  }, [entry, exit, maxPositions, stopLossType, stopLossValue]);

  const previewLines = useMemo(() => describeCustomRule(definition), [definition]);

  async function create() {
    if (!name.trim()) {
      toast.error("Give this strategy a name");
      return;
    }
    if (entry.conditions.length === 0) {
      toast.error("Add at least one entry condition");
      return;
    }
    if (exit.conditions.length === 0 && !stopLossType) {
      toast.error("Add at least one exit condition or a stop-loss");
      return;
    }
    setCreating(true);
    try {
      const strat = await strategiesApi.createCustom({
        name: name.trim(),
        description: description.trim() || undefined,
        rules: definition,
        is_public: isPublic,
      });
      toast.success(`${strat.name} created`);
      navigate({ to: "/app/deploy/$id", params: { id: strat.id } });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to create strategy");
    } finally {
      setCreating(false);
    }
  }

  if (!canBuild) {
    return (
      <div className="mx-auto max-w-md p-10 text-center">
        <p className="text-lg font-medium">Not open yet</p>
        <p className="mt-2 text-sm text-muted-foreground">
          The strategy builder is still being tested internally and isn't available to all users
          yet.
        </p>
        <div className="mt-6 flex justify-center gap-2">
          <Link to="/app/marketplace">
            <Button variant="outline">Back to marketplace</Button>
          </Link>
        </div>
      </div>
    );
  }

  return (
    <>
      <PageHeader
        title="Build a strategy"
        subtitle="Compose entry/exit rules from real indicators -- no code, runs through the same risk engine and broker path as every marketplace strategy."
        actions={
          <Link to="/app/marketplace">
            <Button variant="outline" size="sm">
              Back
            </Button>
          </Link>
        }
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4 lg:col-span-2">
            <RuleGroupEditor
              title="Entry rules"
              hint="Buy when these conditions are true"
              group={entry}
              onChange={setEntry}
              defaultNew={() => defaultCondition("<", 30)}
            />
            <RuleGroupEditor
              title="Exit rules"
              hint="Sell an open position when these conditions are true (optional if a stop-loss is set below)"
              group={exit}
              onChange={setExit}
              defaultNew={() => defaultCondition(">", 70)}
            />
            <Section title="Position sizing & stop-loss">
              <div className="grid gap-4 p-4 sm:grid-cols-3">
                <div>
                  <Label>Max positions held at once</Label>
                  <Input
                    type="number"
                    min={1}
                    max={50}
                    value={maxPositions}
                    onChange={(e) => setMaxPositions(e.target.value)}
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Stop-loss type</Label>
                  <select
                    value={stopLossType}
                    onChange={(e) => setStopLossType(e.target.value as "" | "atr" | "percent")}
                    className="mt-1.5 w-full rounded-md border border-input bg-surface px-3 py-2 text-sm"
                  >
                    <option value="percent">Percent below entry</option>
                    <option value="atr">ATR multiple</option>
                    <option value="">None (exit rules only)</option>
                  </select>
                </div>
                {stopLossType && (
                  <div>
                    <Label>{stopLossType === "atr" ? "ATR multiple" : "Stop-loss %"}</Label>
                    <Input
                      type="number"
                      step={stopLossType === "atr" ? "0.1" : "1"}
                      value={stopLossValue}
                      onChange={(e) => setStopLossValue(e.target.value)}
                      className="mt-1.5"
                    />
                  </div>
                )}
              </div>
            </Section>
          </div>

          <div className="space-y-4">
            <Section title="Details">
              <div className="space-y-4 p-4">
                <div>
                  <Label>Name</Label>
                  <Input
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                    placeholder="e.g. RSI Dip Buyer"
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Description (optional)</Label>
                  <Input
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder="What this strategy is trying to do"
                    className="mt-1.5"
                  />
                </div>
                <label className="flex items-start gap-2 text-sm">
                  <input
                    type="checkbox"
                    checked={isPublic}
                    onChange={(e) => setIsPublic(e.target.checked)}
                    className="mt-0.5"
                  />
                  Share to the marketplace (otherwise it's private to you)
                </label>
              </div>
            </Section>

            <div className="rounded-xl border border-border bg-card p-5 text-sm">
              <p className="text-xs uppercase tracking-widest text-muted-foreground">Preview</p>
              {previewLines.length > 0 ? (
                <ul className="mt-3 space-y-1.5 text-xs leading-relaxed text-foreground/80">
                  {previewLines.map((line, i) => (
                    <li key={i}>{line}</li>
                  ))}
                </ul>
              ) : (
                <p className="mt-3 text-xs text-muted-foreground">
                  Add at least one entry condition.
                </p>
              )}
            </div>

            <Button
              onClick={create}
              disabled={creating || !name.trim() || entry.conditions.length === 0}
              className="w-full gradient-primary text-primary-foreground"
            >
              {creating ? "Creating…" : "Create strategy"}
              <ArrowRight className="ml-1 h-4 w-4" />
            </Button>
          </div>
        </div>
      </PageBody>
    </>
  );
}
