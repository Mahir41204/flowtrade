import { createFileRoute } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { watchlistApi, marketApi, positionsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser, useFeatureFlag } from "@/lib/use-auth";
import { useMarketOpen } from "@/lib/use-market-status";
import { FLAG_SINGLE_STOCK_FUTURES } from "@/lib/feature-flags";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { LivePriceSpark, LivePriceChart } from "@/components/rf/charts-lazy";
import { pct, price } from "@/lib/format";
import { Search, Star, Trash2, Radio } from "lucide-react";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/watchlist")({
  component: Watchlist,
});

// Matches portal-shell.tsx's own polling cadence for other "live-ish" data.
const POLL_MS = 15_000;

// A brand-new account's watchlist starts empty, and it's also the trading
// universe (see engine.ResolveUniverse) -- so a new user staring at a blank
// list doesn't just have nothing to look at, they have nothing a strategy
// could trade either. These are large, recognizable names spanning several
// sectors, offered as one-click adds rather than requiring the user to
// already know what to search for.
const STARTER_SYMBOLS = [
  "RELIANCE",
  "TCS",
  "HDFCBANK",
  "INFY",
  "ICICIBANK",
  "ITC",
  "BHARTIARTL",
  "SBIN",
];

function Watchlist() {
  const { user } = useAuthUser();
  const { isOpen: marketOpen } = useMarketOpen();
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const [adding, setAdding] = useState<string | null>(null);
  const [confirmRemove, setConfirmRemove] = useState<string | null>(null);

  const { data: items, isLoading: itemsLoading } = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user,
  });

  // Open positions, so removal can warn when a symbol is actually held. The
  // watchlist is also the trading universe (see engine.ResolveUniverse), so
  // removing a symbol you hold takes it out of what your strategies consider
  // -- and the position keeps existing regardless.
  const { data: positions } = useQuery({
    queryKey: ["positions", user?.id],
    queryFn: () => positionsApi.list(),
    enabled: !!user,
  });
  const heldSymbols = new Set(
    (positions ?? []).filter((p) => Number(p.qty) > 0).map((p) => p.symbol),
  );

  const symbols = (items ?? []).map((i) => i.symbol);
  const { data: quotes } = useQuery({
    queryKey: ["watchlist-quotes", symbols.join(",")],
    queryFn: () => marketApi.quotes(symbols),
    enabled: symbols.length > 0,
    refetchInterval: marketOpen ? POLL_MS : false,
  });
  const { data: allSymbols } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });
  // Single-stock futures are watchlistable too (they're a real, separately
  // tradeable series -- see marketdata.FUTUnderlyings) but live in their own
  // catalog endpoint, gated the same way the deploy page already gates them:
  // admins always see it, everyone else once the flag is on.
  const canUseFutures = useFeatureFlag(FLAG_SINGLE_STOCK_FUTURES);
  const { data: futuresSymbols } = useQuery({
    queryKey: ["market-futures-symbols"],
    queryFn: () => marketApi.futuresSymbols(),
    enabled: !!user && canUseFutures,
    staleTime: 60 * 60_000,
  });

  // The full browsable list, minus whatever's already tracked -- shown in
  // full (scrollable) so a user can browse rather than needing to already
  // know a ticker to type. Search narrows it, it doesn't gate it.
  const results = useMemo(() => {
    if (!allSymbols) return [];
    const already = new Set(symbols);
    const q = search.trim().toLowerCase();
    const combined = futuresSymbols ? [...allSymbols, ...futuresSymbols] : allSymbols;
    return combined.filter(
      (s) =>
        !already.has(s.ticker) &&
        (!q || s.ticker.toLowerCase().includes(q) || s.name.toLowerCase().includes(q)),
    );
  }, [search, symbols, allSymbols, futuresSymbols]);

  async function add(symbol: string) {
    setAdding(symbol);
    try {
      await watchlistApi.add(symbol);
      qc.invalidateQueries({ queryKey: ["watchlist", user?.id] });
      setSearch("");
      toast.success(`${symbol} added to watchlist`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to add symbol");
    } finally {
      setAdding(null);
    }
  }

  async function remove(symbol: string) {
    await watchlistApi.remove(symbol);
    qc.invalidateQueries({ queryKey: ["watchlist", user?.id] });
    qc.invalidateQueries({ queryKey: ["positions", user?.id] });
    if (selected === symbol) setSelected(null);
    setConfirmRemove(null);
    toast.success(`${symbol} removed from your watchlist and trading universe`);
  }

  const anyLive = Object.values(quotes ?? {}).some((q) => q.source === "live");

  return (
    <>
      <PageHeader
        title="Watchlist"
        subtitle="The stocks you're tracking -- and the pool your deployed strategies are allowed to trade."
        actions={
          <span
            className={cn(
              "flex items-center gap-1.5 rounded-full px-3 py-1 text-xs",
              anyLive ? "bg-success/10 text-success" : "bg-muted text-muted-foreground",
            )}
          >
            <Radio className="h-3 w-3" />
            {anyLive ? "Live NSE data" : "Simulated data"}
          </span>
        }
      />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-3">
          <div className="lg:col-span-2">
            <Section title={`Tracked symbols (${(items ?? []).length})`}>
              {itemsLoading ? (
                <div className="space-y-4 p-5">
                  {Array.from({ length: 5 }).map((_, i) => (
                    <div key={i} className="flex items-center justify-between gap-4">
                      <Skeleton className="h-4 w-40" />
                      <Skeleton className="h-4 w-16" />
                    </div>
                  ))}
                </div>
              ) : items && items.length > 0 ? (
                <div className="divide-y divide-border">
                  {items.map((item) => {
                    const q = quotes?.[item.symbol];
                    const isSelected = selected === item.symbol;
                    return (
                      <div key={item.id}>
                        <button
                          onClick={() => setSelected(isSelected ? null : item.symbol)}
                          className={cn(
                            "grid w-full grid-cols-[1fr_auto_auto_auto] items-center gap-4 px-5 py-4 text-left transition-colors hover:bg-surface-2",
                            isSelected && "bg-surface-2",
                          )}
                        >
                          <div className="min-w-0">
                            <div className="flex items-center gap-2">
                              <Star className="h-3.5 w-3.5 fill-primary text-primary" />
                              <p className="font-medium">{item.symbol}</p>
                              <span className="rounded-full border border-border bg-surface px-1.5 py-0.5 text-[10px] text-muted-foreground">
                                {item.sector}
                              </span>
                            </div>
                            <p className="truncate text-xs text-muted-foreground">
                              {item.name}
                              {item.notes && <> · {item.notes}</>}
                            </p>
                          </div>
                          <div className="hidden w-28 md:block">
                            <LivePriceSpark symbol={item.symbol} height={32} points={24} />
                          </div>
                          <div className="text-right">
                            <p
                              key={q ? q.price.toFixed(2) : "—"}
                              className="value-flash -mx-1 num px-1 font-medium"
                            >
                              {q ? price(q.price) : "—"}
                            </p>
                            {q && (
                              <p
                                className={cn(
                                  "num text-xs",
                                  q.change_percent >= 0 ? "text-success" : "text-destructive",
                                )}
                              >
                                {pct(q.change_percent)}
                              </p>
                            )}
                          </div>
                          <Button
                            variant="ghost"
                            size="icon"
                            className="h-8 w-8"
                            onClick={(e) => {
                              e.stopPropagation();
                              setConfirmRemove(item.symbol);
                            }}
                            aria-label={`Remove ${item.symbol}`}
                          >
                            <Trash2 className="h-4 w-4 text-destructive" />
                          </Button>
                        </button>

                        {isSelected && (
                          <div className="border-t border-border bg-surface/40 p-4">
                            <div className="mb-3 flex flex-wrap items-center gap-4 text-xs text-muted-foreground">
                              {q && (
                                <>
                                  <span>
                                    Open{" "}
                                    <span className="num text-foreground">
                                      {price(q.open)}
                                    </span>
                                  </span>
                                  <span>
                                    High{" "}
                                    <span className="num text-foreground">
                                      {price(q.high)}
                                    </span>
                                  </span>
                                  <span>
                                    Low{" "}
                                    <span className="num text-foreground">{price(q.low)}</span>
                                  </span>
                                  <span>
                                    Prev close{" "}
                                    <span className="num text-foreground">
                                      {price(q.previous_close)}
                                    </span>
                                  </span>
                                  <span
                                    className={cn(
                                      "rounded-full px-2 py-0.5",
                                      q.source === "live"
                                        ? "bg-success/10 text-success"
                                        : q.source === "eod"
                                          ? "bg-amber-500/10 text-amber-600"
                                          : "bg-muted text-muted-foreground",
                                    )}
                                  >
                                    {q.source === "live"
                                      ? "Live"
                                      : q.source === "eod"
                                        ? "EOD"
                                        : "Simulated"}
                                  </span>
                                </>
                              )}
                            </div>
                            <LivePriceChart symbol={item.symbol} height={260} />
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              ) : (
                <Empty
                  title="Your watchlist is empty"
                  body="Add NSE symbols from the list on the right, or start with a few well-known names:"
                  cta={
                    <div className="flex flex-wrap justify-center gap-2">
                      {STARTER_SYMBOLS.map((sym) => (
                        <Button
                          key={sym}
                          variant="outline"
                          size="sm"
                          disabled={adding === sym}
                          onClick={() => add(sym)}
                        >
                          {adding === sym ? "Adding…" : `+ ${sym}`}
                        </Button>
                      ))}
                    </div>
                  }
                />
              )}
            </Section>
          </div>

          <div>
            <Section
              title="Add a symbol"
              subtitle={
                allSymbols
                  ? `Browse all ${allSymbols.length + (futuresSymbols?.length ?? 0)} tracked NSE symbols${futuresSymbols?.length ? " (incl. futures)" : ""}`
                  : undefined
              }
            >
              <div className="p-4">
                <div className="relative">
                  <Search className="absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                  <Input
                    value={search}
                    onChange={(e) => setSearch(e.target.value)}
                    placeholder="Search or browse NSE symbols…"
                    className="pl-9"
                  />
                </div>
                {results.length > 0 ? (
                  <ul className="mt-2 max-h-[32rem] overflow-y-auto rounded-md border border-border">
                    {results.map((s) => (
                      <li key={s.ticker} className="border-b border-border last:border-none">
                        <button
                          onClick={() => add(s.ticker)}
                          disabled={adding === s.ticker}
                          className="flex w-full items-center justify-between gap-2 px-3 py-2 text-left text-sm hover:bg-surface-2"
                        >
                          <span className="min-w-0">
                            <span className="font-medium">{s.ticker}</span>
                            <span className="block truncate text-xs text-muted-foreground">
                              {s.name}
                            </span>
                            <span className="mt-0.5 inline-block rounded-full border border-border bg-surface px-1.5 py-0.5 text-[10px] text-muted-foreground">
                              {s.sector}
                            </span>
                          </span>
                          <span className="shrink-0 text-xs text-primary">
                            {adding === s.ticker ? "Adding…" : "+ Add"}
                          </span>
                        </button>
                      </li>
                    ))}
                  </ul>
                ) : (
                  allSymbols && (
                    <p className="mt-2 text-xs text-muted-foreground">
                      No match, or every tracked symbol is already on your watchlist.
                    </p>
                  )
                )}
              </div>
            </Section>
          </div>
        </div>
      </PageBody>

      {/* Removal used to be one unconfirmed click on a page framed as "the
          stocks you're tracking". It is not just a display change: the
          watchlist IS the trading universe (engine.ResolveUniverse), so
          removing a symbol takes it out of what every deployed strategy
          considers. Any position in it stays open and the strategy that
          opened it can no longer rebalance out of it -- only an explicit
          manual sell, or resuming coverage by re-adding it, will close it. */}
      {confirmRemove && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-6">
            <h2 className="text-lg font-medium">Remove {confirmRemove}?</h2>
            <p className="mt-2 text-sm text-muted-foreground">
              Your watchlist is also the pool your deployed strategies trade from. Removing{" "}
              {confirmRemove} stops every automation from considering it.
            </p>
            {heldSymbols.has(confirmRemove) && (
              <div className="mt-3 rounded-md border border-warning/30 bg-warning/5 p-3 text-xs text-warning">
                <p className="font-medium">You currently hold {confirmRemove}.</p>
                <p className="mt-1">
                  The position stays open, but your strategies will no longer rebalance out of it.
                  Close it from the Manual Trade page first if you don't want to keep it, or leave{" "}
                  {confirmRemove} on the watchlist so the strategy can manage its own exit.
                </p>
              </div>
            )}
            <div className="mt-5 flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setConfirmRemove(null)}>
                Cancel
              </Button>
              <Button
                size="sm"
                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                onClick={() => remove(confirmRemove)}
              >
                Remove anyway
              </Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
