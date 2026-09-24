import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  portfoliosApi,
  positionsApi,
  automationsApi,
  tradesApi,
  notificationsApi,
  watchlistApi,
  marketApi,
  riskApi,
  authApi,
} from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_SINGLE_STOCK_FUTURES } from "@/lib/feature-flags";
import { useMarketOpen } from "@/lib/use-market-status";
import { PageHeader, PageBody, StatCard, Section, Empty } from "@/components/rf/primitives";
import { Side, PnL } from "@/components/rf/badges";
import { Skeleton } from "@/components/ui/skeleton";
import { inr, pct, relTime, dateTime, dateOnly, price, IST_TIME_ZONE } from "@/lib/format";
import {
  AreaChart,
  Area,
  ResponsiveContainer,
  PieChart,
  Pie,
  Cell,
  Tooltip,
  XAxis,
  YAxis,
} from "recharts";
import { LivePriceSpark } from "@/components/rf/charts-lazy";
import {
  ArrowRight,
  Bot,
  ShieldCheck,
  TrendingUp,
  Star,
  Wallet,
  Moon,
  Sun,
  LogOut,
  HelpCircle,
} from "lucide-react";
import { useTheme } from "@/lib/theme";
import { WelcomeGuide } from "@/components/rf/welcome-guide";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import { cn } from "@/lib/utils";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/")({
  component: Dashboard,
});

// The trading engine now runs autonomously server-side (Go), ticking every
// 8 seconds regardless of whether this tab is open. Polling at the same
// cadence is what replaces the old Supabase realtime subscription here.
const ENGINE_TICK_MS = 8000;

// Persisted per-browser, same convention as lib/theme.ts -- a UI preference,
// not account data. Gates only the AUTOMATIC first-visit popup; the "?"
// button below always opens WelcomeGuide regardless of this flag.
const WELCOME_SEEN_KEY = "rf-welcome-guide-seen";

function hasSeenWelcome(): boolean {
  try {
    return localStorage.getItem(WELCOME_SEEN_KEY) === "1";
  } catch {
    return false;
  }
}

function markWelcomeSeen() {
  try {
    localStorage.setItem(WELCOME_SEEN_KEY, "1");
  } catch {
    // Storage unavailable -- the popup just reappears next visit, harmless.
  }
}

// The dashboard shows ONE book at a time.
//
// It used to sum cash across every portfolio and equity across every position
// into a single "Portfolio value", so a paper book and a live book were
// added together into a number that described neither -- while the equity
// curve directly beneath it, labelled "Paper portfolio", was drawn from both
// modes' snapshots interleaved by timestamp and visibly zig-zagged between
// them. Positions now carry a mode and the API can filter on it.
//
// "live" is a structurally different book: paper is a row this app's own
// ledger owns (internal/ledger), but a live position is never stored
// locally at all (CLAUDE.md's rule -- broker-derived, never assumed) -- so
// portfoliosApi.live() reads it fresh from the connected broker on every
// call instead of the local /api/portfolios + /api/positions pair paper
// uses. See the bookCash/bookPositions unification below.
type BookMode = "paper" | "live";

function bookModeLabel(m: BookMode): string {
  return m === "paper" ? "Paper" : "Live";
}

// Exported so this validation -- the only thing standing between a blank/
// zero/negative deposit and a wasted round trip to portfoliosApi.deposit --
// can be tested directly (see tests/frontend/deposit-validation.test.ts).
// Takes the raw input string, same shape as the controlled <Input>'s value
// below, rather than a pre-parsed number: a blank field must NOT show an
// error (the user hasn't finished typing yet), which only the raw string
// distinguishes from an explicit "0".
export function isValidDepositAmount(raw: string): boolean {
  if (raw.trim() === "") return false;
  const n = Number(raw);
  return Number.isFinite(n) && n > 0;
}

function Dashboard() {
  const { user } = useAuthUser();
  const { isOpen: marketOpen, reason: marketClosedReason } = useMarketOpen();
  const qc = useQueryClient();
  const navigate = useNavigate();
  const [mode, setMode] = useState<BookMode>("paper");
  const [theme, setTheme] = useTheme();

  // Starts closed (matching SSR, which has no localStorage) and opens
  // itself post-mount on a first-ever visit -- same hydration-safety
  // pattern as the theme toggle, just without a pre-hydration script since
  // a popup appearing a beat after paint is a low-stakes, one-time cost.
  // The "?" button in the header actions below always opens this too,
  // regardless of whether the auto-popup already fired.
  const [welcomeOpen, setWelcomeOpen] = useState(false);
  useEffect(() => {
    if (!hasSeenWelcome()) {
      setWelcomeOpen(true);
      markWelcomeSeen();
    }
  }, []);

  // Duplicates portal-shell.tsx's own signOut -- the sidebar's sign-out
  // stays put (it's still the primary, always-reachable one); this is an
  // additional top-right shortcut specifically for the dashboard, not a
  // replacement, so both call the same authApi.logout() independently
  // rather than threading a callback down from the shell.
  async function signOut() {
    authApi.logout();
    toast.success("Signed out");
    navigate({ to: "/" });
  }

  // Add-funds dialog. Exists because registration seeds the paper
  // portfolio at zero cash on purpose (no fabricated demo balance) -- so
  // without this there was no path to a fundable account short of editing
  // the database directly. See backend's ledger.Deposit for why "live"
  // isn't an option here: that book's cash comes from the connected
  // broker, never from this app's own ledger.
  const [depositOpen, setDepositOpen] = useState(false);
  const [depositAmount, setDepositAmount] = useState("");
  const [depositing, setDepositing] = useState(false);
  const depositError =
    depositAmount.trim() !== "" && !isValidDepositAmount(depositAmount)
      ? "Enter an amount greater than zero"
      : null;

  async function addFunds() {
    if (mode === "live") return; // the trigger button is hidden for this mode; belt-and-braces
    if (!isValidDepositAmount(depositAmount)) {
      toast.error("Enter an amount greater than zero");
      return;
    }
    const amount = Number(depositAmount);
    setDepositing(true);
    try {
      await portfoliosApi.deposit(mode, amount);
      qc.invalidateQueries({ queryKey: ["portfolios"] });
      qc.invalidateQueries({ queryKey: ["portfolio-history"] });
      // Otherwise the "return since inception" delta briefly shows the
      // deposit itself as profit until the next unrelated refetch or a
      // reload -- this key's prefix doesn't match either invalidation
      // above, so it needs its own.
      qc.invalidateQueries({ queryKey: ["portfolio-deposits-since"] });
      toast.success(`${inr(amount)} added to your ${bookModeLabel(mode).toLowerCase()} account`);
      setDepositOpen(false);
      setDepositAmount("");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to add funds");
    } finally {
      setDepositing(false);
    }
  }

  const isLive = mode === "live";

  const portfolios = useQuery({
    queryKey: ["portfolios", user?.id],
    queryFn: () => portfoliosApi.list(),
    enabled: !!user,
  });
  // Structurally empty for mode "live" (no Position row is ever written for
  // it -- see the BookMode doc comment), so skip the request entirely there.
  const positions = useQuery({
    queryKey: ["positions", user?.id, mode],
    queryFn: () => positionsApi.list({ mode }),
    enabled: !!user && !isLive,
  });
  const live = useQuery({
    queryKey: ["portfolio-live", user?.id],
    queryFn: () => portfoliosApi.live(),
    enabled: !!user && isLive,
    refetchInterval: marketOpen ? ENGINE_TICK_MS : false,
  });
  const automations = useQuery({
    queryKey: ["automations", user?.id],
    queryFn: () => automationsApi.list(),
    enabled: !!user,
    refetchInterval: marketOpen ? ENGINE_TICK_MS : false,
  });
  const trades = useQuery({
    queryKey: ["trades", "recent", user?.id, mode],
    queryFn: () => tradesApi.list({ limit: 6, mode }),
    enabled: !!user,
    refetchInterval: marketOpen ? ENGINE_TICK_MS : false,
  });
  // Wider window than the "recent trades" list above, purely to compute a
  // real "today's P/L" from actual fills -- see pnlToday below. Not
  // rendered directly.
  const todaysTrades = useQuery({
    queryKey: ["trades", "today", user?.id, mode],
    queryFn: () => tradesApi.list({ limit: 200, mode }),
    enabled: !!user,
    refetchInterval: marketOpen ? ENGINE_TICK_MS : false,
  });
  const risk = useQuery({
    queryKey: ["risk", user?.id],
    queryFn: () => riskApi.get(),
    enabled: !!user,
  });
  const notifications = useQuery({
    queryKey: ["notifications", "recent", user?.id],
    queryFn: () => notificationsApi.list(),
    enabled: !!user,
    refetchInterval: ENGINE_TICK_MS,
  });
  // No history exists for "live" either -- equity snapshots are only ever
  // written for the local paper ledger (see engine.snapshotEquity).
  const history = useQuery({
    queryKey: ["portfolio-history", user?.id, mode],
    queryFn: () => portfoliosApi.history({ mode }),
    enabled: !!user && !isLive,
  });
  // Scoped to "since the oldest visible equity snapshot," not all-time --
  // that snapshot can itself postdate an earlier deposit (nothing snapshots
  // a portfolio at registration, only later activity does), so an all-time
  // total would double-subtract a deposit already baked into oldestEquity
  // below. See handlers.PortfolioHandler.GetDepositsSince's own doc comment.
  const oldestHistoryTs = history.data?.[0]?.ts;
  const depositsSinceOldest = useQuery({
    queryKey: ["portfolio-deposits-since", user?.id, mode, oldestHistoryTs],
    queryFn: () => portfoliosApi.depositsSince(mode, oldestHistoryTs!),
    enabled: !!user && !isLive && !!oldestHistoryTs,
  });
  const watchlist = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user,
  });
  const watchlistSymbols = (watchlist.data ?? []).slice(0, 4).map((w) => w.symbol);
  const watchlistQuotes = useQuery({
    queryKey: ["watchlist-quotes-dash", watchlistSymbols.join(",")],
    queryFn: () => marketApi.quotes(watchlistSymbols),
    enabled: watchlistSymbols.length > 0,
    refetchInterval: marketOpen ? 15_000 : false,
  });

  // Real sector metadata + live prices for every held position -- both feed
  // the allocation chart AND the headline "Portfolio value" below, so the
  // two numbers agree with each other instead of one being live and the
  // other stale.
  const symbolMeta = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000, // static metadata, no need to refetch often
  });
  // A held futures position's sector never resolved against the equity-only
  // symbolMeta list above, so it fell through to "Other" regardless of its
  // real sector. Same gate as the deploy page/watchlist/manual trade.
  const canUseFutures = useFeatureFlag(FLAG_SINGLE_STOCK_FUTURES);
  const futuresSymbolMeta = useQuery({
    queryKey: ["market-futures-symbols"],
    queryFn: () => marketApi.futuresSymbols(),
    enabled: !!user && canUseFutures,
    staleTime: 60 * 60_000,
  });
  const allSymbolMeta = futuresSymbolMeta.data
    ? [...(symbolMeta.data ?? []), ...futuresSymbolMeta.data]
    : symbolMeta.data;
  // Not needed for "live" -- portfoliosApi.live() already returns each
  // position's LTP straight from the broker, no separate quote call needed.
  const positionSymbols = [...new Set((positions.data ?? []).map((p) => p.symbol))];
  const positionQuotes = useQuery({
    queryKey: ["position-quotes-dash", positionSymbols.join(",")],
    queryFn: () => marketApi.quotes(positionSymbols),
    enabled: !isLive && positionSymbols.length > 0,
    refetchInterval: marketOpen ? 15_000 : false,
  });

  const runningAutomations = (automations.data ?? []).filter((a) => a.status === "running");
  const recentNotifications = (notifications.data ?? []).slice(0, 5);

  // Capital assigned to a running automation is a target ceiling that
  // sizing is capped at, not a segregated reservation -- every automation
  // in a mode draws from that mode's ONE shared cash pool (see
  // handlers.automation.go's Create doc comment). That's exactly why
  // "Portfolio value" alone reads as confusing: it's cash+equity together,
  // with no way to see how much of it strategies are targeting versus what's
  // still genuinely free. Scoped to the selected book only -- an automation
  // running in a different mode has no claim on this one's cash.
  const capitalCommitted = runningAutomations
    .filter((a) => a.mode === mode)
    .reduce((sum, a) => sum + Number(a.capital), 0);

  // Unifies the two structurally different sources behind one shape so
  // everything below (equity, unrealized P/L, allocation) is computed once
  // rather than branching per mode -- paper reads this app's own
  // ledger (positions + a local Portfolio.cash row); "live" reads
  // portfoliosApi.live(), which has no local row at all (see the BookMode
  // doc comment) and already carries each position's LTP from the broker
  // directly, so it needs no separate quote lookup.
  const bookPositions: Array<{ symbol: string; qty: number; avgCost: number }> = isLive
    ? (live.data?.positions ?? []).map((p) => ({
        symbol: p.symbol,
        qty: p.qty,
        avgCost: p.avg_cost,
      }))
    : (positions.data ?? []).map((p) => ({
        symbol: p.symbol,
        qty: Number(p.qty),
        avgCost: Number(p.avg_cost),
      }));

  // Live price per position, falling back to cost basis only when no quote
  // has come back yet (first render, or a symbol outside the tracked
  // universe) -- not a fabricated price, just "best known so far."
  function livePriceFor(symbol: string, fallback: number): number {
    if (isLive) {
      const p = live.data?.positions.find((p) => p.symbol === symbol);
      return p && p.ltp > 0 ? p.ltp : fallback;
    }
    return positionQuotes.data?.[symbol]?.price ?? fallback;
  }
  const liveEquity = bookPositions.reduce(
    (sum, p) => sum + p.qty * livePriceFor(p.symbol, p.avgCost),
    0,
  );
  // One mode's cash, not every mode's summed together.
  const currentPortfolio = (portfolios.data ?? []).find((p) => p.mode === mode);
  const totalCash = isLive ? (live.data?.cash ?? 0) : Number(currentPortfolio?.cash ?? 0);
  const totalValue = totalCash + liveEquity;
  const costBasis = bookPositions.reduce((sum, p) => sum + p.qty * p.avgCost, 0);
  const unrealized = liveEquity - costBasis;

  // Return % needs a real starting point -- the oldest recorded equity
  // snapshot, not an invented constant. With no history yet, there's
  // nothing honest to show, so the delta is simply omitted (see StatCard
  // below) rather than showing a return against a made-up baseline.
  // Filtered server-side now (see portfoliosApi.history), which also caps
  // how much history a long-lived account ships on every dashboard load.
  const modeHistory = history.data ?? [];
  const oldestEquity = modeHistory.length > 0 ? Number(modeHistory[0].equity) : null;
  // Deposited cash (paper only -- "live" can't be deposited into, see
  // ledger.Deposit) raises totalValue with nothing else to explain it, so a
  // plain (current - oldest) delta reads a deposit as trading profit.
  const totalDeposited = isLive ? 0 : (depositsSinceOldest.data?.total_deposited ?? 0);
  const totalReturnPct =
    oldestEquity && oldestEquity > 0
      ? ((totalValue - oldestEquity - totalDeposited) / oldestEquity) * 100
      : null;

  // Real realized P/L from today's actual fills, not a random number.
  // Unrealized (mark-to-market) swing isn't included -- Trade.pnl is only
  // populated on a closing (sell) trade, matching how the rest of the app
  // reports P/L (see paper.tsx, trades.tsx).
  //
  // "Today" means the IST trading day, not the viewer's own device
  // timezone -- toDateString() compares in local time, so a user whose
  // browser/OS clock isn't set to IST would see trades near midnight IST
  // silently included or excluded. dateOnly() pins IST the same way every
  // other absolute-time display in this app already does (see its own doc
  // comment in lib/format.ts).
  const todayStr = dateOnly(new Date());
  const pnlToday = (todaysTrades.data ?? [])
    .filter((t) => dateOnly(t.executed_at) === todayStr)
    .reduce((sum, t) => sum + Number(t.pnl), 0);

  // allocation by sector, using the same live prices as totalValue above
  const positionsBySector = bookPositions.reduce<Record<string, number>>((acc, p) => {
    const sector = allSymbolMeta?.find((s) => s.ticker === p.symbol)?.sector ?? "Other";
    acc[sector] = (acc[sector] ?? 0) + p.qty * livePriceFor(p.symbol, p.avgCost);
    return acc;
  }, {});
  const allocData = Object.entries(positionsBySector).map(([name, value]) => ({ name, value }));
  const colors = [
    "oklch(0.78 0.13 170)",
    "oklch(0.72 0.15 220)",
    "oklch(0.78 0.14 90)",
    "oklch(0.68 0.2 300)",
    "oklch(0.72 0.18 30)",
  ];

  // Real history only -- no fabricated fallback curve. A thin or empty
  // series just renders thin/empty (see the Empty state below) rather than
  // being papered over with an invented growth line.
  // Scoped to the selected mode -- see BookMode. The x label carries the date
  // as well as the time, since the series routinely spans several days and
  // time-only labels repeat.
  const equityCurve = modeHistory.map((h) => ({
    ts: new Date(h.ts).toLocaleString("en-IN", {
      timeZone: IST_TIME_ZONE,
      day: "2-digit",
      month: "short",
      hour: "2-digit",
      minute: "2-digit",
    }),
    v: Number(h.equity),
  }));

  return (
    <>
      <PageHeader
        title={`Welcome back${user?.full_name ? `, ${user.full_name.split(" ")[0]}` : ""}`}
        subtitle="Here's what your engine did while you were away."
        actions={
          <>
            {/* Which book everything below describes. Previously there was no
                such choice and the two were silently added together. Shown
                to every user, not just admins: "live" deployment/trading
                itself is still gated elsewhere (automation.go's Create,
                manual_trade.go's placeViaBroker) while that's being rolled
                out, but the toggle merely picks which book's numbers this
                dashboard shows -- a non-admin who can't deploy live yet just
                sees an empty live book, which is correct, not confusing. */}
            <div className="flex items-center rounded-md border border-border bg-surface p-0.5 text-xs">
              {(["paper", "live"] as const).map((m) => (
                <button
                  key={m}
                  onClick={() => setMode(m)}
                  className={`rounded px-3 py-1.5 font-medium transition-colors ${
                    mode === m
                      ? "bg-primary/10 text-primary"
                      : "text-muted-foreground hover:text-foreground"
                  }`}
                >
                  {bookModeLabel(m)}
                </button>
              ))}
            </div>
            <Button
              variant="outline"
              size="icon"
              className="h-8 w-8 shrink-0"
              onClick={() => setWelcomeOpen(true)}
              aria-label="Getting started guide"
              title="Getting started guide"
            >
              <HelpCircle className="h-4 w-4" />
            </Button>
            <Button
              variant="outline"
              size="icon"
              className="h-8 w-8 shrink-0"
              onClick={() => setTheme(theme === "dark" ? "light" : "dark")}
              aria-label={theme === "dark" ? "Switch to light mode" : "Switch to dark mode"}
            >
              {theme === "dark" ? <Sun className="h-4 w-4" /> : <Moon className="h-4 w-4" />}
            </Button>
            <Button
              variant="outline"
              size="icon"
              className="h-8 w-8 shrink-0"
              onClick={signOut}
              aria-label="Sign out"
              title="Sign out"
            >
              <LogOut className="h-4 w-4" />
            </Button>
            {/* Live cash comes from the connected broker, never a deposit
                here (see ledger.Deposit) -- nothing to click for that mode. */}
            {!isLive && (
              <Button
                variant="outline"
                size="sm"
                className="gap-2"
                onClick={() => setDepositOpen(true)}
              >
                <Wallet className="h-4 w-4" /> Add funds
              </Button>
            )}
            <Link
              to="/app/marketplace"
              className="inline-flex items-center gap-2 rounded-md gradient-primary px-4 py-2 text-sm font-medium text-primary-foreground"
            >
              Deploy strategy <ArrowRight className="h-4 w-4" />
            </Link>
          </>
        }
      />

      <WelcomeGuide open={welcomeOpen} onOpenChange={setWelcomeOpen} />

      <Dialog open={depositOpen} onOpenChange={setDepositOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>Add funds</DialogTitle>
            <DialogDescription>
              Adds virtual cash to your {bookModeLabel(mode).toLowerCase()} account. This is
              simulated capital -- no real money moves.
            </DialogDescription>
          </DialogHeader>
          <div>
            <Input
              type="number"
              min="0"
              step="1"
              placeholder="Amount (Rs.)"
              value={depositAmount}
              onChange={(e) => setDepositAmount(e.target.value)}
              onKeyDown={(e) => e.key === "Enter" && !depositError && addFunds()}
              aria-invalid={!!depositError}
              className={cn(depositError && "border-destructive focus-visible:ring-destructive")}
              autoFocus
            />
            {depositError && <p className="mt-1.5 text-xs text-destructive">{depositError}</p>}
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setDepositOpen(false)} disabled={depositing}>
              Cancel
            </Button>
            <Button
              onClick={addFunds}
              disabled={depositing || !depositAmount.trim() || !!depositError}
            >
              {depositing ? "Adding…" : "Add funds"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <PageBody>
        {!marketOpen && marketClosedReason && (
          <div className="mb-6 flex items-center gap-3 rounded-xl border border-warning/30 bg-warning/5 px-4 py-3 text-sm">
            <Moon className="h-4 w-4 shrink-0 text-warning" />
            <p>
              <span className="font-medium text-warning">Market closed.</span>{" "}
              <span className="text-muted-foreground">
                {marketClosedReason}. Prices below are as of the last close -- live figures resume
                once the next NSE session opens.
              </span>
            </p>
          </div>
        )}
        <div
          className={cn("grid gap-4 md:grid-cols-2", isLive ? "lg:grid-cols-5" : "lg:grid-cols-4")}
        >
          <StatCard
            label="Portfolio value"
            loading={isLive ? live.isLoading : portfolios.isLoading || positions.isLoading}
            value={inr(totalValue)}
            delta={totalReturnPct === null ? "Not enough history yet" : pct(totalReturnPct)}
            deltaTone={
              totalReturnPct === null ? "muted" : totalReturnPct >= 0 ? "success" : "destructive"
            }
            hint={
              isLive
                ? live.data && live.data.connections_included === 0
                  ? "No real broker connected yet"
                  : "Real broker positions, marked to LTP"
                : `Cash + open positions, ${bookModeLabel(mode).toLowerCase()} book`
            }
          />
          {!isLive && (
            <>
              <StatCard
                label="Cash available"
                loading={portfolios.isLoading}
                value={inr(totalCash)}
                delta="Not yet in any position"
                deltaTone="muted"
              />
              <StatCard
                label="Capital committed"
                loading={automations.isLoading}
                value={inr(capitalCommitted)}
                delta={
                  capitalCommitted > totalValue
                    ? `Rs.${Math.round(capitalCommitted - totalValue).toLocaleString("en-IN")} more than you have -- strategies may be capital-limited`
                    : `Across ${runningAutomations.filter((a) => a.mode === mode).length} running ${bookModeLabel(mode).toLowerCase()} strategies`
                }
                deltaTone={capitalCommitted > totalValue ? "destructive" : "muted"}
                hint="What each strategy's sizing is capped at -- a target ceiling, not cash set aside. Every strategy still draws from the same shared balance above."
              />
            </>
          )}
          <StatCard
            label="Unrealized P/L"
            loading={isLive ? live.isLoading : positions.isLoading}
            value={inr(unrealized, { sign: true })}
            delta={costBasis > 0 ? `on ${inr(costBasis)} of open positions` : "No open positions"}
            deltaTone={unrealized >= 0 ? "success" : "destructive"}
          />
          <StatCard
            label="Today's P/L"
            loading={todaysTrades.isLoading}
            value={inr(pnlToday, { sign: true })}
            delta={
              // dateOnly() (IST-anchored) matches how pnlToday itself is
              // filtered above -- toDateString() compares in the browser's
              // local time and formats differently ("Sun Sep 21 2026" vs.
              // "21 Sep 2026"), so it could never equal todayStr and this
              // caption said "No fills today" even when pnlToday, right
              // above it, showed real non-zero P/L. Found 2026-09-21.
              todaysTrades.data?.some((t) => dateOnly(t.executed_at) === todayStr)
                ? "Realized, today's fills"
                : "No fills today"
            }
            deltaTone={pnlToday >= 0 ? "success" : "destructive"}
          />
          <StatCard
            label="Active strategies"
            loading={automations.isLoading}
            // Scoped to the selected book, like every other stat on this
            // page (capitalCommitted, totalValue, unrealized) -- this used
            // to count running automations across BOTH modes regardless of
            // the Paper/Live toggle, so it never changed when switching
            // books, unlike its neighbors. Found 2026-09-21.
            value={runningAutomations.filter((a) => a.mode === mode).length}
            delta={`${trades.data?.length ?? 0} trades recent`}
            deltaTone="muted"
          />
          <StatCard
            label="Risk"
            loading={risk.isLoading}
            value={risk.data?.kill_switch ? "Halted" : "Active"}
            delta={risk.data ? `${risk.data.max_daily_loss_pct}% max daily loss` : "Loading…"}
            deltaTone={risk.data?.kill_switch ? "destructive" : "success"}
          />
        </div>

        <div className="grid gap-6 lg:grid-cols-3">
          <Section
            title="Equity curve"
            subtitle={
              isLive
                ? "No snapshot history for real broker positions"
                : `${bookModeLabel(mode)} portfolio over time`
            }
            className="lg:col-span-2"
          >
            {equityCurve.length >= 2 ? (
              <div className="p-4">
                <ResponsiveContainer width="100%" height={260}>
                  <AreaChart data={equityCurve}>
                    <defs>
                      <linearGradient id="eq" x1="0" y1="0" x2="0" y2="1">
                        <stop offset="0%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0.5} />
                        <stop offset="100%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0} />
                      </linearGradient>
                    </defs>
                    {/* Without an explicit domain, Recharts anchors the Y axis
                        at 0 -- fine for a bar chart, wrong here: equity moves
                        by a fraction of a percent tick to tick, which is
                        invisible against a scale running from 0 to ~10L. Real
                        day-to-day fluctuation only reads as a curve once the
                        axis is zoomed to the data itself, the same
                        domain={["auto","auto"]} convention rf/charts.tsx
                        already uses for price charts. Hidden since this is a
                        sparkline-style overview, not a chart meant to be read
                        by its axis labels -- the tooltip already gives the
                        exact figure. */}
                    <XAxis
                      dataKey="ts"
                      stroke="oklch(0.5 0.02 260)"
                      fontSize={10}
                      tickLine={false}
                      axisLine={false}
                      minTickGap={40}
                    />
                    <YAxis domain={["auto", "auto"]} hide />
                    <Tooltip
                      contentStyle={{
                        background: "oklch(0.21 0.013 260)",
                        border: "1px solid oklch(1 0 0 / 12%)",
                        borderRadius: 8,
                        fontSize: 12,
                      }}
                      formatter={(v: number) => [inr(v), "Equity"]}
                    />
                    <Area
                      type="monotone"
                      dataKey="v"
                      stroke="oklch(0.78 0.13 170)"
                      strokeWidth={2}
                      fill="url(#eq)"
                    />
                  </AreaChart>
                </ResponsiveContainer>
              </div>
            ) : (
              <div className="p-4">
                <Empty
                  title="Not enough history yet"
                  body="Equity snapshots build up as your automations run -- check back after a few ticks."
                />
              </div>
            )}
          </Section>
          <Section title="Allocation" subtitle="By sector">
            {allocData.length === 0 ? (
              <Empty
                title="No open positions"
                body="Deploy a strategy to start building your book."
                cta={
                  <Link to="/app/marketplace" className="text-sm text-primary hover:underline">
                    Browse strategies →
                  </Link>
                }
              />
            ) : (
              <div className="p-4">
                <ResponsiveContainer width="100%" height={200}>
                  <PieChart>
                    <Pie
                      data={allocData}
                      dataKey="value"
                      innerRadius={45}
                      outerRadius={80}
                      paddingAngle={2}
                    >
                      {allocData.map((_, i) => (
                        <Cell key={i} fill={colors[i % colors.length]} />
                      ))}
                    </Pie>
                    <Tooltip
                      contentStyle={{
                        background: "oklch(0.21 0.013 260)",
                        border: "1px solid oklch(1 0 0 / 12%)",
                        borderRadius: 8,
                        fontSize: 12,
                      }}
                      formatter={(v: number) => inr(v)}
                    />
                  </PieChart>
                </ResponsiveContainer>
                <ul className="mt-2 space-y-1 text-xs">
                  {allocData.slice(0, 5).map((d, i) => (
                    <li key={d.name} className="flex items-center justify-between">
                      <span className="flex items-center gap-2">
                        <span
                          className="h-2 w-2 rounded-full"
                          style={{ background: colors[i % colors.length] }}
                        />
                        {d.name}
                      </span>
                      <span className="num text-muted-foreground">{inr(d.value)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            )}
          </Section>
        </div>

        <Section
          title="Watchlist"
          actions={
            <Link
              to="/app/watchlist"
              className="text-xs text-primary hover:underline"
              aria-label="View all watchlist symbols"
            >
              View all →
            </Link>
          }
        >
          {watchlist.isLoading ? (
            <div className="grid grid-cols-2 divide-x divide-border md:grid-cols-4">
              {Array.from({ length: 4 }).map((_, i) => (
                <div key={i} className="space-y-2 p-4">
                  <Skeleton className="h-3 w-16" />
                  <Skeleton className="h-6 w-20" />
                  <Skeleton className="h-3 w-12" />
                </div>
              ))}
            </div>
          ) : watchlist.data && watchlist.data.length > 0 ? (
            <div className="grid grid-cols-2 divide-x divide-border md:grid-cols-4">
              {watchlist.data.slice(0, 4).map((w) => {
                const q = watchlistQuotes.data?.[w.symbol];
                return (
                  <Link
                    key={w.id}
                    to="/app/watchlist"
                    className="p-4 transition-colors hover:bg-surface-2"
                  >
                    <div className="flex items-center justify-between gap-1.5">
                      <div className="flex items-center gap-1.5">
                        <Star className="h-3 w-3 fill-primary text-primary" />
                        <p className="text-sm font-medium">{w.symbol}</p>
                      </div>
                      {q && (
                        <span
                          className={cn(
                            "rounded-full px-1.5 py-0.5 text-[10px]",
                            q.source === "live"
                              ? "bg-success/10 text-success"
                              : q.source === "eod"
                                ? "bg-amber-500/10 text-amber-600"
                                : "bg-muted text-muted-foreground",
                          )}
                        >
                          {q.source === "live" ? "Live" : q.source === "eod" ? "EOD" : "Sim"}
                        </span>
                      )}
                    </div>
                    <p className="num mt-1 text-lg font-semibold">{q ? price(q.price) : "—"}</p>
                    {q && (
                      <p
                        className={`num text-xs ${q.change_percent >= 0 ? "text-success" : "text-destructive"}`}
                      >
                        {pct(q.change_percent)}
                      </p>
                    )}
                  </Link>
                );
              })}
            </div>
          ) : (
            <Empty
              title="No symbols tracked yet"
              body="Add stocks to your watchlist for quick access to live prices."
              cta={
                <Link to="/app/watchlist" className="text-sm text-primary hover:underline">
                  Go to watchlist →
                </Link>
              }
            />
          )}
        </Section>

        <div className="grid gap-6 lg:grid-cols-3">
          <Section title="Running automations" className="lg:col-span-2">
            {runningAutomations.length > 0 ? (
              <ul className="divide-y divide-border">
                {runningAutomations.map((a) => (
                  <li key={a.id} className="flex items-center justify-between px-5 py-3">
                    <div className="flex items-center gap-3">
                      <div className="grid h-9 w-9 place-items-center rounded-md bg-primary/10 text-primary">
                        <Bot className="h-4 w-4" />
                      </div>
                      <div>
                        <p className="text-sm font-medium">{a.strategies?.name}</p>
                        <p className="text-xs text-muted-foreground">
                          {a.strategies?.category} · {a.mode === "paper" ? "Paper" : "Live"} ·{" "}
                          {inr(Number(a.capital))}
                        </p>
                      </div>
                    </div>
                    <div className="flex items-center gap-2 text-xs text-success">
                      <div className="h-1.5 w-1.5 rounded-full bg-success animate-pulse" /> running
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <Empty
                title="No running automations"
                body="Pick a strategy from the marketplace to deploy your first one."
                cta={
                  <Link to="/app/marketplace">
                    <Button size="sm" className="gradient-primary text-primary-foreground">
                      Browse strategies
                    </Button>
                  </Link>
                }
              />
            )}
          </Section>
          <Section title="Notifications">
            {recentNotifications.length > 0 ? (
              <ul className="divide-y divide-border">
                {recentNotifications.map((n) => (
                  <li key={n.id} className="px-5 py-3">
                    <p className="text-sm">{n.title}</p>
                    {n.body && <p className="text-xs text-muted-foreground">{n.body}</p>}
                    <p className="mt-1 text-[10px] text-muted-foreground">
                      {relTime(n.created_at)}
                    </p>
                  </li>
                ))}
              </ul>
            ) : (
              <Empty
                title="All caught up"
                body="Updates land here as the engine works, polled every few seconds."
              />
            )}
          </Section>
        </div>

        <Section
          title="Recent trades"
          actions={
            <Link
              to="/app/trades"
              className="text-xs text-primary hover:underline"
              aria-label="View all recent trades"
            >
              View all →
            </Link>
          }
        >
          {trades.isLoading ? (
            <div className="space-y-3 p-5">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-10 w-full" />
              ))}
            </div>
          ) : trades.data && trades.data.length > 0 ? (
            <div className="divide-y divide-border">
              {trades.data.map((t) => (
                <div key={t.id} className="grid grid-cols-6 items-center gap-3 px-5 py-3 text-sm">
                  <div className="col-span-2 flex items-center gap-3">
                    <span
                      className={`grid h-8 w-8 place-items-center rounded-md ${t.side === "buy" ? "bg-success/10 text-success" : "bg-destructive/10 text-destructive"}`}
                    >
                      <TrendingUp className={`h-4 w-4 ${t.side === "sell" ? "rotate-180" : ""}`} />
                    </span>
                    <div>
                      <p className="font-medium">{t.symbol}</p>
                      <Side side={t.side} />
                    </div>
                  </div>
                  <div className="num text-xs text-muted-foreground">
                    {Number(t.qty)} @ {inr(Number(t.price))}
                  </div>
                  {/* Dash only an opening buy's placeholder 0, not a sell
                      that genuinely closed at exact breakeven -- see
                      zeroDash's own doc comment. Found 2026-09-21. */}
                  <PnL value={Number(t.pnl)} zeroDash={t.side === "buy"} className="text-xs" />
                  <div className="hidden md:block">
                    <LivePriceSpark symbol={t.symbol} height={30} points={20} />
                  </div>
                  <div className="num text-right text-xs text-muted-foreground">
                    {dateTime(t.executed_at)}
                  </div>
                </div>
              ))}
            </div>
          ) : (
            <Empty
              title="No trades yet"
              body="Once your automations execute, trades appear here — each with a full explanation."
            />
          )}
        </Section>

        <div className="rounded-xl border border-border bg-gradient-to-br from-primary/5 to-transparent p-6">
          <div className="flex items-start gap-4">
            <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/15 text-primary">
              <ShieldCheck className="h-5 w-5" />
            </div>
            <div className="flex-1">
              <p className="text-sm font-medium">
                {risk.data?.kill_switch
                  ? "Kill switch is engaged -- automations are halted"
                  : "Your risk controls are active"}
              </p>
              <p className="mt-1 text-xs text-muted-foreground">
                {risk.data
                  ? `Max ${risk.data.max_daily_loss_pct}% daily loss · Max ${risk.data.max_position_pct}% single position · Kill switch ${risk.data.kill_switch ? "engaged" : "armed"}. Review in Risk Controls.`
                  : "Loading your risk settings…"}
              </p>
            </div>
            <Link to="/app/risk" className="text-xs text-primary hover:underline">
              Review →
            </Link>
          </div>
        </div>
      </PageBody>
    </>
  );
}
