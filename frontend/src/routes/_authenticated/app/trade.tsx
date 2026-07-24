import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { tradesApi, brokersApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { NSE_SYMBOLS } from "@/lib/nse";
import { marketFeed } from "@/lib/providers/market/simulated";
import { PriceChart } from "@/components/rf/charts";
import { inr, pct } from "@/lib/format";
import { toast } from "sonner";
import { Search } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/trade")({
  component: ManualTrade,
});

// "paper" or a real BrokerConnection.id -- only connections for brokers with
// a real adapter (Motilal Oswal today) are offered as a venue, since every
// other broker code is still a placeholder that can't actually execute.
const PAPER_VENUE = "paper";

function ManualTrade() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [symbol, setSymbol] = useState("RELIANCE");
  const [search, setSearch] = useState("");
  const [side, setSide] = useState<"buy" | "sell">("buy");
  const [type, setType] = useState<"market" | "limit" | "stop">("market");
  const [qty, setQty] = useState(10);
  const [limitPrice, setLimitPrice] = useState(0);
  const [quote, setQuote] = useState(marketFeed.getQuote(symbol));
  const [placing, setPlacing] = useState(false);
  const [venue, setVenue] = useState<string>(PAPER_VENUE);

  const { data: connections } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: () => brokersApi.list(),
    enabled: !!user,
  });
  const liveVenues = (connections ?? []).filter(
    (c) => c.broker === "motilal_oswal" && c.status === "connected",
  );

  useEffect(() => {
    const t = setInterval(() => setQuote(marketFeed.getQuote(symbol)), 1500);
    return () => clearInterval(t);
  }, [symbol]);

  const results = NSE_SYMBOLS.filter(
    (s) =>
      !search ||
      s.ticker.toLowerCase().includes(search.toLowerCase()) ||
      s.name.toLowerCase().includes(search.toLowerCase()),
  ).slice(0, 8);

  async function place() {
    if (!user) return;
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

  const notional = qty * quote.price;

  return (
    <>
      <PageHeader
        title="Manual trade"
        subtitle="Search a symbol, view live sim price, place a paper order."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4 lg:col-span-2">
            <div className="rounded-xl border border-border bg-card p-5">
              <div className="flex items-center justify-between gap-4">
                <div>
                  <p className="text-xs uppercase tracking-widest text-muted-foreground">
                    {NSE_SYMBOLS.find((s) => s.ticker === symbol)?.name}
                  </p>
                  <p className="mt-1 num text-3xl font-semibold">₹{quote.price.toFixed(2)}</p>
                  <p
                    className={`num text-xs ${quote.changePct >= 0 ? "text-success" : "text-destructive"}`}
                  >
                    {pct(quote.changePct)} today
                  </p>
                </div>
                <div className="flex items-center gap-1 text-xs text-success">
                  <div className="h-1.5 w-1.5 rounded-full bg-success animate-pulse" /> live
                </div>
              </div>
              <div className="mt-4">
                <PriceChart symbol={symbol} height={240} />
              </div>
            </div>
          </div>

          <div className="space-y-4">
            <Section title="Symbol">
              <div className="p-4">
                <div className="relative">
                  <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="RELIANCE, TCS…"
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
                        <span className="text-xs text-muted-foreground">{s.sector}</span>
                      </button>
                    </li>
                  ))}
                </ul>
              </div>
            </Section>

            <Section title="Order">
              <div className="space-y-4 p-4">
                <div>
                  <label className="text-xs text-muted-foreground">Execute via</label>
                  <select
                    value={venue}
                    onChange={(e) => setVenue(e.target.value)}
                    className="mt-1 w-full rounded-md border border-border bg-surface px-3 py-2 text-sm"
                  >
                    <option value={PAPER_VENUE}>Paper (simulated)</option>
                    {liveVenues.map((c) => (
                      <option key={c.id} value={c.id}>
                        {c.account_label || "Motilal Oswal"} (live)
                      </option>
                    ))}
                  </select>
                  {venue !== PAPER_VENUE && (
                    <p className="mt-1 text-xs text-muted-foreground">
                      Real order via Motilal Oswal. Requires Interactive API credentials to be
                      configured server-side.
                    </p>
                  )}
                </div>
                <div className="grid grid-cols-2 gap-2">
                  <button
                    onClick={() => setSide("buy")}
                    className={`rounded-md border py-2 text-sm font-medium ${side === "buy" ? "border-success bg-success/10 text-success" : "border-border"}`}
                  >
                    Buy
                  </button>
                  <button
                    onClick={() => setSide("sell")}
                    className={`rounded-md border py-2 text-sm font-medium ${side === "sell" ? "border-destructive bg-destructive/10 text-destructive" : "border-border"}`}
                  >
                    Sell
                  </button>
                </div>
                <div className="grid grid-cols-3 gap-2 text-xs">
                  {(["market", "limit", "stop"] as const).map((t) => (
                    <button
                      key={t}
                      onClick={() => setType(t)}
                      className={`rounded-md border py-2 uppercase tracking-widest ${type === t ? "border-primary bg-primary/10 text-primary" : "border-border text-muted-foreground"}`}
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
                  className={`w-full ${side === "buy" ? "bg-success text-success-foreground hover:bg-success/90" : "bg-destructive text-destructive-foreground hover:bg-destructive/90"}`}
                >
                  {placing ? "Placing…" : `${side === "buy" ? "Buy" : "Sell"} ${qty} ${symbol}`}
                </Button>
              </div>
            </Section>
          </div>
        </div>
      </PageBody>
    </>
  );
}
