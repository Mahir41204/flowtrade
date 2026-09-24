import { createFileRoute, Link } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { tradesApi, brokersApi, marketApi, ordersApi } from "@/lib/api/resources";
import type { Order } from "@/lib/api/types";
import { ApiError } from "@/lib/api/http";
import { useAuthUser, useIsAdmin, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_SINGLE_STOCK_FUTURES } from "@/lib/feature-flags";
import { useMarketOpen } from "@/lib/use-market-status";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Side } from "@/components/rf/badges";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import { TradingChart } from "@/components/rf/trading-chart";
import { inr, pct, price as formatPrice } from "@/lib/format";
import { toast } from "sonner";
import { Search, Radio, AlertTriangle } from "lucide-react";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/trade")({
  component: ManualTrade,
});

// "paper" or a real BrokerConnection.id -- only connections for brokers with
// a real adapter (Motilal Oswal, Upstox) are offered as an execution venue,
// since every other broker code is still a placeholder that can't actually
// execute.
const PAPER_VENUE = "paper";

// Exported so this specific safety rule -- a real order always gets an
// extra confirmation step, a paper order never needs one -- can be tested
// directly (see tests/frontend/trade-confirm-gate.test.ts) without mounting
// the whole 700+-line route component. See handleSubmitClick's own call
// site below for why this exists at all.
export function shouldConfirmBeforePlacing(venue: string): boolean {
  return venue !== PAPER_VENUE;
}

// Quotes/candles come from GET /api/market/* (Yahoo-backed, see
// internal/livemarket/yahoo.go) -- no broker connection needed to VIEW a
// price or chart, only to place a REAL order (see the venue picker below).
// This used to require a connected Motilal Oswal account because market
// data came from MO's own API; that's no longer true since the Yahoo
// switch, but this page kept the old gate until now. Coverage note: this
// endpoint only serves the symbols internal/marketdata.NSESymbols tracks
// (the 50 NIFTY constituents plus the Gold ETF) -- a symbol outside that
// set shows "not tracked yet" rather than a raw error.
const POLL_MS = 10_000;

function ManualTrade() {
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const { isOpen: marketOpen } = useMarketOpen();
  const qc = useQueryClient();
  const [symbol, setSymbol] = useState("RELIANCE");
  const [search, setSearch] = useState("");
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [type, setType] = useState<"market" | "limit" | "stop">("market");
  // Held as the raw text the user is typing, not a number: a controlled
  // <input> bound directly to a number snaps back to "0" the instant the
  // field is cleared (Number("") === 0), so the box can never sit empty
  // while the user is mid-edit. qty/limitPrice/stopPrice below are the
  // derived numbers everything else in this component should keep reading.
  const [qtyText, setQtyText] = useState("10");
  const [limitPriceText, setLimitPriceText] = useState("");
  const [stopPriceText, setStopPriceText] = useState("");
  const qty = Math.max(0, Math.floor(Number(qtyText) || 0));
  const limitPrice = Number(limitPriceText) || 0;
  const stopPrice = Number(stopPriceText) || 0;
  const [placing, setPlacing] = useState(false);
  const [venue, setVenue] = useState<string>(PAPER_VENUE);

  // One key per distinct order intent, not per click: reused across a
  // manual retry of the SAME order (e.g. the request times out and the
  // user clicks "Place order" again without changing anything) so the
  // backend can recognize the retry and avoid a duplicate fill, but reset
  // whenever an input that defines the order changes -- that's a new order,
  // not a retry of the old one.
  const idemKeyRef = useRef<string | null>(null);
  useEffect(() => {
    idemKeyRef.current = null;
  }, [symbol, side, type, qty, limitPrice, stopPrice, venue]);
  function nextIdempotencyKey(): string {
    if (!idemKeyRef.current) idemKeyRef.current = crypto.randomUUID();
    return idemKeyRef.current;
  }

  const {
    data: connections,
    error: connectionsError,
    isFetching: connectionsFetching,
  } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: () => brokersApi.list(),
    enabled: !!user,
  });
  // Live trading is admin-only during rollout (backend enforces this
  // independently in manual_trade.go's placeViaBroker) -- an empty list
  // here just means a non-admin never sees a real venue to pick, and the
  // effect below already falls back to Paper if the selection disappears.
  const liveVenues = isAdmin
    ? (connections ?? []).filter(
        (c) => (c.broker === "motilal_oswal" || c.broker === "upstox") && c.status === "connected",
      )
    : [];

  // If the previously-selected live venue is no longer in the (successfully
  // loaded) list -- broker disconnected, connection removed -- fall back to
  // Paper rather than silently submitting against a venue value the <select>
  // no longer has an <option> for. Gated on `connections` actually being
  // loaded (not just absent because the request is still in flight or
  // failed) so a transient fetch error doesn't yank the user's selection out
  // from under them right as they're placing a live order.
  useEffect(() => {
    if (!connections) return;
    if (venue !== PAPER_VENUE && !liveVenues.some((c) => c.id === venue)) {
      setVenue(PAPER_VENUE);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [connections]);

  // Real (mode "live") resting orders for the selected symbol -- stop
  // orders placed earlier that haven't filled/been cancelled yet. Paper
  // orders never appear here: they fill instantly, so there's nothing left
  // resting to modify.
  const { data: openOrders } = useQuery({
    queryKey: ["open-orders", symbol],
    queryFn: () => ordersApi.list({ symbol, open: true }),
    enabled: !!user,
    refetchInterval: marketOpen ? 15_000 : false,
  });
  // Raw text per field, same reasoning as qtyText/limitPriceText/stopPriceText
  // above -- a draft bound directly to a number can never be cleared while
  // editing.
  const [orderEdits, setOrderEdits] = useState<Record<string, { qty: string; stopPrice: string }>>(
    {},
  );
  const [savingOrderId, setSavingOrderId] = useState<string | null>(null);
  const [cancellingOrderId, setCancellingOrderId] = useState<string | null>(null);

  function draftFor(order: Order): { qty: string; stopPrice: string } {
    return (
      orderEdits[order.id] ?? { qty: String(order.qty), stopPrice: String(order.stop_price ?? 0) }
    );
  }

  async function saveOrderEdit(order: Order) {
    const draft = draftFor(order);
    const draftQty = Math.max(0, Math.floor(Number(draft.qty) || 0));
    const draftStopPrice = Number(draft.stopPrice) || 0;
    setSavingOrderId(order.id);
    try {
      await ordersApi.modify(order.id, {
        qty: draftQty,
        stop_price: draftStopPrice || undefined,
      });
      setOrderEdits((prev) => {
        const next = { ...prev };
        delete next[order.id];
        return next;
      });
      qc.invalidateQueries({ queryKey: ["open-orders", symbol] });
      toast.success(`Order updated -- now ${draftQty} ${order.symbol}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to modify order");
    } finally {
      setSavingOrderId(null);
    }
  }

  async function cancelOrder(order: Order) {
    setCancellingOrderId(order.id);
    try {
      await ordersApi.cancel(order.id);
      qc.invalidateQueries({ queryKey: ["open-orders", symbol] });
      toast.success("Order cancelled");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to cancel order");
    } finally {
      setCancellingOrderId(null);
    }
  }

  const { data: quote, error: quoteError } = useQuery({
    queryKey: ["market-quote", symbol],
    queryFn: () => marketApi.quote(symbol),
    refetchInterval: marketOpen ? POLL_MS : false,
    retry: (failureCount, err) => {
      // A 4xx isn't worth retrying on a tight loop: 400 means the symbol
      // genuinely isn't tracked (retrying can't change that), and 429 means
      // backing off IS the point. refetchInterval still recovers both once
      // the cause clears. Everything else (5xx, network blip) gets a couple
      // of backed-off attempts rather than being shown as a hard failure.
      if (err instanceof ApiError && err.status >= 400 && err.status < 500) return false;
      return failureCount < 2;
    },
  });

  // Only a 400 from GET /api/market/quote means "this ticker isn't in the
  // backend's universe" -- and for anything reachable from the picker below
  // that can't actually happen, since the picker is populated from
  // GET /api/market/symbols, the same marketdata.NSESymbols list the quote
  // handler validates against. Any OTHER error is transient (a 429 from the
  // per-IP limiter, a 5xx, a dropped connection), and treating it as
  // "untracked" is what made throttled symbols look like they had no data at
  // all: it hid the OHLC block AND swapped the chart out for a permanent-
  // sounding "not tracked yet" message, even though GET /api/market/candles
  // succeeds or fails entirely independently of the quote call.
  const quoteUntracked = quoteError instanceof ApiError && quoteError.status === 400;
  const quoteUnavailable = !!quoteError && !quoteUntracked;
  const price = quote?.price ?? 0;
  const changePct =
    quote && quote.previous_close > 0
      ? ((quote.price - quote.previous_close) / quote.previous_close) * 100
      : 0;

  const { data: apiSymbols } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });
  // Single-stock futures are manually tradeable too -- risk.ValidateManual
  // already enforces whole-lot quantities for them (see lotSizeForManual on
  // the backend), this page just never offered them as a symbol to pick.
  // Gated the same way the deploy page and watchlist already gate them.
  const canUseFutures = useFeatureFlag(FLAG_SINGLE_STOCK_FUTURES);
  const { data: futuresSymbols } = useQuery({
    queryKey: ["market-futures-symbols"],
    queryFn: () => marketApi.futuresSymbols(),
    enabled: !!user && canUseFutures,
    staleTime: 60 * 60_000,
  });
  const allSymbols = futuresSymbols ? [...(apiSymbols ?? []), ...futuresSymbols] : (apiSymbols ?? []);
  const symbolName = allSymbols.find((s) => s.ticker === symbol)?.name;
  // Lot size for whatever's currently selected -- 1 for cash equity (the
  // FuturesSymbolMeta list simply won't have an entry for it), the real
  // board lot for a futures ticker. Drives the Quantity input's step/min so
  // the UI naturally guides a whole-lot order instead of only rejecting one
  // after the fact.
  const selectedLotSize = futuresSymbols?.find((s) => s.ticker === symbol)?.lot_size ?? 1;

  const results = allSymbols.filter((s) => {
    const q = search.trim().toLowerCase();
    return !q || s.ticker.toLowerCase().includes(q) || s.name.toLowerCase().includes(q);
  });

  // Paper orders are simulated capital -- no real money moves, so they fire
  // on the first click same as before. A real order via a connected broker
  // gets one extra step: the button opens a review dialog instead of
  // submitting directly, and only THAT dialog's confirm button calls
  // place(). Deliberate friction before something irreversible, matching
  // the same asymmetry the app already draws elsewhere between paper and
  // live (e.g. Live being admin-only during rollout).
  const [confirmOpen, setConfirmOpen] = useState(false);
  // Only meaningful while confirmOpen is true (handleSubmitClick only opens
  // it for venue !== PAPER_VENUE), but computed unconditionally since venue
  // can change while the dialog itself is closed.
  const confirmVenueConnection = (connections ?? []).find((c) => c.id === venue);
  const confirmVenueLabel =
    confirmVenueConnection?.account_label ||
    (confirmVenueConnection?.broker === "upstox" ? "Upstox" : "Motilal Oswal");
  // Backend gate is handlers.phoneNotVerified -- blocks PlaceManual the
  // same way it blocks automation Create. Surfaced persistently here
  // rather than relying only on the toast a failed submit produces, same
  // reasoning as deploy/$id.tsx's identical guard.
  const phoneUnverified = !user?.phone_verified;
  function handleSubmitClick() {
    if (shouldConfirmBeforePlacing(venue)) {
      setConfirmOpen(true);
    } else {
      place();
    }
  }
  async function confirmAndPlace() {
    setConfirmOpen(false);
    await place();
  }

  async function place() {
    setPlacing(true);
    try {
      const result = await tradesApi.placeManual({
        symbol,
        side,
        qty,
        order_type: type,
        limit_price: type === "limit" ? limitPrice : undefined,
        stop_price: type === "stop" ? stopPrice : undefined,
        broker_connection_id: venue === PAPER_VENUE ? undefined : venue,
        idempotency_key: nextIdempotencyKey(),
      });
      // Order placed (or a retry landed on the original outcome) -- either
      // way this specific intent is resolved, so the next click is a new
      // order and gets a fresh key.
      idemKeyRef.current = null;
      if (result.broker_result) {
        toast.success(`Order submitted to broker · ${result.broker_result.status}`);
      } else if (result.trade) {
        toast.success(
          `Filled ${Number(result.trade.qty)} @ ${formatPrice(Number(result.trade.price))}`,
        );
      }
      qc.invalidateQueries();
    } catch (err) {
      // Left in place deliberately: a network failure or timeout here means
      // the request may or may not have reached the backend, so the next
      // click on "Place order" reuses the same key -- retry-safe rather
      // than risking a duplicate.
      toast.error(err instanceof ApiError ? err.message : "Order failed");
    } finally {
      setPlacing(false);
    }
  }

  // The price this order would transact at, not just the last trade: a limit
  // order transacts at its limit.
  const workingPrice = type === "limit" && limitPrice > 0 ? limitPrice : price;
  const notional = qty * workingPrice;

  return (
    <>
      <PageHeader
        title="Manual trade"
        subtitle="Live NSE data for anyone logged in -- search a symbol, view the chart. Connect a broker only when you want to place a real order."
      />
      <Dialog open={confirmOpen} onOpenChange={setConfirmOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <DialogTitle>Confirm real order</DialogTitle>
            <DialogDescription>
              This places a real order through your connected broker -- not simulated. Review before
              confirming.
            </DialogDescription>
          </DialogHeader>
          <div className="space-y-2 rounded-lg border border-border bg-surface p-3 text-sm">
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Side</span>
              <Side side={side} />
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Symbol</span>
              <span className="font-medium">{symbol}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Broker</span>
              <span className="font-medium">{confirmVenueLabel}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Type</span>
              <span className="uppercase">{type}</span>
            </div>
            <div className="flex items-center justify-between">
              <span className="text-muted-foreground">Quantity</span>
              <span className="num">{qty}</span>
            </div>
            {type === "limit" && (
              <div className="flex items-center justify-between">
                <span className="text-muted-foreground">Limit price</span>
                <span className="num">{inr(limitPrice)}</span>
              </div>
            )}
            {type === "stop" && (
              <div className="flex items-center justify-between">
                <span className="text-muted-foreground">Stop price</span>
                <span className="num">{inr(stopPrice)}</span>
              </div>
            )}
            <div className="flex items-center justify-between border-t border-border pt-2">
              <span className="text-muted-foreground">Est. notional</span>
              <span className="num font-medium">{inr(notional)}</span>
            </div>
          </div>
          <DialogFooter>
            <Button variant="outline" onClick={() => setConfirmOpen(false)} disabled={placing}>
              Cancel
            </Button>
            <Button
              onClick={confirmAndPlace}
              disabled={placing}
              className={
                side === "buy"
                  ? "bg-success text-success-foreground hover:bg-success/90"
                  : "bg-destructive text-destructive-foreground hover:bg-destructive/90"
              }
            >
              {placing ? "Placing…" : `Confirm ${side === "buy" ? "buy" : "sell"}`}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4">
            <Section title="Symbol" subtitle="The tracked NSE universe -- browse or search">
              <div className="p-4">
                <div className="relative">
                  <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Browse below, or search: RELIANCE, TCS…"
                    className="pl-9"
                  />
                </div>
                <ul className="mt-2 max-h-96 overflow-y-auto rounded-md border border-border">
                  {results.map((s) => (
                    <li key={s.ticker} className="border-b border-border last:border-none">
                      <button
                        onClick={() => {
                          setSymbol(s.ticker);
                          setSearch("");
                        }}
                        className={`flex w-full items-center justify-between px-3 py-2 text-left text-sm hover:bg-surface-2 ${s.ticker === symbol ? "bg-surface-2" : ""}`}
                      >
                        <span className="min-w-0">
                          <span className="font-medium">{s.ticker}</span>{" "}
                          <span className="text-xs text-muted-foreground">· {s.name}</span>
                        </span>
                        <span className="shrink-0 rounded-full border border-border bg-surface px-1.5 py-0.5 text-[10px] text-muted-foreground">
                          {s.sector}
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            </Section>
          </div>

          <div className="min-w-0 space-y-4 lg:col-span-2">
            <div className="rounded-xl border border-border bg-card p-5">
              <div className="flex items-center justify-between gap-4">
                <div>
                  <p className="text-xs uppercase tracking-widest text-muted-foreground">
                    {symbolName}
                  </p>
                  <p
                    key={quote ? price.toFixed(2) : "--"}
                    className="value-flash -mx-1 mt-1 num px-1 text-3xl font-semibold"
                  >
                    {quote ? formatPrice(price) : "--"}
                  </p>
                  {quote && (
                    <p
                      className={`num text-xs ${changePct >= 0 ? "text-success" : "text-destructive"}`}
                    >
                      {pct(changePct)} today
                    </p>
                  )}
                </div>
                {quoteUntracked ? (
                  <span className="rounded-full bg-muted px-3 py-1 text-xs text-muted-foreground">
                    Not tracked yet
                  </span>
                ) : quoteUnavailable ? (
                  <span className="rounded-full bg-muted px-3 py-1 text-xs text-muted-foreground">
                    Price unavailable -- retrying
                  </span>
                ) : (
                  <span
                    className={cn(
                      "flex items-center gap-1.5 rounded-full px-3 py-1 text-xs",
                      quote?.source === "live"
                        ? "bg-success/10 text-success"
                        : quote?.source === "eod"
                          ? "bg-amber-500/10 text-amber-600"
                          : "bg-muted text-muted-foreground",
                    )}
                  >
                    <Radio className="h-3 w-3" />
                    {quote?.source === "live"
                      ? "Live · NSE"
                      : quote?.source === "eod"
                        ? "EOD · NSE"
                        : "Simulated"}
                  </span>
                )}
              </div>

              {quote && (
                <div className="mt-4 grid grid-cols-2 gap-3 border-t border-border pt-4 text-xs sm:grid-cols-4">
                  <div>
                    <p className="text-muted-foreground">Open</p>
                    <p className="num font-medium">{formatPrice(quote.open)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">High</p>
                    <p className="num font-medium">{formatPrice(quote.high)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">Low</p>
                    <p className="num font-medium">{formatPrice(quote.low)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">Prev close</p>
                    <p className="num font-medium">{formatPrice(quote.previous_close)}</p>
                  </div>
                </div>
              )}
            </div>

            {quoteUntracked ? (
              <div className="flex h-[240px] items-center justify-center rounded-xl border border-dashed border-border text-xs text-muted-foreground">
                {symbol} isn't in the tracked NSE universe yet -- no real-time chart available for
                it here.
              </div>
            ) : (
              <TradingChart symbol={symbol} height={420} />
            )}

            <Section title="Order">
              <div className="space-y-4 p-4">
                <div>
                  <label className="text-xs text-muted-foreground">Execute via</label>
                  <select
                    value={venue}
                    onChange={(e) => setVenue(e.target.value)}
                    className="mt-1 w-full rounded-md border border-border bg-surface px-3 py-2 text-sm"
                  >
                    <option value={PAPER_VENUE}>Paper (simulated fill, live price)</option>
                    {liveVenues.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.account_label || (c.broker === "upstox" ? "Upstox" : "Motilal Oswal")}{" "}
                        (live)
                      </option>
                    ))}
                  </select>
                  {venue !== PAPER_VENUE && (
                    <p className="mt-1 text-xs text-muted-foreground">
                      Real order via your connected broker account's login.
                    </p>
                  )}
                  {connectionsError && !connectionsFetching && (
                    <p className="mt-1 text-xs text-destructive">
                      Couldn't load your connected brokers, so live venues may be missing below --
                      this isn't the same as having none connected. Reload the page to retry.
                    </p>
                  )}
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <button
                    onClick={() => setSide("buy")}
                    className={cn(
                      "rounded-md border py-2 text-sm font-medium",
                      side === "buy"
                        ? "border-success bg-success/10 text-success"
                        : "border-border",
                    )}
                  >
                    Buy
                  </button>
                  <button
                    onClick={() => setSide("sell")}
                    className={cn(
                      "rounded-md border py-2 text-sm font-medium",
                      side === "sell"
                        ? "border-destructive bg-destructive/10 text-destructive"
                        : "border-border",
                    )}
                  >
                    Sell
                  </button>
                </div>
                <div className="grid grid-cols-3 gap-2 text-xs">
                  {(["market", "limit", "stop"] as const).map((t) => (
                    <button
                      key={t}
                      onClick={() => setType(t)}
                      className={cn(
                        "rounded-md border py-2 uppercase tracking-widest",
                        type === t
                          ? "border-primary bg-primary/10 text-primary"
                          : "border-border text-muted-foreground",
                      )}
                    >
                      {t}
                    </button>
                  ))}
                </div>
                <div>
                  <label className="text-xs text-muted-foreground">
                    {selectedLotSize > 1 ? `Quantity (lot size ${selectedLotSize})` : "Quantity"}
                  </label>
                  <Input
                    type="number"
                    min={selectedLotSize}
                    step={selectedLotSize}
                    value={qtyText}
                    onChange={(e) => setQtyText(e.target.value)}
                    className="mt-1"
                  />
                  <p className="mt-1 text-[11px] text-muted-foreground">
                    {selectedLotSize > 1
                      ? `Whole lots only — must be a multiple of ${selectedLotSize} units (${(qty / selectedLotSize).toFixed(2)} lot${qty === selectedLotSize ? "" : "s"} at the current quantity).`
                      : "Whole shares only — NSE cash equity has no fractional quantity."}
                  </p>
                </div>
                {type === "limit" && (
                  <div>
                    <label className="text-xs text-muted-foreground">Limit price</label>
                    <Input
                      type="number"
                      step="0.05"
                      value={limitPriceText}
                      onChange={(e) => setLimitPriceText(e.target.value)}
                      className="mt-1"
                    />
                    <p className="mt-1 text-[11px] text-muted-foreground">
                      {side === "buy"
                        ? "Fills only at or below this price. If the market is already there it fills now; otherwise it rests until the close."
                        : "Fills only at or above this price. If the market is already there it fills now; otherwise it rests until the close."}
                    </p>
                  </div>
                )}
                {type === "stop" && (
                  <div>
                    <label className="text-xs text-muted-foreground">Stop (trigger) price</label>
                    <Input
                      type="number"
                      step="0.05"
                      value={stopPriceText}
                      onChange={(e) => setStopPriceText(e.target.value)}
                      className="mt-1"
                    />
                    <p className="mt-1 text-[11px] text-muted-foreground">
                      {side === "buy"
                        ? "Arms a market buy once the price breaks above this level."
                        : "Arms a market sell once the price falls to this level."}{" "}
                      Fills at the market once triggered, which may differ from the trigger.
                    </p>
                  </div>
                )}
                <div className="flex justify-between border-t border-border pt-3 text-sm">
                  <span className="text-muted-foreground">Notional</span>
                  <span className="num">{inr(notional)}</span>
                </div>
                {type === "market" && (
                  <p className="text-[11px] text-muted-foreground">
                    Fills against FlowTrade's latest stored price (updated every few minutes during
                    market hours), not the live quote shown above -- the two can differ slightly.
                  </p>
                )}
                {phoneUnverified && (
                  <p className="flex items-center gap-1.5 text-xs text-warning">
                    <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                    Verify your phone number before trading.{" "}
                    <Link to="/app/settings" className="font-medium underline underline-offset-2">
                      Go to Settings
                    </Link>
                  </p>
                )}
                <Button
                  onClick={handleSubmitClick}
                  disabled={placing || phoneUnverified}
                  className={cn(
                    "w-full",
                    side === "buy"
                      ? "bg-success text-success-foreground hover:bg-success/90"
                      : "bg-destructive text-destructive-foreground hover:bg-destructive/90",
                  )}
                >
                  {placing
                    ? "Placing…"
                    : venue === PAPER_VENUE
                      ? `${side === "buy" ? "Buy" : "Sell"} ${qty} ${symbol}`
                      : `Review ${side === "buy" ? "buy" : "sell"} order`}
                </Button>
              </div>
            </Section>

            {openOrders && openOrders.length > 0 && (
              <Section
                title="Open orders"
                subtitle={`Resting real orders for ${symbol} -- modify a stop's quantity or price, or cancel it`}
              >
                <ul className="divide-y divide-border">
                  {openOrders.map((o) => {
                    const draft = draftFor(o);
                    const dirty =
                      (Number(draft.qty) || 0) !== o.qty ||
                      (Number(draft.stopPrice) || 0) !== (o.stop_price ?? 0);
                    return (
                      <li key={o.id} className="space-y-2 p-4">
                        <div className="flex items-center justify-between text-sm">
                          <span>
                            <Side side={o.side} /> {o.order_type} · {o.status}
                          </span>
                          <span className="text-xs text-muted-foreground">
                            broker order {o.broker_order_id || "--"}
                          </span>
                        </div>
                        <div className="flex flex-wrap items-end gap-2">
                          <div>
                            <label className="text-xs text-muted-foreground">Qty</label>
                            <Input
                              type="number"
                              value={draft.qty}
                              onChange={(e) =>
                                setOrderEdits((prev) => ({
                                  ...prev,
                                  [o.id]: { ...draft, qty: e.target.value },
                                }))
                              }
                              className="mt-1 w-24"
                            />
                          </div>
                          {o.order_type === "stop" && (
                            <div>
                              <label className="text-xs text-muted-foreground">Stop price</label>
                              <Input
                                type="number"
                                step="0.05"
                                value={draft.stopPrice}
                                onChange={(e) =>
                                  setOrderEdits((prev) => ({
                                    ...prev,
                                    [o.id]: { ...draft, stopPrice: e.target.value },
                                  }))
                                }
                                className="mt-1 w-28"
                              />
                            </div>
                          )}
                          <Button
                            size="sm"
                            disabled={!dirty || savingOrderId === o.id}
                            onClick={() => saveOrderEdit(o)}
                          >
                            {savingOrderId === o.id ? "Saving…" : "Save"}
                          </Button>
                          <Button
                            size="sm"
                            variant="outline"
                            className="text-destructive hover:text-destructive"
                            disabled={cancellingOrderId === o.id}
                            onClick={() => cancelOrder(o)}
                          >
                            {cancellingOrderId === o.id ? "Cancelling…" : "Cancel"}
                          </Button>
                        </div>
                      </li>
                    );
                  })}
                </ul>
              </Section>
            )}
          </div>
        </div>
      </PageBody>
    </>
  );
}
