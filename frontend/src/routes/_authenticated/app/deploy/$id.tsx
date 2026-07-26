import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { strategiesApi, brokersApi, automationsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { inr } from "@/lib/format";
import { toast } from "sonner";
import { SIMULATED_BROKERS } from "@/lib/providers/broker/simulated";
import { Rocket, ShieldCheck } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/deploy/$id")({
  component: Deploy,
});

// Every broker code the Connect flow accepts, including the one real
// adapter (Motilal Oswal) alongside the simulated ones -- this page just
// needs a display name, not whether the adapter is real.
const ALL_BROKER_NAMES: Record<string, string> = {
  ...SIMULATED_BROKERS,
  motilal_oswal: "Motilal Oswal",
};

function Deploy() {
  const { id } = Route.useParams();
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [capital, setCapital] = useState(200000);
  const [mode, setMode] = useState<"paper" | "live_sim">("paper");
  const [brokerId, setBrokerId] = useState<string>("");
  const [dailyLoss, setDailyLoss] = useState(3);
  const [posSize, setPosSize] = useState(15);
  const [submitting, setSubmitting] = useState(false);

  const { data: strategy } = useQuery({
    queryKey: ["strategy", id],
    queryFn: () => strategiesApi.getById(id),
  });

  const { data: shadowStatus } = useQuery({
    queryKey: ["shadow-status", id],
    queryFn: () => strategiesApi.shadowStatus(id),
    enabled: !!user,
  });
  const liveSimBlocked = shadowStatus ? !shadowStatus.eligible_for_live_sim : false;

  const { data: brokers } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: async () => (await brokersApi.list()).filter((b) => b.status === "connected"),
    enabled: !!user,
  });

  async function submit() {
    if (!user || !strategy) return;
    setSubmitting(true);
    try {
      await automationsApi.create({
        strategy_id: strategy.id,
        broker_connection_id: mode === "live_sim" ? brokerId || null : null,
        mode,
        capital,
        risk_config: { max_daily_loss_pct: dailyLoss, max_position_pct: posSize },
      });
      qc.invalidateQueries();
      toast.success("Automation started");
      navigate({ to: "/app/automations" });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Deploy failed");
    } finally {
      setSubmitting(false);
    }
  }

  if (!strategy) return <div className="p-10 text-sm text-muted-foreground">Loading strategy…</div>;

  const belowMin = capital < Number(strategy.min_capital);

  return (
    <>
      <PageHeader
        title={`Deploy · ${strategy.name}`}
        subtitle="Configure capital, execution mode, and risk limits."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-6 lg:col-span-2">
            <Section title="Capital">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <div>
                  <Label>Allocated capital (INR)</Label>
                  <Input
                    type="number"
                    value={capital}
                    min={Number(strategy.min_capital)}
                    onChange={(e) => setCapital(Number(e.target.value))}
                    className={`mt-1.5 ${belowMin ? "border-destructive focus-visible:ring-destructive" : ""}`}
                  />
                  <p
                    className={`mt-1 text-xs ${belowMin ? "font-medium text-destructive" : "text-muted-foreground"}`}
                  >
                    {belowMin
                      ? `Below this strategy's minimum -- raise to at least ${inr(Number(strategy.min_capital), { compact: true })} to deploy.`
                      : `Min for this strategy: ${inr(Number(strategy.min_capital), { compact: true })}`}
                  </p>
                </div>
                <div>
                  <Label>Execution mode</Label>
                  <div className="mt-1.5 grid grid-cols-2 gap-2">
                    <button
                      onClick={() => setMode("paper")}
                      className={`rounded-md border px-3 py-2 text-sm ${mode === "paper" ? "border-primary bg-primary/10 text-primary" : "border-border bg-surface"}`}
                    >
                      Paper
                    </button>
                    <button
                      onClick={() => setMode("live_sim")}
                      disabled={liveSimBlocked}
                      title={
                        liveSimBlocked
                          ? `Needs ${shadowStatus!.days_required - shadowStatus!.days_in_paper} more day(s) in paper mode first`
                          : undefined
                      }
                      className={`rounded-md border px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-50 ${mode === "live_sim" ? "border-primary bg-primary/10 text-primary" : "border-border bg-surface"}`}
                    >
                      Live-sim
                    </button>
                  </div>
                  {shadowStatus && liveSimBlocked && (
                    <p className="mt-1.5 text-xs text-warning">
                      {shadowStatus.ever_paper
                        ? `Shadow-mode probation: ${shadowStatus.days_in_paper}/${shadowStatus.days_required} days in paper mode -- ${shadowStatus.days_required - shadowStatus.days_in_paper} to go before live-sim unlocks.`
                        : `Deploy this strategy in paper mode first -- live-sim needs ${shadowStatus.days_required} days of paper track record.`}
                    </p>
                  )}
                </div>
              </div>
            </Section>

            {mode === "live_sim" && (
              <Section title="Broker">
                <div className="p-5">
                  {(brokers ?? []).length === 0 ? (
                    <p className="text-sm text-muted-foreground">
                      No connected brokers.{" "}
                      <a href="/app/brokers" className="text-primary hover:underline">
                        Connect one →
                      </a>
                    </p>
                  ) : (
                    <select
                      value={brokerId}
                      onChange={(e) => setBrokerId(e.target.value)}
                      className="w-full rounded-md border border-input bg-surface px-3 py-2 text-sm"
                    >
                      <option value="">Select broker…</option>
                      {brokers!.map((b) => (
                        <option key={b.id} value={b.id}>
                          {ALL_BROKER_NAMES[b.broker]} · {b.account_label || "Primary"}
                        </option>
                      ))}
                    </select>
                  )}
                </div>
              </Section>
            )}

            <Section title="Risk controls">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <div>
                  <Label>Max daily loss (% of portfolio)</Label>
                  <Input
                    type="number"
                    step="0.5"
                    min={0.5}
                    max={20}
                    value={dailyLoss}
                    onChange={(e) => setDailyLoss(Number(e.target.value))}
                    className="mt-1.5"
                  />
                </div>
                <div>
                  <Label>Max single position (% of portfolio)</Label>
                  <Input
                    type="number"
                    step="1"
                    min={2}
                    max={50}
                    value={posSize}
                    onChange={(e) => setPosSize(Number(e.target.value))}
                    className="mt-1.5"
                  />
                </div>
              </div>
            </Section>
          </div>

          <div className="space-y-4">
            <div className="rounded-xl border border-border bg-card p-5">
              <p className="text-xs uppercase tracking-widest text-muted-foreground">Summary</p>
              <div className="mt-4 space-y-3 text-sm">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Strategy</span>
                  <span>{strategy.name}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Mode</span>
                  <span className="capitalize">{mode.replace("_", "-")}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Capital</span>
                  <span className="num">{inr(capital)}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Max daily loss</span>
                  <span className="num">{dailyLoss}%</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Max position</span>
                  <span className="num">{posSize}%</span>
                </div>
              </div>
              <Button
                onClick={submit}
                disabled={
                  submitting ||
                  belowMin ||
                  (mode === "live_sim" && (!brokerId || liveSimBlocked))
                }
                className="mt-6 w-full gradient-primary text-primary-foreground"
              >
                <Rocket className="mr-2 h-4 w-4" />{" "}
                {submitting ? "Deploying…" : "Deploy automation"}
              </Button>
              <p className="mt-3 flex items-center gap-1 text-xs text-muted-foreground">
                <ShieldCheck className="h-3 w-3" /> Engine starts within seconds. Cancel anytime.
              </p>
            </div>
          </div>
        </div>
      </PageBody>
    </>
  );
}
