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

export const Route = createFileRoute("/_authenticated/app/risk")({
  component: Risk,
});

function Risk() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const { data: rs } = useQuery({
    queryKey: ["risk", user?.id],
    queryFn: () => riskApi.get(),
    enabled: !!user,
  });

  // Holds the full settings object (all 13 fields the Go API requires),
  // even though this screen only exposes 4 of them for editing -- saving a
  // partial object would fail server-side validation and, if the server
  // ever relaxed that, would silently zero out the other risk guards.
  const [settings, setSettings] = useState<RiskSettings | null>(null);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (rs) setSettings(rs);
  }, [rs]);

  async function save() {
    if (!user || !settings) return;
    setSaving(true);
    try {
      const updated = await riskApi.update(settings);
      setSettings(updated);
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

  return (
    <>
      <PageHeader
        title="Risk controls"
        subtitle="Hard limits enforced by the engine on every order -- automated and manual, paper and live."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-6 lg:col-span-2">
            <Section title="Portfolio limits">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <div>
                  <Label>Max daily loss (%)</Label>
                  <Input
                    type="number"
                    step="0.5"
                    value={settings.max_daily_loss_pct}
                    onChange={(e) =>
                      setSettings({ ...settings, max_daily_loss_pct: Number(e.target.value) })
                    }
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Max single position (%)</Label>
                  <Input
                    type="number"
                    step="1"
                    value={settings.max_position_pct}
                    onChange={(e) =>
                      setSettings({ ...settings, max_position_pct: Number(e.target.value) })
                    }
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Max open positions</Label>
                  <Input
                    type="number"
                    step="1"
                    value={settings.max_open_positions}
                    onChange={(e) =>
                      setSettings({ ...settings, max_open_positions: Number(e.target.value) })
                    }
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Risk per trade (%)</Label>
                  <Input
                    type="number"
                    step="0.1"
                    value={settings.risk_per_trade_pct}
                    onChange={(e) =>
                      setSettings({ ...settings, risk_per_trade_pct: Number(e.target.value) })
                    }
                    className="mt-1.5"
                  />
                </div>
              </div>
            </Section>

            <Section title="Kill switch">
              <div className="flex items-center justify-between p-5">
                <div className="flex items-start gap-3">
                  <div
                    className={`grid h-10 w-10 place-items-center rounded-md ${settings.kill_switch ? "bg-destructive/10 text-destructive" : "bg-primary/10 text-primary"}`}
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
            <Button
              onClick={save}
              disabled={saving}
              className="w-full gradient-primary text-primary-foreground md:w-auto"
            >
              Save changes
            </Button>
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
          </div>
        </div>
      </PageBody>
    </>
  );
}
