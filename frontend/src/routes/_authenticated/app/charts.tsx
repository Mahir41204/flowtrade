import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { marketApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { NIFTY50_INDEX_SYMBOL, isNifty50Index } from "@/lib/nifty50";
import { TradingChart } from "@/components/rf/trading-chart";
import { pct, price as formatPrice } from "@/lib/format";
import { Search, Radio } from "lucide-react";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/charts")({
  component: Charts,
});

// Same GET /api/market/* endpoints trade.tsx uses -- this page is the same
// price/chart surface with the order form and open-orders list removed, for
// anyone who just wants to look at a chart without the rest of Manual
// Trade's UI competing for space (see PageHeader's subtitle).
const POLL_MS = 10_000;

function Charts() {
  const { user } = useAuthUser();
  const [symbol, setSymbol] = useState("RELIANCE");
  const [search, setSearch] = useState("");

  const isIndex = isNifty50Index(symbol);

  const { data: quote, error: quoteError } = useQuery({
    queryKey: ["market-quote", symbol],
    queryFn: () => marketApi.quote(symbol),
    refetchInterval: POLL_MS,
    enabled: !isIndex,
    retry: (failureCount, err) => {
      if (err instanceof ApiError && err.status >= 400 && err.status < 500) return false;
      return failureCount < 2;
    },
  });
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
  const allSymbols = apiSymbols
    ? [{ ticker: NIFTY50_INDEX_SYMBOL, name: "Nifty 50 Index", sector: "Index" }, ...apiSymbols]
    : [];
  const symbolName = allSymbols.find((s) => s.ticker === symbol)?.name;
  const results = allSymbols.filter((s) => {
    const q = search.trim().toLowerCase();
    return !q || s.ticker.toLowerCase().includes(q) || s.name.toLowerCase().includes(q);
  });

  return (
    <>
      <PageHeader
        title="Charts"
        subtitle="Live NSE data for anyone logged in -- browse or search a symbol and look at its chart. No order form here; see Manual Trade to actually place one."
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="space-y-4">
            <Section
              title="Symbol"
              subtitle="NIFTY 50 index + the tracked NSE universe -- browse or search"
            >
              <div className="p-4">
                <div className="relative">
                  <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Browse below, or search: RELIANCE, TCS, NIFTY 50…"
                    className="pl-9"
                  />
                </div>
                <ul className="mt-2 max-h-[32rem] overflow-y-auto rounded-md border border-border">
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
                  {isIndex ? (
                    <p className="mt-1 text-sm text-muted-foreground">
                      Reference index -- not individually tracked here, see below
                    </p>
                  ) : (
                    <p
                      key={quote ? price.toFixed(2) : "--"}
                      className="value-flash -mx-1 mt-1 num px-1 text-3xl font-semibold"
                    >
                      {quote ? formatPrice(price) : "--"}
                    </p>
                  )}
                  {quote && (
                    <p
                      className={`num text-xs ${changePct >= 0 ? "text-success" : "text-destructive"}`}
                    >
                      {pct(changePct)} today
                    </p>
                  )}
                </div>
                {!isIndex &&
                  (quoteUntracked ? (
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
                          : "bg-muted text-muted-foreground",
                      )}
                    >
                      <Radio className="h-3 w-3" />
                      {quote?.source === "live" ? "Live · NSE" : "Simulated"}
                    </span>
                  ))}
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
            </div>

            {isIndex ? (
              <div className="flex h-[240px] items-center justify-center rounded-xl border border-dashed border-border text-xs text-muted-foreground">
                Chart not available for the index itself -- shown as a live level for reference.
              </div>
            ) : quoteUntracked ? (
              <div className="flex h-[240px] items-center justify-center rounded-xl border border-dashed border-border text-xs text-muted-foreground">
                {symbol} isn't in the tracked NSE universe yet -- no real-time chart available for
                it here.
              </div>
            ) : (
              <TradingChart symbol={symbol} height={560} />
            )}
          </div>
        </div>
      </PageBody>
    </>
  );
}
