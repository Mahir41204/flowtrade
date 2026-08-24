import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { riskApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { RiskSettings } from "@/lib/api/types";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { AlertTriangle, ShieldCheck } from "lucide-react";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/risk")({
  component: Risk,
});

// Mirrors each NumberField's own min/max below -- kept separate from those
// (rather than deriving one from the other) so this list can be used purely
// to gate the Save button ("is anything invalid"); each field still shows
// its own inline reason from its own min/max props.
const NUMERIC_BOUNDS: [keyof RiskSettings, number, number][] = [
  ["max_daily_loss_pct", 0, 20],
  ["max_weekly_loss_pct", 0, 40],
  ["max_monthly_loss_pct", 0, 60],
  ["max_position_pct", 0, 100],
  ["max_sector_pct", 0, 100],
  ["cash_reserve_pct", 0, 100],
  ["max_open_positions", 1, 50],
  ["risk_per_trade_pct", 0, 10],
  ["correlation_threshold", 0, 1],
  ["max_correlated_positions", 1, 20],
  ["account_auto_suspend_drawdown_pct", 0, 80],
];

const RISK_PROFILES = [
  "conservative",
  "balanced",
  "aggressive",
  "institutional",
  "growth",
  "income",
  "capital_preservation",
  "swing",
  "momentum",
  "long_term_investing",
];

// Exported (only the name changed -- no behavior change) so its min/max/
// finite bounds-checking, the one thing standing between a user and typing
// a nonsensical risk limit (e.g. a 200% daily loss cap) into a field the
// backend also validates, can be tested directly. See
// tests/frontend/risk-number-field.test.tsx.
export function NumberField({
  label,
  value,
  onChange,
  step = 1,
  min,
  max,
  hint,
}: {
  label: string;
  value: number;
  onChange: (v: number) => void;
  step?: number;
  min?: number;
  max?: number;
  hint?: string;
}) {
  const error = !Number.isFinite(value)
    ? "Enter a number"
    : min !== undefined && value < min
      ? `Must be at least ${min}`
      : max !== undefined && value > max
        ? `Must be at most ${max}`
        : null;

  // Raw text, not the number itself: a controlled <input> bound directly to
  // a number snaps back to "0" the instant the field is cleared
  // (Number("") === 0), so the box can never sit empty while the user is
  // mid-edit. Initialized once from `value` and never resynced by an effect
  // while mounted -- an effect keyed on `value` re-fires on every keystroke
  // (this field's own onChange updates the parent's `value`, which is a new
  // render even when the number is unchanged, e.g. typing "3" then "."),
  // and there is no reliable way to tell "the parent reset this field" apart
  // from "this field's own edit just landed" from inside the effect. The
  // caller instead forces a real remount (via `key`) whenever `value`
  // changes for a reason OTHER than this field's own typing -- see
  // NumberField's call sites in this file.
  const [text, setText] = useState(String(value));

  return (
    <div>
      <Label>{label}</Label>
      <Input
        type="number"
        step={step}
        min={min}
        max={max}
        value={text}
        onChange={(e) => {
          setText(e.target.value);
          onChange(Number(e.target.value) || 0);
        }}
        aria-invalid={!!error}
        className={cn("mt-1.5", error && "border-destructive focus-visible:ring-destructive")}
      />
      {error ? (
        <p className="mt-1 text-xs text-destructive">{error}</p>
      ) : (
        hint && <p className="mt-1 text-xs text-muted-foreground">{hint}</p>
      )}
    </div>
  );
}

function Risk() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const { data: rs } = useQuery({
    queryKey: ["risk", user?.id],
    queryFn: () => riskApi.get(),
    enabled: !!user,
  });

  // Holds the full settings object -- all 13 limits the Go API requires are
  // editable below (a screen that only exposed a handful of them, while the
  // Risk Controls page's own copy claimed "hard limits enforced on every
  // order," meant most of what the engine actually checks was unreachable
  // from here).
  const [settings, setSettings] = useState<RiskSettings | null>(null);
  const [saving, setSaving] = useState(false);
  // Bumped every time `settings` is replaced from an external source (the
  // initial load, a reload after Save) rather than from a NumberField's own
  // typing. Used as part of each NumberField's `key` below to force a real
  // remount -- and so a fresh internal text state -- exactly then, instead
  // of trying to detect "external vs. own edit" from inside an effect (see
  // NumberField's own doc comment for why that's fragile).
  const [formVersion, setFormVersion] = useState(0);

  useEffect(() => {
    if (rs) {
      setSettings(rs);
      setFormVersion((v) => v + 1);
    }
  }, [rs]);

  // Switching the dropdown re-fetches that profile's actual preset numbers
  // (risk.DefaultRiskSetting on the backend) and replaces every field below
  // with them -- previously this only changed the `risk_profile` label
  // string while every limit stayed whatever it was before, so the profile
  // name and the numbers enforcing it could silently disagree. Nothing is
  // persisted until Save; the user can still tweak any field afterward.
  async function applyProfile(profile: string) {
    try {
      const preset = await riskApi.profileDefaults(profile);
      setSettings(preset);
      setFormVersion((v) => v + 1);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Couldn't load that profile's defaults");
    }
  }

  async function save() {
    if (!user || !settings) return;
    setSaving(true);
    try {
      const updated = await riskApi.update(settings);
      setSettings(updated);
      setFormVersion((v) => v + 1);
      qc.invalidateQueries({ queryKey: ["risk", user.id] });
      toast.success("Risk controls updated");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update risk controls");
    } finally {
      setSaving(false);
    }
  }

  if (!settings) {
    return <div className="p-10 text-sm text-muted-foreground">Loading…</div>;
  }

  const invalidFieldCount = NUMERIC_BOUNDS.filter(([key, min, max]) => {
    const v = settings[key] as number;
    return !Number.isFinite(v) || v < min || v > max;
  }).length;
  const hasInvalidField = invalidFieldCount > 0;

  return (
    <>
      <PageHeader
        title="Risk controls"
        subtitle="Hard limits enforced by the engine on every order -- automated and manual, paper and live."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-6 lg:col-span-2">
            <Section title="Profile">
              <div className="p-5">
                <Label>Risk profile</Label>
                <select
                  value={settings.risk_profile}
                  onChange={(e) => applyProfile(e.target.value)}
                  className="mt-1.5 w-full rounded-md border border-input bg-surface px-3 py-2 text-sm capitalize"
                >
                  {RISK_PROFILES.map((p) => (
                    <option key={p} value={p} className="capitalize">
                      {p.replace(/_/g, " ")}
                    </option>
                  ))}
                </select>
                <p className="mt-1 text-xs text-muted-foreground">
                  Switching this loads that profile's own limits below -- a starting point you can
                  still tune independently before saving.
                </p>
              </div>
            </Section>

            <Section title="Kill switch">
              <div className="flex items-center justify-between p-5">
                <div className="flex items-start gap-3">
                  <div
                    key={String(settings.kill_switch)}
                    className={`value-flash-current grid h-10 w-10 place-items-center rounded-md ${settings.kill_switch ? "bg-destructive/10 text-destructive" : "bg-primary/10 text-primary"}`}
                  >
                    {settings.kill_switch ? (
                      <AlertTriangle className="h-5 w-5" />
                    ) : (
                      <ShieldCheck className="h-5 w-5" />
                    )}
                  </div>
                  <div>
                    <p className="text-sm font-medium">
                      {settings.kill_switch ? "Kill switch ACTIVE" : "Kill switch armed"}
                    </p>
                    <p className="text-xs text-muted-foreground">
                      {settings.kill_switch
                        ? "Every order is blocked -- automations and your own manual orders alike, including at your broker."
                        : "Flip to instantly block every new order: automated, manual, paper and live."}
                    </p>
                  </div>
                </div>
                <Switch
                  checked={settings.kill_switch}
                  onCheckedChange={(v) => setSettings({ ...settings, kill_switch: v })}
                />
              </div>
            </Section>

            <Section title="Loss limits">
              <div className="grid gap-4 p-5 md:grid-cols-3">
                <NumberField
                  key={`max_daily_loss_pct-${formVersion}`}
                  label="Max daily loss (%)"
                  step={0.5}
                  min={0}
                  max={20}
                  value={settings.max_daily_loss_pct}
                  onChange={(v) => setSettings({ ...settings, max_daily_loss_pct: v })}
                />
                <NumberField
                  key={`max_weekly_loss_pct-${formVersion}`}
                  label="Max weekly loss (%)"
                  step={0.5}
                  min={0}
                  max={40}
                  value={settings.max_weekly_loss_pct}
                  onChange={(v) => setSettings({ ...settings, max_weekly_loss_pct: v })}
                />
                <NumberField
                  key={`max_monthly_loss_pct-${formVersion}`}
                  label="Max monthly loss (%)"
                  step={0.5}
                  min={0}
                  max={60}
                  value={settings.max_monthly_loss_pct}
                  onChange={(v) => setSettings({ ...settings, max_monthly_loss_pct: v })}
                />
              </div>
            </Section>

            <Section title="Exposure limits">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <NumberField
                  key={`max_position_pct-${formVersion}`}
                  label="Max single position (%)"
                  step={1}
                  min={0}
                  max={100}
                  value={settings.max_position_pct}
                  onChange={(v) => setSettings({ ...settings, max_position_pct: v })}
                />
                <NumberField
                  key={`max_sector_pct-${formVersion}`}
                  label="Max sector allocation (%)"
                  step={1}
                  min={0}
                  max={100}
                  value={settings.max_sector_pct}
                  onChange={(v) => setSettings({ ...settings, max_sector_pct: v })}
                />
                <NumberField
                  key={`cash_reserve_pct-${formVersion}`}
                  label="Cash reserve floor (%)"
                  step={1}
                  min={0}
                  max={100}
                  value={settings.cash_reserve_pct}
                  onChange={(v) => setSettings({ ...settings, cash_reserve_pct: v })}
                  hint="Never deploy below this share of the portfolio."
                />
                <NumberField
                  key={`max_open_positions-${formVersion}`}
                  label="Max open positions"
                  step={1}
                  min={1}
                  max={50}
                  value={settings.max_open_positions}
                  onChange={(v) => setSettings({ ...settings, max_open_positions: v })}
                />
                <NumberField
                  key={`risk_per_trade_pct-${formVersion}`}
                  label="Risk per trade (%)"
                  step={0.1}
                  min={0}
                  max={10}
                  value={settings.risk_per_trade_pct}
                  onChange={(v) => setSettings({ ...settings, risk_per_trade_pct: v })}
                  hint="Feeds the Fixed Risk Per Trade sizing model."
                />
              </div>
            </Section>

            <Section title="Correlation & concentration">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <NumberField
                  key={`correlation_threshold-${formVersion}`}
                  label="Correlation threshold"
                  step={0.05}
                  min={0}
                  max={1}
                  value={settings.correlation_threshold}
                  onChange={(v) => setSettings({ ...settings, correlation_threshold: v })}
                  hint="Pairwise 90-day return correlation above this counts as correlated."
                />
                <NumberField
                  key={`max_correlated_positions-${formVersion}`}
                  label="Max correlated positions"
                  step={1}
                  min={1}
                  max={20}
                  value={settings.max_correlated_positions}
                  onChange={(v) => setSettings({ ...settings, max_correlated_positions: v })}
                />
              </div>
            </Section>

            <Section title="Account protection">
              <div className="space-y-4 p-5">
                <NumberField
                  key={`account_auto_suspend_drawdown_pct-${formVersion}`}
                  label="Auto-suspend drawdown (%)"
                  step={0.5}
                  min={0}
                  max={80}
                  value={settings.account_auto_suspend_drawdown_pct}
                  onChange={(v) =>
                    setSettings({ ...settings, account_auto_suspend_drawdown_pct: v })
                  }
                  hint="An automation pauses itself once its own drawdown crosses this -- resumable from the Automations page."
                />
                <div className="flex items-center justify-between rounded-lg border border-border p-3">
                  <div>
                    <p className="text-sm font-medium">Leverage allowed</p>
                    <p className="text-xs text-muted-foreground">
                      Off in every profile except Institutional. Leave this off unless you
                      specifically intend to trade on margin.
                    </p>
                  </div>
                  <Switch
                    checked={settings.leverage_allowed}
                    onCheckedChange={(v) => setSettings({ ...settings, leverage_allowed: v })}
                  />
                </div>
              </div>
            </Section>
            <div className="space-y-2">
              <Button
                onClick={save}
                disabled={saving || hasInvalidField}
                className="w-full gradient-primary text-primary-foreground md:w-auto"
              >
                Save changes
              </Button>
              {hasInvalidField && (
                <p className="text-xs text-destructive">
                  Fix the highlighted field{invalidFieldCount === 1 ? "" : "s"} above before saving.
                </p>
              )}
            </div>
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase tracking-widest text-muted-foreground">
              Why this matters
            </p>
            <p className="mt-3 text-sm text-muted-foreground">
              The engine runs risk checks on every order — before it reaches your broker. Trades
              that would breach these limits are rejected with a full audit trail in your{" "}
              <b>Risk events</b> log.
            </p>
            <p className="mt-3 text-sm text-muted-foreground">
              Exit and reduce signals only ever get stopped by the kill switch — every other limit
              here is increase-only, so tightening a cap never traps you in a position it would
              otherwise have blocked you from opening.
            </p>
          </div>
        </div>
      </PageBody>
    </>
  );
}
