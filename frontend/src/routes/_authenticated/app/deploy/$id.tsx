import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { strategiesApi, brokersApi, automationsApi, watchlistApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { inr } from "@/lib/format";
import { toast } from "sonner";
import { SIMULATED_BROKERS } from "@/lib/providers/broker/simulated";
import { Rocket, ShieldCheck, AlertTriangle } from "lucide-react";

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
  const [mode, setMode] = useState<"paper" | "live_sim" | "live">("paper");
  const [brokerId, setBrokerId] = useState<string>("");
  const [dailyLoss, setDailyLoss] = useState(3);
  const [posSize, setPosSize] = useState(15);
  const [liveConfirmed, setLiveConfirmed] = useState(false);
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
  // The backend applies the identical paper-track-record gate to both
  // live_sim and live (see automation.go's Create) -- one status endpoint
  // covers both.
  const trackRecordBlocked = shadowStatus ? !shadowStatus.eligible_for_live_sim : false;
  const sebiBlocked = strategy ? strategy.sebi_registration_status !== "registered" : true;
  const kycBlocked = user ? user.kyc_status !== "verified" : true;
  const liveBlocked = trackRecordBlocked || sebiBlocked || kycBlocked;

  const { data: brokers } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: async () => (await brokersApi.list()).filter((b) => b.status === "connected"),
    enabled: !!user,
  });

  // The candidate pool this deployment will actually get -- mirrors
  // engine.ResolveUniverse on the backend, shown here so the answer to "which
  // stocks will this trade?" is visible before deploying rather than inferred
  // afterwards from the order book.
  const { data: watchlist } = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user,
  });

  async function submit() {
    if (!user || !strategy) return;
    setSubmitting(true);
    try {
      await automationsApi.create({
        strategy_id: strategy.id,
        broker_connection_id: mode === "live_sim" || mode === "live" ? brokerId || null : null,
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
                      ? `Below this strategy's minimum -- raise to at least ${inr(Number(strategy.min_capital))} to deploy.`
                      : `Min for this strategy: ${inr(Number(strategy.min_capital))}`}
                  </p>
                </div>
                <div>
                  <Label>Execution mode</Label>
                  <div className="mt-1.5 grid grid-cols-3 gap-2">
                    <button
                      onClick={() => setMode("paper")}
                      className={`rounded-md border px-3 py-2 text-sm ${mode === "paper" ? "border-primary bg-primary/10 text-primary" : "border-border bg-surface"}`}
                    >
                      Paper
                    </button>
                    <button
                      onClick={() => setMode("live_sim")}
                      disabled={trackRecordBlocked}
                      title={
                        trackRecordBlocked
                          ? shadowStatus!.ever_paper
                            ? `Needs ${shadowStatus!.days_required - shadowStatus!.days_in_paper} more day(s) in paper mode first`
                            : "Deploy this strategy in paper mode at least once first"
                          : undefined
                      }
                      className={`rounded-md border px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-50 ${mode === "live_sim" ? "border-primary bg-primary/10 text-primary" : "border-border bg-surface"}`}
                    >
                      Live-sim
                    </button>
                    <button
                      onClick={() => setMode("live")}
                      disabled={liveBlocked}
                      title={
                        liveBlocked
                          ? "See the requirements below"
                          : undefined
                      }
                      className={`rounded-md border px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-50 ${mode === "live" ? "border-destructive bg-destructive/10 text-destructive" : "border-border bg-surface"}`}
                    >
                      Live
                    </button>
                  </div>
                  {shadowStatus && mode === "live_sim" && trackRecordBlocked && (
                    <p className="mt-1.5 text-xs text-warning">
                      {shadowStatus.ever_paper
                        ? `Shadow-mode probation: ${shadowStatus.days_in_paper}/${shadowStatus.days_required} days in paper mode -- ${shadowStatus.days_required - shadowStatus.days_in_paper} to go before live-sim unlocks.`
                        : "Deploy this strategy in paper mode first -- live-sim needs at least one paper deployment on record."}
                    </p>
                  )}
                  {mode === "live" && liveBlocked && (
                    <ul className="mt-1.5 space-y-0.5 text-xs text-warning">
                      {trackRecordBlocked && (
                        <li>
                          -{" "}
                          {shadowStatus?.ever_paper
                            ? `${shadowStatus.days_in_paper}/${shadowStatus.days_required} days of paper track record -- ${shadowStatus.days_required - shadowStatus.days_in_paper} to go`
                            : "needs at least one paper deployment on record first"}
                        </li>
                      )}
                      {sebiBlocked && (
                        <li>
                          - not yet SEBI algo-registered (status: {strategy?.sebi_registration_status})
                          -- an admin must mark it "registered" first
                        </li>
                      )}
                      {kycBlocked && <li>- your KYC isn't verified yet -- submit it on the Settings page</li>}
                    </ul>
                  )}
                </div>
              </div>
            </Section>

            {(mode === "live_sim" || mode === "live") && (
              <Section title="Broker">
                <div className="p-5">
                  {(() => {
                    // "live" needs an adapter that can actually reach a
                    // real exchange -- Motilal Oswal is the only one today
                    // (see internal/broker). Offering a stub broker here
                    // would just mean every order fails at PlaceOrder with
                    // ErrNotImplemented.
                    const eligible =
                      mode === "live" ? (brokers ?? []).filter((b) => b.broker === "motilal_oswal") : (brokers ?? []);
                    return eligible.length === 0 ? (
                      <p className="text-sm text-muted-foreground">
                        No connected {mode === "live" ? "real (Motilal Oswal) " : ""}brokers.{" "}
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
                        {eligible.map((b) => (
                          <option key={b.id} value={b.id}>
                            {ALL_BROKER_NAMES[b.broker]} · {b.account_label || "Primary"}
                          </option>
                        ))}
                      </select>
                    );
                  })()}
                </div>
              </Section>
            )}

            {mode === "live" && (
              <Section title="Real money">
                <div className="space-y-3 p-5">
                  <div className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
                    <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                    <p>
                      This strategy will place real orders against your connected broker account,
                      unattended, checking roughly once a minute -- no confirmation per trade.
                      Every order still passes through the Risk Engine (exposure, correlation,
                      volatility, and your risk controls below), but real fills can differ from
                      what's shown here, and a rejected/failed order is possible just like on the
                      Manual Trade page. Stop-losses (where this strategy uses one) are evaluated
                      by the engine on that same roughly-once-a-minute check, not placed as a
                      resting stop order at your broker -- a fast intraday move or an overnight gap
                      can pass the stop level before the next check runs.
                    </p>
                  </div>
                  <label className="flex items-start gap-2 text-sm">
                    <input
                      type="checkbox"
                      checked={liveConfirmed}
                      onChange={(e) => setLiveConfirmed(e.target.checked)}
                      className="mt-0.5"
                    />
                    I understand this deploys with real money and I'm responsible for monitoring it.
                  </label>
                </div>
              </Section>
            )}

            <Section
              title="Stocks this strategy can trade"
              subtitle="The candidate pool it ranks over. Which of these it actually buys is the strategy's own decision, made on its criteria."
            >
              <div className="p-5">
                {watchlist === undefined ? (
                  <p className="text-sm text-muted-foreground">Loading your watchlist…</p>
                ) : watchlist.length > 0 ? (
                  <>
                    <p className="text-sm">
                      Confined to the{" "}
                      <span className="font-medium">{watchlist.length} stocks on your watchlist</span>
                      . It will never open a position outside this list.
                    </p>
                    <div className="mt-3 flex flex-wrap gap-1.5">
                      {watchlist.map((w) => (
                        <span
                          key={w.id}
                          className="rounded-full border border-border bg-surface px-2 py-0.5 text-xs"
                        >
                          {w.symbol}
                        </span>
                      ))}
                    </div>
                    <p className="mt-3 text-xs text-muted-foreground">
                      Add or remove stocks on the{" "}
                      <a href="/app/watchlist" className="text-primary hover:underline">
                        Watchlist page
                      </a>{" "}
                      — changes apply to running automations from their next evaluation.
                    </p>
                  </>
                ) : (
                  <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                    <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                    <p>
                      Your watchlist is empty, so this strategy will rank over the entire tracked
                      universe (all 50 NIFTY constituents plus the Gold ETF). That spreads your
                      capital thinly and produces a lot of orders.{" "}
                      <a href="/app/watchlist" className="underline">
                        Add the stocks you want traded
                      </a>{" "}
                      to confine it to those.
                    </p>
                  </div>
                )}
              </div>
            </Section>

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
                  (mode === "live_sim" && (!brokerId || trackRecordBlocked)) ||
                  (mode === "live" && (!brokerId || liveBlocked || !liveConfirmed))
                }
                className={`mt-6 w-full text-primary-foreground ${mode === "live" ? "bg-destructive hover:bg-destructive/90" : "gradient-primary"}`}
              >
                <Rocket className="mr-2 h-4 w-4" />{" "}
                {submitting ? "Deploying…" : mode === "live" ? "Deploy with real money" : "Deploy automation"}
              </Button>
              <p className="mt-3 flex items-center gap-1 text-xs text-muted-foreground">
                <ShieldCheck className="h-3 w-3" />{" "}
                {mode === "live"
                  ? "Checks roughly every minute. Pause or stop it anytime from Automations."
                  : "Engine starts within seconds. Cancel anytime."}
              </p>
            </div>
          </div>
        </div>
      </PageBody>
    </>
  );
}
