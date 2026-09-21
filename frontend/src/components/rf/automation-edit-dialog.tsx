import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  strategiesApi,
  brokersApi,
  watchlistApi,
  marketApi,
  automationsApi,
} from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { Automation } from "@/lib/api/types";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { inr } from "@/lib/format";
import { toast } from "sonner";
import { SIMULATED_BROKERS } from "@/lib/providers/broker/simulated";
import { AlertTriangle } from "lucide-react";

// Same broker name map and real-adapter allowlist deploy/$id.tsx uses -- kept
// as its own copy rather than a shared import since deploy's version isn't
// exported, and duplicating two small constants is cheaper than reworking
// that route just to share them.
const ALL_BROKER_NAMES: Record<string, string> = {
  ...SIMULATED_BROKERS,
  motilal_oswal: "Motilal Oswal",
  upstox: "Upstox",
};
const REAL_BROKER_CODES = new Set(["motilal_oswal", "upstox"]);

const TIMEFRAME_OPTIONS = [
  { value: "1day", label: "Daily" },
  { value: "1week", label: "Weekly" },
  { value: "1month", label: "Monthly" },
  { value: "3month", label: "Quarterly" },
  { value: "6month", label: "Half-yearly" },
  { value: "1year", label: "Yearly" },
];

export function AutomationEditDialog({
  automation,
  onClose,
}: {
  automation: Automation;
  onClose: () => void;
}) {
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const qc = useQueryClient();

  const [capitalText, setCapitalText] = useState(String(automation.capital));
  const [mode, setMode] = useState<"paper" | "live">(automation.mode);
  const [brokerId, setBrokerId] = useState(automation.broker_connection_id ?? "");
  const [dailyLossText, setDailyLossText] = useState(
    String(automation.risk_config.max_daily_loss_pct ?? 3),
  );
  const [posSizeText, setPosSizeText] = useState(
    String(automation.risk_config.max_position_pct ?? 15),
  );
  // Same two automation-scoped risk controls as deploy/$id.tsx -- see that
  // route's own comment for what each does. Seeded from this automation's
  // OWN saved config (falling back to "off"/8% for one that predates these
  // fields), not a fixed guess, matching how dailyLoss/posSize above work.
  const [positionCapText, setPositionCapText] = useState(
    String(automation.risk_config.max_position_pct_of_capital ?? ""),
  );
  const [lotStopLossText, setLotStopLossText] = useState(
    String(automation.risk_config.lot_stop_loss_pct ?? 8),
  );
  // Profit-side mirror of lotStopLoss above -- see deploy/$id.tsx's own
  // comment. Falls back to "" (off) for an automation that predates this
  // field, same as positionCap above, not to a nonzero default.
  const [lotTakeProfitText, setLotTakeProfitText] = useState(
    String(automation.risk_config.lot_take_profit_pct ?? ""),
  );
  const [liveConfirmed, setLiveConfirmed] = useState(automation.mode === "live");
  const [poolChoice, setPoolChoice] = useState(automation.universe_mode);
  const [customSymbols, setCustomSymbols] = useState<string[]>(automation.symbols);
  const [symbolSearch, setSymbolSearch] = useState("");
  const [timeframe, setTimeframe] = useState(automation.timeframe || "1day");
  const [customDaysText, setCustomDaysText] = useState(
    String(automation.custom_timeframe_days || 10),
  );
  const [saving, setSaving] = useState(false);

  const capital = Number(capitalText) || 0;
  const dailyLoss = Number(dailyLossText) || 0;
  const posSize = Number(posSizeText) || 0;
  const positionCap = Number(positionCapText) || 0;
  const lotStopLoss = Number(lotStopLossText) || 0;
  const lotTakeProfit = Number(lotTakeProfitText) || 0;
  const customDays = Number(customDaysText) || 0;

  const { data: strategy } = useQuery({
    queryKey: ["strategy", automation.strategy_id],
    queryFn: () => strategiesApi.getById(automation.strategy_id),
  });
  const { data: shadowStatus } = useQuery({
    queryKey: ["shadow-status", automation.strategy_id],
    queryFn: () => strategiesApi.shadowStatus(automation.strategy_id),
    enabled: !!user,
  });
  const { data: brokers } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: async () => (await brokersApi.list()).filter((b) => b.status === "connected"),
    enabled: !!user,
  });
  const symbolScoped = strategy?.symbol_scoped ?? false;
  // Instrument type is fixed once an automation has traded (the server
  // rejects a change), so it's read-only here -- but it still decides which
  // catalog the custom-pool picker reads from.
  const isFutures = automation.instrument_type === "futures";
  const { data: watchlist } = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user && symbolScoped,
  });
  const { data: equitySymbolMeta } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user && symbolScoped && !isFutures,
    staleTime: 60 * 60_000,
  });
  const { data: futuresSymbolMeta } = useQuery({
    queryKey: ["market-futures-symbols"],
    queryFn: () => marketApi.futuresSymbols(),
    enabled: !!user && symbolScoped && isFutures,
    staleTime: 60 * 60_000,
  });
  const symbolMeta = (isFutures ? futuresSymbolMeta : equitySymbolMeta) as
    Array<{ ticker: string; name: string; sector: string }> | undefined;
  const symbolMatches =
    symbolSearch.trim().length > 0
      ? (symbolMeta ?? [])
          .filter(
            (s) =>
              !customSymbols.includes(s.ticker) &&
              (s.ticker.toLowerCase().includes(symbolSearch.trim().toLowerCase()) ||
                s.name.toLowerCase().includes(symbolSearch.trim().toLowerCase())),
          )
          .slice(0, 8)
      : [];
  function addCustomSymbol(ticker: string) {
    setCustomSymbols((prev) => (prev.includes(ticker) ? prev : [...prev, ticker]));
    setSymbolSearch("");
  }
  function removeCustomSymbol(ticker: string) {
    setCustomSymbols((prev) => prev.filter((t) => t !== ticker));
  }

  // Only relevant while actually moving from a non-live mode into live --
  // an automation already running live doesn't need this re-litigated every
  // time its capital or timeframe is tweaked, and the eligibility inputs
  // below (KYC/SEBI/track record) can shift after deploy in ways that
  // shouldn't retroactively block an edit that has nothing to do with going
  // live.
  const transitioningToLive = automation.mode !== "live" && mode === "live";
  const trackRecordBlocked = shadowStatus ? !shadowStatus.eligible_for_live : false;
  // SEBI algo-registration is waived for admins while live trading is
  // admin-only (mirrors automation.go's Create/UpdateConfig, which skip the
  // check when role == "admin"). A non-admin can't reach live mode at all
  // right now (adminOnlyBlocked below), so this only changes what the
  // requirements list shows the operator.
  const sebiBlocked =
    !isAdmin && (strategy ? strategy.sebi_registration_status !== "registered" : true);
  const kycBlocked = user ? user.kyc_status !== "verified" : true;
  const adminOnlyBlocked = !isAdmin;
  const liveBlocked = adminOnlyBlocked || trackRecordBlocked || sebiBlocked || kycBlocked;

  useEffect(() => {
    if (!transitioningToLive) setLiveConfirmed(automation.mode === "live");
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [transitioningToLive]);

  const belowMin = strategy ? capital < Number(strategy.min_capital) : false;
  const customPoolEmpty = symbolScoped && poolChoice === "custom" && customSymbols.length === 0;
  const saveDisabled =
    saving ||
    belowMin ||
    customPoolEmpty ||
    (mode === "live" && !brokerId) ||
    (transitioningToLive && (liveBlocked || !liveConfirmed));

  async function save() {
    setSaving(true);
    try {
      await automationsApi.updateConfig(automation.id, {
        mode: isFutures ? "paper" : mode,
        broker_connection_id: mode === "live" ? brokerId || null : null,
        capital,
        risk_config: {
          max_daily_loss_pct: dailyLoss,
          max_position_pct: posSize,
          max_position_pct_of_capital: positionCap,
          lot_stop_loss_pct: lotStopLoss,
          lot_take_profit_pct: lotTakeProfit,
        },
        universe_mode: symbolScoped ? poolChoice : "all",
        symbols: symbolScoped && poolChoice === "custom" ? customSymbols : undefined,
        timeframe,
        custom_timeframe_days: timeframe === "custom" ? customDays : undefined,
        instrument_type: automation.instrument_type,
      });
      qc.invalidateQueries();
      toast.success("Configuration updated");
      onClose();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update configuration");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
      <div className="max-h-[90vh] w-full max-w-2xl overflow-y-auto rounded-xl border border-border bg-card p-6">
        <h2 className="text-lg font-medium">
          Edit {automation.strategies?.name}
          {isFutures && (
            <span className="ml-2 rounded bg-amber-500/15 px-1.5 py-0.5 align-middle text-[11px] font-medium text-amber-600">
              FUTURES
            </span>
          )}
        </h2>
        <p className="mt-1 text-sm text-muted-foreground">
          Everything chosen when this automation was deployed -- changes apply from its next
          evaluation, no redeploy needed.
          {isFutures && " Instrument type is fixed once an automation has traded."}
        </p>

        <div className="mt-5 space-y-5">
          <div className="grid gap-4 sm:grid-cols-2">
            <div>
              <Label>Allocated capital (INR)</Label>
              <Input
                type="number"
                value={capitalText}
                min={strategy ? Number(strategy.min_capital) : 0}
                onChange={(e) => setCapitalText(e.target.value)}
                className={`mt-1.5 ${belowMin ? "border-destructive focus-visible:ring-destructive" : ""}`}
              />
              {strategy && (
                <p
                  className={`mt-1 text-xs ${belowMin ? "font-medium text-destructive" : "text-muted-foreground"}`}
                >
                  {belowMin
                    ? `Below this strategy's minimum -- raise to at least ${inr(Number(strategy.min_capital))}.`
                    : `Min for this strategy: ${inr(Number(strategy.min_capital))}`}
                </p>
              )}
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
                  onClick={() => setMode("live")}
                  disabled={transitioningToLive && adminOnlyBlocked}
                  title={
                    transitioningToLive && adminOnlyBlocked
                      ? "Live trading is admin-only right now"
                      : undefined
                  }
                  className={`rounded-md border px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-50 ${mode === "live" ? "border-destructive bg-destructive/10 text-destructive" : "border-border bg-surface"}`}
                >
                  Live
                </button>
              </div>
              {transitioningToLive && liveBlocked && (
                <ul className="mt-1.5 space-y-0.5 text-xs text-warning">
                  {adminOnlyBlocked && (
                    <li>- live trading is admin-only while it's verified end-to-end</li>
                  )}
                  {!adminOnlyBlocked && trackRecordBlocked && (
                    <li>
                      -{" "}
                      {shadowStatus?.ever_paper
                        ? `${shadowStatus.days_in_paper}/${shadowStatus.days_required} days of paper track record`
                        : "needs at least one paper deployment on record first"}
                    </li>
                  )}
                  {!adminOnlyBlocked && sebiBlocked && (
                    <li>
                      - not yet SEBI algo-registered (status: {strategy?.sebi_registration_status})
                    </li>
                  )}
                  {!adminOnlyBlocked && kycBlocked && <li>- your KYC isn't verified yet</li>}
                </ul>
              )}
            </div>
          </div>

          {mode === "live" && (
            <div>
              <Label>Broker</Label>
              {(() => {
                const eligible = (brokers ?? []).filter((b) => REAL_BROKER_CODES.has(b.broker));
                return eligible.length === 0 ? (
                  <p className="mt-1.5 text-sm text-muted-foreground">
                    No connected real (Motilal Oswal/Upstox) brokers.{" "}
                    <a href="/app/brokers" className="text-primary hover:underline">
                      Connect one →
                    </a>
                  </p>
                ) : (
                  <select
                    value={brokerId}
                    onChange={(e) => setBrokerId(e.target.value)}
                    className="mt-1.5 w-full rounded-md border border-input bg-surface px-3 py-2 text-sm"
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
          )}

          {transitioningToLive && (
            <div className="space-y-2 rounded-md border border-destructive/30 bg-destructive/5 p-3">
              <div className="flex items-start gap-2 text-xs text-destructive">
                <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                <p>
                  Moving this automation to live places real orders against your connected broker,
                  unattended. Every order still passes through the Risk Engine, but real fills can
                  differ from paper.
                </p>
              </div>
              <label className="flex items-start gap-2 text-sm">
                <input
                  type="checkbox"
                  checked={liveConfirmed}
                  onChange={(e) => setLiveConfirmed(e.target.checked)}
                  className="mt-0.5"
                />
                I understand this switches to real money and I'm responsible for monitoring it.
              </label>
            </div>
          )}

          <div className="grid gap-4 sm:grid-cols-2">
            <div>
              <Label>Max daily loss (% of portfolio)</Label>
              <Input
                type="number"
                step="0.5"
                min={0.5}
                max={20}
                value={dailyLossText}
                onChange={(e) => setDailyLossText(e.target.value)}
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
                value={posSizeText}
                onChange={(e) => setPosSizeText(e.target.value)}
                className="mt-1.5"
              />
            </div>
            <div>
              <Label>Max position (% of this automation's own capital)</Label>
              <Input
                type="number"
                step="1"
                min={0}
                max={100}
                placeholder="Off"
                value={positionCapText}
                onChange={(e) => setPositionCapText(e.target.value)}
                className="mt-1.5"
              />
              <p className="mt-1 text-xs text-muted-foreground">
                A tighter, automation-scoped version of "Max single position" above. Leave blank to
                skip.
              </p>
            </div>
            <div>
              <Label>Per-trade stop-loss (% loss on any single position)</Label>
              <Input
                type="number"
                step="0.5"
                min={0}
                max={50}
                placeholder="Off"
                value={lotStopLossText}
                onChange={(e) => setLotStopLossText(e.target.value)}
                className="mt-1.5"
              />
              <p className="mt-1 text-xs text-muted-foreground">
                Force-closes any single held position at this loss, checked every tick regardless
                of the strategy's own exit rule. Set to 0 to disable.
              </p>
            </div>
            <div>
              <Label>Per-trade take-profit (% gain on any single position)</Label>
              <Input
                type="number"
                step="0.5"
                min={0}
                max={500}
                placeholder="Off"
                value={lotTakeProfitText}
                onChange={(e) => setLotTakeProfitText(e.target.value)}
                className="mt-1.5"
              />
              <p className="mt-1 text-xs text-muted-foreground">
                The profit-side mirror of the stop-loss above: force-closes any single held position
                at this gain, locking it in instead of leaving it to the strategy's own exit rule.
                Leave blank to let winners run uncapped.
              </p>
            </div>
          </div>

          {symbolScoped && (
            <div>
              <Label>Stocks this automation can trade</Label>
              <div className="mt-1.5 flex items-center rounded-md border border-border bg-surface p-0.5 text-xs w-fit">
                <button
                  onClick={() => setPoolChoice("all")}
                  className={`rounded px-3 py-1.5 font-medium transition-colors ${poolChoice === "all" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  All tracked stocks
                </button>
                <button
                  onClick={() => setPoolChoice("watchlist")}
                  className={`rounded px-3 py-1.5 font-medium transition-colors ${poolChoice === "watchlist" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  My watchlist
                </button>
                <button
                  onClick={() => setPoolChoice("custom")}
                  className={`rounded px-3 py-1.5 font-medium transition-colors ${poolChoice === "custom" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  Choose stocks
                </button>
              </div>

              {poolChoice === "watchlist" && (
                <p className="mt-2 text-xs text-muted-foreground">
                  {watchlist === undefined
                    ? "Loading your watchlist…"
                    : watchlist.length > 0
                      ? `Confined to the ${watchlist.length} stocks on your watchlist.`
                      : "Your watchlist is empty, so this falls back to the entire tracked universe."}
                </p>
              )}

              {poolChoice === "custom" && (
                <div className="mt-2">
                  <div className="relative">
                    <Input
                      value={symbolSearch}
                      onChange={(e) => setSymbolSearch(e.target.value)}
                      placeholder="Search by ticker or name…"
                    />
                    {symbolMatches.length > 0 && (
                      <div className="absolute z-10 mt-1 w-full overflow-hidden rounded-md border border-border bg-card shadow-lg">
                        {symbolMatches.map((s) => (
                          <button
                            key={s.ticker}
                            onClick={() => addCustomSymbol(s.ticker)}
                            className="block w-full px-3 py-1.5 text-left text-sm hover:bg-primary/10"
                          >
                            <span className="font-medium">{s.ticker}</span>{" "}
                            <span className="text-muted-foreground">— {s.name}</span>
                          </button>
                        ))}
                      </div>
                    )}
                  </div>
                  <div className="mt-2 flex flex-wrap gap-1.5">
                    {customSymbols.length === 0 ? (
                      <p className="text-xs text-muted-foreground">
                        No stocks chosen yet — search above and click a result to add it.
                      </p>
                    ) : (
                      customSymbols.map((sym) => (
                        <span
                          key={sym}
                          className="flex items-center gap-1 rounded-full border border-primary/40 bg-primary/10 px-2 py-0.5 text-xs text-primary"
                        >
                          {sym}
                          <button
                            onClick={() => removeCustomSymbol(sym)}
                            className="ml-0.5 text-primary/70 hover:text-primary"
                            aria-label={`Remove ${sym}`}
                          >
                            ×
                          </button>
                        </span>
                      ))
                    )}
                  </div>
                </div>
              )}
            </div>
          )}

          <div>
            <Label>Trading timeframe</Label>
            <div className="mt-1.5 flex flex-wrap items-center gap-1.5 rounded-md border border-border bg-surface p-0.5 text-xs w-fit">
              {TIMEFRAME_OPTIONS.map((opt) => (
                <button
                  key={opt.value}
                  onClick={() => setTimeframe(opt.value)}
                  className={`rounded px-3 py-1.5 font-medium transition-colors ${timeframe === opt.value ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  {opt.label}
                </button>
              ))}
              <button
                onClick={() => setTimeframe("custom")}
                className={`rounded px-3 py-1.5 font-medium transition-colors ${timeframe === "custom" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
              >
                Custom
              </button>
            </div>
            {timeframe === "custom" && (
              <div className="mt-2 flex items-center gap-2">
                <span className="text-sm text-muted-foreground">Every</span>
                <Input
                  type="number"
                  min={2}
                  max={90}
                  value={customDaysText}
                  onChange={(e) => setCustomDaysText(e.target.value)}
                  className="w-20"
                />
                <span className="text-sm text-muted-foreground">trading days = one candle</span>
              </div>
            )}
            {timeframe !== "1day" && timeframe !== automation.timeframe && (
              <p className="mt-2 text-xs text-warning">
                A period-based setting this strategy uses (e.g. a "200-day" moving average) is
                reinterpreted in units of the new timeframe, not recalculated for it.
              </p>
            )}
          </div>
        </div>

        <div className="mt-6 flex justify-end gap-2 border-t border-border pt-4">
          <Button variant="ghost" size="sm" onClick={onClose} disabled={saving}>
            Cancel
          </Button>
          <Button size="sm" onClick={save} disabled={saveDisabled}>
            {saving ? "Saving…" : "Save changes"}
          </Button>
        </div>
      </div>
    </div>
  );
}
