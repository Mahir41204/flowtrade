import { createFileRoute } from "@tanstack/react-router";
import { useMemo, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { watchlistApi, marketApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { LivePriceSpark, LivePriceChart } from "@/components/rf/charts";
import { pct } from "@/lib/format";
import { Search, Star, Trash2, Radio } from "lucide-react";
import { toast } from "sonner";
import { cn } from "@/lib/utils";

export const Route = createFileRoute("/_authenticated/app/watchlist")({
  component: Watchlist,
});

// Matches portal-shell.tsx's own polling cadence for other "live-ish" data.
const POLL_MS = 15_000;

function Watchlist() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [search, setSearch] = useState("");
  const [selected, setSelected] = useState<string | null>(null);
  const [adding, setAdding] = useState<string | null>(null);

  const { data: items } = useQuery({
    queryKey: ["watchlist", user?.id],
    queryFn: () => watchlistApi.list(),
    enabled: !!user,
  });

  const symbols = (items ?? []).map((i) => i.symbol);
  const { data: quotes } = useQuery({
    queryKey: ["watchlist-quotes", symbols.join(",")],
    queryFn: () => marketApi.quotes(symbols),
    enabled: symbols.length > 0,
    refetchInterval: POLL_MS,
  });
  const { data: allSymbols } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });

  // The full 50-stock browsable list, minus whatever's already tracked --
  // shown in full (scrollable) so a user can browse rather than needing to
  // already know a ticker to type. Search narrows it, it doesn't gate it.
  const results = useMemo(() => {
    if (!allSymbols) return [];
    const already = new Set(symbols);
    const q = search.trim().toLowerCase();
    return allSymbols.filter(
      (s) =>
        !already.has(s.ticker) &&
        (!q || s.ticker.toLowerCase().includes(q) || s.name.toLowerCase().includes(q)),
    );
  }, [search, symbols, allSymbols]);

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
    if (selected === symbol) setSelected(null);
    toast.success(`${symbol} removed`);
  }

  const anyLive = Object.values(quotes ?? {}).some((q) => q.source === "live");

  return (
    <>
      <PageHeader
        title="Watchlist"
        subtitle="Quick access to the stocks you're tracking, with live prices."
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
          {items && items.length > 0 ? (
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
                        <p className="num font-medium">{q ? `₹${q.price.toFixed(2)}` : "—"}</p>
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
                          remove(item.symbol);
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
                                <span className="num text-foreground">₹{q.open.toFixed(2)}</span>
                              </span>
                              <span>
                                High{" "}
                                <span className="num text-foreground">₹{q.high.toFixed(2)}</span>
                              </span>
                              <span>
                                Low <span className="num text-foreground">₹{q.low.toFixed(2)}</span>
                              </span>
                              <span>
                                Prev close{" "}
                                <span className="num text-foreground">
                                  ₹{q.previous_close.toFixed(2)}
                                </span>
                              </span>
                              <span
                                className={cn(
                                  "rounded-full px-2 py-0.5",
                                  q.source === "live"
                                    ? "bg-success/10 text-success"
                                    : "bg-muted text-muted-foreground",
                                )}
                              >
                                {q.source === "live" ? "Live" : "Simulated"}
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
              body="Add NSE symbols from the list on the right to keep an eye on them."
            />
          )}
            </Section>
          </div>

          <div>
            <Section
              title="Add a symbol"
              subtitle={
                allSymbols ? `Browse all ${allSymbols.length} tracked NIFTY 50 stocks` : undefined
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
                      No match, or every NIFTY 50 stock is already on your watchlist.
                    </p>
                  )
                )}
              </div>
            </Section>
          </div>
        </div>
      </PageBody>
    </>
  );
}
