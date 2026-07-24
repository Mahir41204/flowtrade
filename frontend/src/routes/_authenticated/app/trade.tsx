import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { tradesApi, brokersApi, motilalApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { NIFTY50_ALL, isNifty50Index } from "@/lib/nifty50";
import { MotilalPriceChart } from "@/components/rf/charts";
import { inr, pct } from "@/lib/format";
import { toast } from "sonner";
import { Search, Radio } from "lucide-react";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/trade")({
  component: ManualTrade,
});

// "paper" or a real BrokerConnection.id -- only connections for brokers with
// a real adapter (Motilal Oswal today) are offered as an execution venue,
// since every other broker code is still a placeholder that can't actually
// execute.
const PAPER_VENUE = "paper";

// Live quotes/candles for NIFTY 50 + its 50 constituents come from Motilal
// Oswal (GET /api/brokers/:id/quotes|candles) -- Twelve Data's free tier
// doesn't carry NSE equities at all (confirmed: it 404s with "available
// starting with the Grow or Venture plan"), and MO requires a completed
// per-user login for market data too, not just an API key. So unlike the
// Watchlist page's TwelveData-or-synthetic feed, there is no broker-free
// path here -- a connected Motilal Oswal account is required.
const POLL_MS = 10_000;

function ManualTrade() {
  const { user } = useAuthUser();
  const qc = useQueryClient();

  const { data: connections } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: () => brokersApi.list(),
    enabled: !!user,
  });
  const liveVenues = (connections ?? []).filter(
    (c) => c.broker === "motilal_oswal" && c.status === "connected",
  );
  const motilalConnectionId = liveVenues[0]?.id;

  if (connections && liveVenues.length === 0) {
    return (
      <>
        <PageHeader
          title="Manual trade"
          subtitle="Live NIFTY 50 data and trading, powered by your connected Motilal Oswal account."
        />
        <PageBody>
          <Section title="Connect Motilal Oswal to trade">
            <div className="p-4">
              <Empty
                title="No live data source connected"
                body="NIFTY 50 and its 50 constituents need a real Motilal Oswal login -- there's no broker-free live feed for NSE equities (Twelve Data's free tier doesn't carry them). Connect your account to see live prices and place orders."
                cta={
                  <Button asChild>
                    <a href="/app/brokers">Go to Brokers →</a>
                  </Button>
                }
              />
            </div>
          </Section>
        </PageBody>
      </>
    );
  }

  return motilalConnectionId ? (
    <TradeWithLiveData connectionId={motilalConnectionId} liveVenues={liveVenues} />
  ) : null;
}

function TradeWithLiveData({
  connectionId,
  liveVenues,
}: {
  connectionId: string;
  liveVenues: { id: string; account_label: string }[];
}) {
  const qc = useQueryClient();
  const [symbol, setSymbol] = useState("RELIANCE");
  const [search, setSearch] = useState("");
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [type, setType] = useState<"market" | "limit" | "stop">("market");
  const [qty, setQty] = useState(10);
  const [limitPrice, setLimitPrice] = useState(0);
  const [placing, setPlacing] = useState(false);
  const [venue, setVenue] = useState<string>(PAPER_VENUE);

  const isIndex = isNifty50Index(symbol);

  const { data: quotes } = useQuery({
    queryKey: ["motilal-quote", connectionId, symbol],
    queryFn: () => motilalApi.quotes(connectionId, [symbol]),
    refetchInterval: POLL_MS,
  });
  const quote = quotes?.[symbol];
  const price = quote?.price ?? 0;
  const changePct =
    quote && quote.previous_close > 0
      ? ((quote.price - quote.previous_close) / quote.previous_close) * 100
      : 0;

  const results = NIFTY50_ALL.filter(
    (s) =>
      !search ||
      s.ticker.toLowerCase().includes(search.toLowerCase()) ||
      s.name.toLowerCase().includes(search.toLowerCase()),
  ).slice(0, 8);

  async function place() {
    setPlacing(true);
    try {
      const result = await tradesApi.placeManual({
        symbol,
        side,
        qty,
        order_type: type,
        limit_price: type !== "market" ? limitPrice : undefined,
        broker_connection_id: venue === PAPER_VENUE ? undefined : venue,
      });
      if (result.broker_result) {
        toast.success(`Order submitted to broker · ${result.broker_result.status}`);
      } else if (result.trade) {
        toast.success(
          `Filled ${Number(result.trade.qty)} @ ₹${Number(result.trade.price).toFixed(2)}`,
        );
      }
      qc.invalidateQueries();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Order failed");
    } finally {
      setPlacing(false);
    }
  }

  const notional = qty * price;

  return (
    <>
      <PageHeader
        title="Manual trade"
        subtitle="Live NIFTY 50 data via your connected Motilal Oswal account -- search a symbol, view the chart, place an order."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4 lg:col-span-2">
            <div className="rounded-xl border border-border bg-card p-5">
              <div className="flex items-center justify-between gap-4">
                <div>
                  <p className="text-xs uppercase tracking-widest text-muted-foreground">
                    {NIFTY50_ALL.find((s) => s.ticker === symbol)?.name}
                  </p>
                  <p className="mt-1 num text-3xl font-semibold">₹{price.toFixed(2)}</p>
                  {quote && (
                    <p
                      className={`num text-xs ${changePct >= 0 ? "text-success" : "text-destructive"}`}
                    >
                      {pct(changePct)} today
                    </p>
                  )}
                </div>
                <span className="flex items-center gap-1.5 rounded-full bg-success/10 px-3 py-1 text-xs text-success">
                  <Radio className="h-3 w-3" />
                  Live · Motilal Oswal
                </span>
              </div>

              {quote && (
                <div className="mt-4 grid grid-cols-2 gap-3 border-t border-border pt-4 text-xs sm:grid-cols-4">
                  <div>
                    <p className="text-muted-foreground">Open</p>
                    <p className="num font-medium">₹{quote.open.toFixed(2)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">High</p>
                    <p className="num font-medium">₹{quote.high.toFixed(2)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">Low</p>
                    <p className="num font-medium">₹{quote.low.toFixed(2)}</p>
                  </div>
                  <div>
                    <p className="text-muted-foreground">Prev close</p>
                    <p className="num font-medium">₹{quote.previous_close.toFixed(2)}</p>
                  </div>
                </div>
              )}

              <div className="mt-4">
                {isIndex ? (
                  <div className="flex h-[240px] items-center justify-center rounded-md border border-dashed border-border text-xs text-muted-foreground">
                    Chart not available for the index itself -- shown as a live level for reference.
                    Trade the underlying stocks, or use futures/options/an ETF (e.g. NIFTYBEES)
                    directly with your broker.
                  </div>
                ) : (
                  <MotilalPriceChart connectionId={connectionId} symbol={symbol} height={240} />
                )}
              </div>
            </div>
          </div>

          <div className="space-y-4">
            <Section title="Symbol" subtitle="NIFTY 50 index + its 50 constituents">
              <div className="p-4">
                <div className="relative">
                  <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="RELIANCE, TCS, NIFTY 50…"
                    className="pl-9"
                  />
                </div>
                <ul className="mt-2 max-h-40 overflow-y-auto rounded-md border border-border">
                  {results.map((s) => (
                    <li key={s.ticker}>
                      <button
                        onClick={() => {
                          setSymbol(s.ticker);
                          setSearch("");
                        }}
                        className={`flex w-full items-center justify-between px-3 py-2 text-left text-sm hover:bg-surface-2 ${s.ticker === symbol ? "bg-surface-2" : ""}`}
                      >
                        <span>
                          <span className="font-medium">{s.ticker}</span>{" "}
                          <span className="text-xs text-muted-foreground">· {s.name}</span>
                        </span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            </Section>

            {isIndex ? (
              <Section title="Order">
                <div className="p-4 text-xs text-muted-foreground">
                  NIFTY 50 is a reference index, not a directly tradeable equity -- select one of
                  its constituent stocks above to place an order.
                </div>
              </Section>
            ) : (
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
                          {c.account_label || "Motilal Oswal"} (live)
                        </option>
                      ))}
                    </select>
                    {venue !== PAPER_VENUE && (
                      <p className="mt-1 text-xs text-muted-foreground">
                        Real order via Motilal Oswal, using your connected account's login.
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
                    <label className="text-xs text-muted-foreground">Quantity</label>
                    <Input
                      type="number"
                      value={qty}
                      onChange={(e) => setQty(Number(e.target.value))}
                      className="mt-1"
                    />
                  </div>
                  {type !== "market" && (
                    <div>
                      <label className="text-xs text-muted-foreground">
                        {type === "limit" ? "Limit" : "Stop"} price
                      </label>
                      <Input
                        type="number"
                        step="0.05"
                        value={limitPrice}
                        onChange={(e) => setLimitPrice(Number(e.target.value))}
                        className="mt-1"
                      />
                    </div>
                  )}
                  <div className="flex justify-between border-t border-border pt-3 text-sm">
                    <span className="text-muted-foreground">Notional</span>
                    <span className="num">{inr(notional, { compact: true })}</span>
                  </div>
                  <Button
                    onClick={place}
                    disabled={placing}
                    className={cn(
                      "w-full",
                      side === "buy"
                        ? "bg-success text-success-foreground hover:bg-success/90"
                        : "bg-destructive text-destructive-foreground hover:bg-destructive/90",
                    )}
                  >
                    {placing ? "Placing…" : `${side === "buy" ? "Buy" : "Sell"} ${qty} ${symbol}`}
                  </Button>
                </div>
              </Section>
            )}
          </div>
        </div>
      </PageBody>
    </>
  );
}
