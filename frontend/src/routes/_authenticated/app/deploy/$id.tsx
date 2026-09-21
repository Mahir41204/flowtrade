import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import {
  strategiesApi,
  brokersApi,
  automationsApi,
  watchlistApi,
  marketApi,
  riskApi,
  portfoliosApi,
} from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser, useIsAdmin, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_AI_RECOMMENDATIONS, FLAG_SINGLE_STOCK_FUTURES } from "@/lib/feature-flags";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { inr, pct } from "@/lib/format";
import { toast } from "sonner";
import { SIMULATED_BROKERS } from "@/lib/providers/broker/simulated";
import { Rocket, ShieldCheck, AlertTriangle, Sparkles } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/deploy/$id")({
  component: Deploy,
});

// Every broker code the Connect flow accepts, including both real adapters
// (Motilal Oswal, Upstox) alongside the simulated ones -- this page just
// needs a display name, not whether the adapter is real.
const ALL_BROKER_NAMES: Record<string, string> = {
  ...SIMULATED_BROKERS,
  motilal_oswal: "Motilal Oswal",
  upstox: "Upstox",
};

// Brokers with a real adapter -- the only ones "live" mode may route
// through (see engine.SymbolScoped-adjacent reasoning: offering a broker
// with no real PlaceOrder would clear the live-deploy gate and then fail
// every single order with ErrNotImplemented). Keep in sync with
// backend/internal/broker's real (non-stub) registrations.
const REAL_BROKER_CODES = new Set(["motilal_oswal", "upstox"]);

// Mirrors the exact bucket names GET /api/market/candles already resamples
// daily bars into for chart viewing (marketfeed.ResampleDaily) and
// engine.ValidateTimeframe accepts on the backend -- reusing the same set
// rather than inventing a parallel one.
const TIMEFRAME_OPTIONS = [
  { value: "1day", label: "Daily" },
  { value: "1week", label: "Weekly" },
  { value: "1month", label: "Monthly" },
  { value: "3month", label: "Quarterly" },
  { value: "6month", label: "Half-yearly" },
  { value: "1year", label: "Yearly" },
];

// The full set of client-side gates on the one button that starts a real
// automation -- extracted from the JSX (see the "Deploy"/"Go live" Button's
// disabled prop below) so this combination can be tested directly, without
// mounting the whole route (see tests/frontend/deploy-guard.test.ts). Every
// one of these is ALSO enforced server-side (CLAUDE.md's Risk Engine gate
// applies regardless of what this button does), so this function is a UX
// safeguard against a wasted round trip and a confusing error, not the
// actual safety boundary -- but a regression here would still mean "live"
// mode's deploy button silently stops blocking on e.g. an unconfirmed
// warning, which is worth catching before it ships.
export function isDeployDisabled(opts: {
  submitting: boolean;
  belowMin: boolean;
  customPoolEmpty: boolean;
  phoneUnverified: boolean;
  mode: string;
  brokerId: string | null | undefined;
  liveBlocked: boolean;
  liveConfirmed: boolean;
  /** A futures deploy must be paper -- guards the brief window before the
   * mode-pin effect runs. */
  isFutures?: boolean;
}): boolean {
  return (
    opts.submitting ||
    opts.belowMin ||
    opts.customPoolEmpty ||
    opts.phoneUnverified ||
    (!!opts.isFutures && opts.mode === "live") ||
    (opts.mode === "live" && (!opts.brokerId || opts.liveBlocked || !opts.liveConfirmed))
  );
}

function Deploy() {
  const { id } = Route.useParams();
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const qc = useQueryClient();
  const navigate = useNavigate();
  // Held as raw text, not a number: a controlled <input> bound directly to a
  // number snaps back to "0" the instant the field is cleared (Number("")
  // === 0), so the box can never sit empty while the user is mid-edit.
  // capital/dailyLoss/posSize below are the derived numbers everything else
  // in this component should keep reading.
  const [capitalText, setCapitalText] = useState("200000");
  const [mode, setMode] = useState<"paper" | "live">("paper");
  const [brokerId, setBrokerId] = useState<string>("");
  const [dailyLossText, setDailyLossText] = useState("3");
  const [posSizeText, setPosSizeText] = useState("15");
  // Three more risk controls, same family as dailyLoss/posSize above but each
  // scoped to THIS automation specifically rather than the whole portfolio:
  // positionCap additionally bounds a single position against this
  // automation's own capital (catches ATR-based sizing that can put an
  // individual position well past posSize's whole-account % once a large
  // account is split across several automations -- see
  // models.RiskSetting.MaxPositionPctOfCapital's own doc comment for the
  // live Breakout Rider case that motivated it), lotStopLoss force-exits a
  // single held lot at this loss regardless of what the strategy's own exit
  // rule says, and lotTakeProfit (added 2026-09-21) is its profit-side
  // mirror -- the user's explicit ask for a symmetric "how much profit"
  // barrier to go with the existing "how much loss" one. All three are
  // opt-in (0/blank = disabled) and, unlike dailyLoss/posSize, have no
  // account-wide default to seed from -- lotStopLoss starts at 8% as a sane
  // default; positionCap and lotTakeProfit start blank/disabled since no
  // single "right" cap or target applies across every automation and
  // strategy (a trend-following strategy that's designed to let winners run
  // would have its whole edge capped by a default-on take-profit).
  const [positionCapText, setPositionCapText] = useState("");
  const [lotStopLossText, setLotStopLossText] = useState("8");
  const [lotTakeProfitText, setLotTakeProfitText] = useState("");
  const capital = Number(capitalText) || 0;
  const dailyLoss = Number(dailyLossText) || 0;
  const posSize = Number(posSizeText) || 0;
  const positionCap = Number(positionCapText) || 0;
  const lotStopLoss = Number(lotStopLossText) || 0;
  const lotTakeProfit = Number(lotTakeProfitText) || 0;
  const [liveConfirmed, setLiveConfirmed] = useState(false);
  const [submitting, setSubmitting] = useState(false);
  // Which candidate pool THIS automation gets -- see engine.ResolveUniverse.
  // "all" is the default: most users have no watchlist opinion, and
  // confining a strategy to a shared, possibly-empty, possibly-belongs-to-a-
  // different-automation watchlist by default was the exact bug this
  // replaced. "watchlist" is the pre-2026-08 behavior for anyone who wants
  // it; "custom" lets this one deployment pick its own list.
  const [poolChoice, setPoolChoice] = useState<"all" | "watchlist" | "custom">("all");
  const [customSymbols, setCustomSymbols] = useState<string[]>([]);
  const [symbolSearch, setSymbolSearch] = useState("");
  // "equity" (default) or "futures" -- the Instrument toggle only renders when
  // the flag is on AND the strategy is futures-capable (see below).
  const [instrument, setInstrument] = useState<"equity" | "futures">("equity");
  // Which bar granularity this deployment's strategy signals are generated
  // from -- "1day" (the default) is the ONLY behavior that existed before
  // this control did. See models.Automation.Timeframe's own doc comment for
  // why a coarser choice REINTERPRETS a strategy's period-based parameters
  // rather than rescaling them.
  const [timeframe, setTimeframe] = useState("1day");
  const [customDaysText, setCustomDaysText] = useState("10");
  const customDays = Number(customDaysText) || 0;

  const { data: strategy } = useQuery({
    queryKey: ["strategy", id],
    queryFn: () => strategiesApi.getById(id),
  });

  // Seeds the two risk-control fields below from this user's OWN current
  // risk profile (see internal/risk.DefaultRiskSetting) instead of a fixed
  // guess -- every deployment was previously defaulting to the same 3%/15%
  // regardless of whether the account's actual profile was Conservative or
  // Aggressive. Applied once (the ref guard), not on every refetch, so it
  // seeds sensible starting values without clobbering an edit the user has
  // already made to these fields.
  const { data: riskSettings } = useQuery({
    queryKey: ["risk", user?.id],
    queryFn: () => riskApi.get(),
    enabled: !!user,
  });
  const appliedRiskDefaults = useRef(false);
  useEffect(() => {
    if (riskSettings && !appliedRiskDefaults.current) {
      appliedRiskDefaults.current = true;
      setDailyLossText(String(riskSettings.max_daily_loss_pct));
      setPosSizeText(String(riskSettings.max_position_pct));
    }
  }, [riskSettings]);

  const { data: shadowStatus } = useQuery({
    queryKey: ["shadow-status", id],
    queryFn: () => strategiesApi.shadowStatus(id),
    enabled: !!user,
  });

  // "Pairs well with this" -- see internal/recommend.SimilarTo. Same Phase 2
  // flag as the marketplace's "Recommended for you" row; this is the same
  // feature, just scoped to the one strategy being deployed.
  const canSeeRecommendations = useFeatureFlag(FLAG_AI_RECOMMENDATIONS);
  const { data: similarStrategies } = useQuery({
    queryKey: ["similar-strategies", id],
    queryFn: () => strategiesApi.similar(id),
    enabled: !!user && canSeeRecommendations,
  });
  // The backend applies a paper-track-record gate before "live" is reachable
  // (see automation.go's Create) -- this mirrors that status.
  const trackRecordBlocked = shadowStatus ? !shadowStatus.eligible_for_live : false;
  // SEBI algo-registration is waived for admins while live trading is
  // admin-only -- mirrors automation.go's Create/UpdateConfig, which skip
  // the check when role == "admin". A non-admin is blocked from live by
  // adminOnlyBlocked below regardless, so this only affects what the
  // requirements list shows the operator.
  const sebiBlocked =
    !isAdmin && (strategy ? strategy.sebi_registration_status !== "registered" : true);
  const kycBlocked = user ? user.kyc_status !== "verified" : true;
  // Backend enforces this independently (automation.go's Create) -- this is
  // UX only, so a non-admin doesn't get confused chasing KYC/SEBI/track-
  // record requirements for a mode they can't reach regardless.
  const adminOnlyBlocked = !isAdmin;
  const liveBlocked = adminOnlyBlocked || trackRecordBlocked || sebiBlocked || kycBlocked;

  const { data: brokers } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: async () => (await brokersApi.list()).filter((b) => b.status === "connected"),
    enabled: !!user,
  });

  // Real cash + open-position value read fresh from the connected broker(s)
  // -- the same figure GET /api/portfolios/live shows on the dashboard, and
  // the same one the backend validates allocated capital against for a live
  // deploy (committedCapitalExceedsPortfolio's live branch). Only fetched
  // once "live" is actually selected.
  const { data: livePortfolio } = useQuery({
    queryKey: ["portfolio-live", user?.id],
    queryFn: () => portfoliosApi.live(),
    enabled: !!user && mode === "live",
  });
  const liveAccountValue = livePortfolio ? livePortfolio.cash + livePortfolio.equity_value : null;
  const liveOverAllocated =
    mode === "live" &&
    livePortfolio != null &&
    livePortfolio.connections_included > 0 &&
    liveAccountValue != null &&
    capital > liveAccountValue;

  // The candidate pool this deployment will actually get -- mirrors
  // engine.ResolveUniverse on the backend, shown here so the answer to "which
  // stocks will this trade?" is visible before deploying rather than inferred
  // afterwards from the order book.
  const { data: watchlist } = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user,
  });

  // Fixed-sleeve strategies (Permanent Portfolio, Dual Momentum GEM, ...)
  // never consult a stock pool at all -- see engine.SymbolScoped's own doc
  // comment. Defaults to false (picker hidden) if this field is somehow
  // absent, since a shown-but-ignored picker is more misleading than a
  // missing one.
  const symbolScoped = strategy?.symbol_scoped ?? false;

  // NSE single-stock futures: shown only when the feature flag is on (admins
  // always) AND an admin has marked this strategy futures-capable. Futures is
  // paper-only for now, so selecting it pins the mode to Paper.
  const canUseFutures = useFeatureFlag(FLAG_SINGLE_STOCK_FUTURES);
  const supportsFutures = strategy?.supports_futures ?? false;
  const futuresAvailable = symbolScoped && canUseFutures && supportsFutures;
  const isFutures = futuresAvailable && instrument === "futures";
  // Matches config.FuturesMinCapital's default -- a display hint only; the
  // server floors capital to its real configured value regardless.
  const FUTURES_MIN_CAPITAL = 300000;

  useEffect(() => {
    if (isFutures && mode !== "paper") setMode("paper");
  }, [isFutures, mode]);
  useEffect(() => {
    // An equity pool's tickers aren't valid futures tickers and vice versa.
    setCustomSymbols([]);
    setSymbolSearch("");
  }, [instrument]);

  // Searchable source for the custom-pool picker -- the same tracked
  // universe ResolveUniverse itself validates against server-side. Equity
  // strategies read the cash universe; a futures deploy reads the "-FUT"
  // catalog instead.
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
  const customPoolEmpty = symbolScoped && poolChoice === "custom" && customSymbols.length === 0;
  // Backend gate is handlers.phoneNotVerified -- the same check blocks
  // Create for every deploy regardless of mode. Surfaced here as a
  // persistent, always-visible reason rather than only a toast after a
  // failed submit: a first-time user who fills out this whole form and
  // clicks Deploy has no way to know it silently failed once the toast
  // fades, and is left looking at the exact same form with no automation
  // created -- exactly the "I clicked it and nothing happened" complaint
  // this was built to fix.
  const phoneUnverified = !user?.phone_verified;

  async function submit() {
    if (!user || !strategy) return;
    setSubmitting(true);
    try {
      await automationsApi.create({
        strategy_id: strategy.id,
        broker_connection_id: mode === "live" ? brokerId || null : null,
        mode: isFutures ? "paper" : mode,
        capital,
        risk_config: {
          max_daily_loss_pct: dailyLoss,
          max_position_pct: posSize,
          max_position_pct_of_capital: positionCap,
          lot_stop_loss_pct: lotStopLoss,
          lot_take_profit_pct: lotTakeProfit,
        },
        // Fixed-sleeve strategies ignore this server-side regardless, but
        // send "all" rather than the raw pool choice so their request body
        // doesn't carry a "custom"/"watchlist" value that would never apply.
        universe_mode: symbolScoped ? poolChoice : "all",
        symbols: symbolScoped && poolChoice === "custom" ? customSymbols : undefined,
        timeframe,
        custom_timeframe_days: timeframe === "custom" ? customDays : undefined,
        instrument_type: isFutures ? "futures" : "equity",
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

  const effectiveMinCapital = isFutures
    ? Math.max(Number(strategy.min_capital), FUTURES_MIN_CAPITAL)
    : Number(strategy.min_capital);
  const belowMin = capital < effectiveMinCapital;

  return (
    <>
      <PageHeader
        title={`Deploy · ${strategy.name}`}
        subtitle="Configure capital, execution mode, and risk limits."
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
          <div className="space-y-6 lg:col-span-2">
            <Section title="Capital">
              <div className="grid gap-4 p-5 md:grid-cols-2">
                <div>
                  <Label>Allocated capital (INR)</Label>
                  <Input
                    type="number"
                    value={capitalText}
                    min={effectiveMinCapital}
                    onChange={(e) => setCapitalText(e.target.value)}
                    className={`mt-1.5 ${belowMin ? "border-destructive focus-visible:ring-destructive" : ""}`}
                  />
                  <p
                    className={`mt-1 text-xs ${belowMin ? "font-medium text-destructive" : "text-muted-foreground"}`}
                  >
                    {belowMin
                      ? `Below the minimum -- raise to at least ${inr(effectiveMinCapital)} to deploy${isFutures ? " (a single futures lot is often several lakh)" : ""}.`
                      : `Min for this ${isFutures ? "futures deploy" : "strategy"}: ${inr(effectiveMinCapital)}`}
                  </p>
                  {mode === "live" && livePortfolio && livePortfolio.connections_included > 0 && (
                    <p
                      className={`mt-1 text-xs ${liveOverAllocated ? "font-medium text-destructive" : "text-muted-foreground"}`}
                    >
                      {liveOverAllocated
                        ? `Only ${inr(liveAccountValue ?? 0)} available in your broker account -- lower the capital or add funds before deploying.`
                        : `Available in your broker account: ${inr(livePortfolio.cash)}${
                            livePortfolio.equity_value > 0
                              ? ` · ${inr(livePortfolio.equity_value)} in open positions`
                              : ""
                          }`}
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
                      disabled={liveBlocked || isFutures}
                      title={
                        isFutures
                          ? "Single-stock futures are paper-only right now"
                          : adminOnlyBlocked
                            ? "Live trading is admin-only right now"
                            : liveBlocked
                              ? "See the requirements below"
                              : undefined
                      }
                      className={`rounded-md border px-3 py-2 text-sm disabled:cursor-not-allowed disabled:opacity-50 ${mode === "live" ? "border-destructive bg-destructive/10 text-destructive" : "border-border bg-surface"}`}
                    >
                      Live
                    </button>
                  </div>
                  {mode === "live" && adminOnlyBlocked && (
                    <p className="mt-1.5 text-xs text-warning">
                      Live trading is limited to platform administrators while it's being verified
                      end-to-end. Paper remains fully available in the meantime.
                    </p>
                  )}
                  {mode === "live" && !adminOnlyBlocked && liveBlocked && (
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
                          - not yet SEBI algo-registered (status:{" "}
                          {strategy?.sebi_registration_status}) -- an admin must mark it
                          "registered" first
                        </li>
                      )}
                      {kycBlocked && (
                        <li>- your KYC isn't verified yet -- submit it on the Settings page</li>
                      )}
                    </ul>
                  )}
                </div>
              </div>
            </Section>

            {mode === "live" && (
              <Section title="Broker">
                <div className="p-5">
                  {(() => {
                    // "live" needs an adapter that can actually reach a real
                    // exchange -- Motilal Oswal and Upstox today (see
                    // REAL_BROKER_CODES). Offering a stub broker here would
                    // just mean every order fails at PlaceOrder with
                    // ErrNotImplemented.
                    const eligible = (brokers ?? []).filter((b) => REAL_BROKER_CODES.has(b.broker));
                    return eligible.length === 0 ? (
                      <p className="text-sm text-muted-foreground">
                        No connected real (Motilal Oswal/Upstox) brokers.{" "}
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
                      unattended, checking roughly once a minute -- no confirmation per trade. Every
                      order still passes through the Risk Engine (exposure, correlation, volatility,
                      and your risk controls below), but real fills can differ from what's shown
                      here, and a rejected/failed order is possible just like on the Manual Trade
                      page. Stop-losses (where this strategy uses one) are evaluated by the engine
                      on that same roughly-once-a-minute check, not placed as a resting stop order
                      at your broker -- a fast intraday move or an overnight gap can pass the stop
                      level before the next check runs.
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

            {futuresAvailable && (
              <Section
                title="Instrument"
                subtitle="Trade the cash stock, or its NSE single-stock futures contract."
              >
                <div className="space-y-3 p-5">
                  <div className="flex items-center rounded-md border border-border bg-surface p-0.5 text-xs w-fit">
                    <button
                      onClick={() => setInstrument("equity")}
                      className={`rounded px-3 py-1.5 font-medium transition-colors ${instrument === "equity" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                    >
                      Equity (cash)
                    </button>
                    <button
                      onClick={() => setInstrument("futures")}
                      className={`rounded px-3 py-1.5 font-medium transition-colors ${instrument === "futures" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                    >
                      Futures
                    </button>
                  </div>
                  {isFutures && (
                    <p className="rounded-md border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-muted-foreground">
                      Futures paper trading models the <strong>full contract value</strong> (price ×
                      lot size × lots) as cash — no SPAN margin, no leverage, no daily
                      mark-to-market. Long-only. Evaluated once per day on NSE end-of-day settlement
                      prices, and available in <strong>paper mode only</strong> for now.
                    </p>
                  )}
                </div>
              </Section>
            )}

            <Section
              title={
                isFutures ? "Futures this strategy can trade" : "Stocks this strategy can trade"
              }
              subtitle="The candidate pool it ranks over. Which of these it actually buys is the strategy's own decision, made on its criteria."
            >
              <div className="p-5">
                {!symbolScoped ? (
                  <p className="text-sm text-muted-foreground">
                    {strategy.name} trades a fixed set of instruments on its own rules (an index
                    fund/gold/cash-style sleeve) rather than ranking over a stock pool -- your
                    watchlist and the picker below don't apply to it.
                  </p>
                ) : (
                  <>
                    <div className="flex items-center rounded-md border border-border bg-surface p-0.5 text-xs w-fit">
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
                        Choose stocks for this automation
                      </button>
                    </div>

                    {poolChoice === "all" ? (
                      <div className="mt-3 flex items-start gap-2 rounded-md border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                        <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                        <p>
                          Ranks over the entire tracked universe
                          {symbolMeta ? ` (${symbolMeta.length} stocks)` : ""} every tick. Spreading
                          one automation's capital across that many candidates usually means small,
                          thinly-sized positions and more orders rejected for want of capital --
                          which tends to hurt realized profit rather than help it. Narrowing to your{" "}
                          <button
                            onClick={() => setPoolChoice("watchlist")}
                            className="underline hover:no-underline"
                          >
                            watchlist
                          </button>{" "}
                          or a{" "}
                          <button
                            onClick={() => setPoolChoice("custom")}
                            className="underline hover:no-underline"
                          >
                            custom list
                          </button>{" "}
                          usually concentrates capital into fewer, larger, more meaningful
                          positions.
                        </p>
                      </div>
                    ) : poolChoice === "watchlist" ? (
                      <div className="mt-3">
                        {watchlist === undefined ? (
                          <p className="text-sm text-muted-foreground">Loading your watchlist…</p>
                        ) : watchlist.length > 0 ? (
                          <>
                            <p className="text-sm">
                              Confined to the{" "}
                              <span className="font-medium">
                                {watchlist.length} stocks on your watchlist
                              </span>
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
                              Shared across every automation that uses "My watchlist" -- switch to
                              "Choose stocks for this automation" above to give just this one its
                              own list instead.
                            </p>
                          </>
                        ) : (
                          <div className="flex items-start gap-2 rounded-md border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                            <p>
                              Your watchlist is empty, so this falls back to the entire tracked
                              universe{symbolMeta ? ` (${symbolMeta.length} stocks)` : ""} -- the
                              same effect as "All tracked stocks" above.{" "}
                              <a href="/app/watchlist" className="underline">
                                Add stocks to your watchlist
                              </a>{" "}
                              or choose a list for just this automation above.
                            </p>
                          </div>
                        )}
                      </div>
                    ) : (
                      <div className="mt-3">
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
                        <div className="mt-3 flex flex-wrap gap-1.5">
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
                        <p className="mt-3 text-xs text-muted-foreground">
                          Confined to exactly these stocks for this automation only -- your shared
                          watchlist and any other automation you've deployed are unaffected.
                        </p>
                      </div>
                    )}
                  </>
                )}
              </div>
            </Section>

            <Section
              title="Trading timeframe"
              subtitle="Which bar this strategy's rules read -- e.g. gold on a weekly chart instead of daily."
            >
              <div className="p-5">
                <div className="flex flex-wrap items-center gap-1.5 rounded-md border border-border bg-surface p-0.5 text-xs w-fit">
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
                  <div className="mt-3 flex items-center gap-2">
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

                {timeframe === "1day" ? (
                  <p className="mt-3 text-xs text-muted-foreground">
                    Reads the daily chart -- the same behavior every strategy has always had.
                  </p>
                ) : (
                  <div className="mt-3 flex items-start gap-2 rounded-md border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                    <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0" />
                    <p>
                      This strategy's rules will read{" "}
                      {timeframe === "custom"
                        ? `candles built from every ${customDays} trading days`
                        : `${TIMEFRAME_OPTIONS.find((o) => o.value === timeframe)?.label.toLowerCase()} candles`}{" "}
                      instead of daily ones. Any period-based setting it uses (e.g. a "200-day"
                      moving average) is interpreted in units of THIS timeframe, not recalculated
                      for it -- the same way switching a chart from daily to weekly changes what a
                      "200" moving average means without changing the number 200. Orders still fill
                      at today's real price regardless of timeframe; only signal generation is
                      affected.
                    </p>
                  </div>
                )}
              </div>
            </Section>

            <Section
              title="Risk controls"
              subtitle={`Pre-filled from your account's "${riskSettings?.risk_profile ?? "balanced"}" risk profile -- narrow either further for just this automation.`}
            >
              <div className="grid gap-4 p-5 md:grid-cols-2">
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
                    A tighter, automation-scoped version of "Max single position" above -- caps one
                    position against only this automation's own capital, not the whole portfolio.
                    Catches sizing that can otherwise land well past the whole-portfolio limit once
                    a large account is split across several automations. Leave blank to skip.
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
                    Force-closes any single held position once it's down this much from your buy
                    price, checked every tick regardless of what the strategy's own exit rule says.
                    Independent of "Max daily loss" above, which limits the whole account's loss for
                    the day rather than any one position. Set to 0 to disable.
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
                    The profit-side mirror of the stop-loss above: force-closes any single held
                    position once it's up this much from your buy price, locking in the gain instead
                    of leaving it to the strategy's own exit rule. Leave blank to let winners run
                    uncapped -- some strategies are specifically designed to do that, so this stays
                    off by default rather than picking a target for you.
                  </p>
                </div>
              </div>
            </Section>
          </div>

          <div className="space-y-4">
            {canSeeRecommendations && similarStrategies && similarStrategies.length > 0 && (
              <div className="rounded-xl border border-border bg-card p-5">
                <p className="text-xs uppercase tracking-widest text-muted-foreground">
                  Pairs well with this
                </p>
                <div className="mt-3 space-y-3">
                  {similarStrategies.slice(0, 3).map((s) => (
                    <div key={s.id} className="rounded-lg border border-border bg-surface p-3">
                      <div className="flex items-center gap-1.5 text-[10px] uppercase tracking-widest text-muted-foreground">
                        <Sparkles className="h-3 w-3 text-primary" /> {s.reason}
                      </div>
                      <p className="mt-1 text-sm font-medium">{s.name}</p>
                      <p className="mt-0.5 line-clamp-2 text-xs text-muted-foreground">
                        {s.description}
                      </p>
                      <Link to="/app/deploy/$id" params={{ id: s.id }}>
                        <Button variant="outline" size="sm" className="mt-2 w-full">
                          View &amp; deploy
                        </Button>
                      </Link>
                    </div>
                  ))}
                </div>
              </div>
            )}
            <div className="rounded-xl border border-border bg-card p-5">
              <p className="text-xs uppercase tracking-widest text-muted-foreground">Summary</p>
              <div className="mt-4 space-y-3 text-sm">
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Strategy</span>
                  <span>{strategy.name}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Strategy risk</span>
                  <span className="capitalize">
                    {strategy.risk_level}
                    {strategy.stats.max_dd != null
                      ? ` · ${pct(strategy.stats.max_dd, 1, false)} max DD`
                      : ""}
                  </span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Mode</span>
                  <span className="capitalize">{mode}</span>
                </div>
                <div className="flex justify-between">
                  <span className="text-muted-foreground">Timeframe</span>
                  <span>
                    {timeframe === "custom"
                      ? `Every ${customDays} days`
                      : TIMEFRAME_OPTIONS.find((o) => o.value === timeframe)?.label}
                  </span>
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
                {symbolScoped && (
                  <div className="flex justify-between">
                    <span className="text-muted-foreground">Stock pool</span>
                    <span>
                      {poolChoice === "all"
                        ? "All tracked stocks"
                        : poolChoice === "watchlist"
                          ? "My watchlist"
                          : `${customSymbols.length} chosen for this automation`}
                    </span>
                  </div>
                )}
              </div>
              {customPoolEmpty && (
                <p className="mt-3 text-xs text-warning">
                  Choose at least one stock above, or switch back to "My watchlist".
                </p>
              )}
              {phoneUnverified && (
                <p className="mt-3 flex items-center gap-1.5 text-xs text-warning">
                  <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                  Verify your phone number before deploying.{" "}
                  <Link to="/app/settings" className="font-medium underline underline-offset-2">
                    Go to Settings
                  </Link>
                </p>
              )}
              <Button
                onClick={submit}
                disabled={isDeployDisabled({
                  submitting,
                  belowMin,
                  customPoolEmpty,
                  phoneUnverified,
                  mode,
                  brokerId,
                  liveBlocked,
                  liveConfirmed,
                  isFutures,
                })}
                className={`mt-6 w-full text-primary-foreground ${mode === "live" ? "bg-destructive hover:bg-destructive/90" : "gradient-primary"}`}
              >
                <Rocket className="mr-2 h-4 w-4" />{" "}
                {submitting
                  ? "Deploying…"
                  : mode === "live"
                    ? "Deploy with real money"
                    : "Deploy automation"}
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
