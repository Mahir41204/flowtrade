import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";
import { portfoliosApi, positionsApi, ordersApi, marketApi } from "@/lib/api/resources";
import { useAuthUser, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_SINGLE_STOCK_FUTURES } from "@/lib/feature-flags";
import { useMarketOpen } from "@/lib/use-market-status";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Side, PnL } from "@/components/rf/badges";
import { Skeleton } from "@/components/ui/skeleton";
import { useIsMobile } from "@/hooks/use-mobile";
import { inr, pct, dateTime, price } from "@/lib/format";
import { LivePriceChart, LivePriceSpark } from "@/components/rf/charts-lazy";

export const Route = createFileRoute("/_authenticated/app/paper")({
  component: PaperTrading,
});

function PaperTrading() {
  const { user } = useAuthUser();
  const { isOpen: marketOpen } = useMarketOpen();
  const isMobile = useIsMobile();

  const { data: portfolio, isLoading: portfolioLoading } = useQuery({
    queryKey: ["paper-portfolio", user?.id],
    queryFn: () => portfoliosApi.paper(),
    enabled: !!user,
  });
  const { data: positions, isLoading: positionsLoading } = useQuery({
    queryKey: ["paper-positions", user?.id, portfolio?.id],
    queryFn: () => positionsApi.list({ portfolioId: portfolio!.id }),
    enabled: !!portfolio,
  });
  const { data: orders } = useQuery({
    queryKey: ["paper-orders", user?.id],
    queryFn: () => ordersApi.list({ mode: "paper", limit: 15 }),
    enabled: !!user,
  });
  const symbols = [...new Set((positions ?? []).map((p) => p.symbol))];
  const { data: quoteMap } = useQuery({
    queryKey: ["paper-quotes", symbols.join(",")],
    queryFn: () => marketApi.quotes(symbols),
    enabled: symbols.length > 0,
    refetchInterval: marketOpen ? 15_000 : false,
  });
  const { data: symbolMeta } = useQuery({
    queryKey: ["market-symbols"],
    queryFn: () => marketApi.symbols(),
    enabled: !!user,
    staleTime: 60 * 60_000,
  });
  // A held futures position's name/sector never resolved against the
  // equity-only symbolMeta list above. Same gate as the deploy page/
  // watchlist/manual trade.
  const canUseFutures = useFeatureFlag(FLAG_SINGLE_STOCK_FUTURES);
  const { data: futuresSymbolMeta } = useQuery({
    queryKey: ["market-futures-symbols"],
    queryFn: () => marketApi.futuresSymbols(),
    enabled: !!user && canUseFutures,
    staleTime: 60 * 60_000,
  });
  const allSymbolMeta = futuresSymbolMeta
    ? [...(symbolMeta ?? []), ...futuresSymbolMeta]
    : symbolMeta;

  function ltpFor(symbol: string, fallback: number): number {
    return quoteMap?.[symbol]?.price ?? fallback;
  }

  const cash = Number(portfolio?.cash ?? 0);
  const equity = (positions ?? []).reduce(
    (s, p) => s + Number(p.qty) * ltpFor(p.symbol, Number(p.avg_cost)),
    0,
  );
  const total = cash + equity;
  const unrealized = (positions ?? []).reduce(
    (s, p) => s + Number(p.qty) * (ltpFor(p.symbol, Number(p.avg_cost)) - Number(p.avg_cost)),
    0,
  );

  return (
    <>
      <PageHeader
        title="Paper trading"
        subtitle="Practice at scale — with the same engine as live."
      />
      <PageBody>
        <div className="grid gap-4 md:grid-cols-4">
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase tracking-widest text-muted-foreground">Total value</p>
            {portfolioLoading ? (
              <Skeleton className="mt-2 h-8 w-28" />
            ) : (
              <p className="num mt-2 text-2xl font-semibold">{inr(total)}</p>
            )}
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase tracking-widest text-muted-foreground">Cash</p>
            {portfolioLoading ? (
              <Skeleton className="mt-2 h-8 w-28" />
            ) : (
              <p className="num mt-2 text-2xl font-semibold">{inr(cash)}</p>
            )}
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase tracking-widest text-muted-foreground">Equity</p>
            {positionsLoading ? (
              <Skeleton className="mt-2 h-8 w-28" />
            ) : (
              <p className="num mt-2 text-2xl font-semibold">{inr(equity)}</p>
            )}
          </div>
          <div className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase tracking-widest text-muted-foreground">
              Unrealized P/L
            </p>
            {positionsLoading ? (
              <Skeleton className="mt-2 h-8 w-28" />
            ) : (
              <PnL value={unrealized} className="mt-2 block text-2xl font-semibold" />
            )}
          </div>
        </div>

        <Section title="Open positions">
          {positionsLoading ? (
            <div className="space-y-3 p-5">
              {Array.from({ length: 4 }).map((_, i) => (
                <Skeleton key={i} className="h-8 w-full" />
              ))}
            </div>
          ) : positions && positions.length > 0 && isMobile ? (
            <div className="divide-y divide-border">
              {positions.map((p) => {
                const ltp = ltpFor(p.symbol, Number(p.avg_cost));
                const value = Number(p.qty) * ltp;
                const pl = value - Number(p.qty) * Number(p.avg_cost);
                const plPct = ((ltp - Number(p.avg_cost)) / Number(p.avg_cost)) * 100;
                const meta = allSymbolMeta?.find((s) => s.ticker === p.symbol);
                return (
                  <div key={p.id} className="p-4">
                    <div className="flex items-start justify-between gap-2">
                      <div className="min-w-0">
                        <p className="font-medium">{p.symbol}</p>
                        {meta && (
                          <p className="truncate text-xs text-muted-foreground">
                            {meta.name} · {meta.sector}
                          </p>
                        )}
                      </div>
                      <PnL value={pl} suffix={`(${pct(plPct)})`} className="shrink-0" />
                    </div>
                    <div className="mt-2 grid grid-cols-4 gap-2 text-xs">
                      <div>
                        <p className="text-muted-foreground">Qty</p>
                        <p className="num">{Number(p.qty)}</p>
                      </div>
                      <div>
                        <p className="text-muted-foreground">Avg</p>
                        <p className="num">{price(Number(p.avg_cost))}</p>
                      </div>
                      <div>
                        <p className="text-muted-foreground">LTP</p>
                        <p className="num">{price(ltp)}</p>
                      </div>
                      <div>
                        <p className="text-muted-foreground">Value</p>
                        <p className="num">{inr(value)}</p>
                      </div>
                    </div>
                    <div className="mt-2">
                      <LivePriceSpark symbol={p.symbol} height={28} points={30} />
                    </div>
                  </div>
                );
              })}
            </div>
          ) : positions && positions.length > 0 ? (
            <div className="overflow-x-auto">
              <table className="w-full text-sm">
                <thead className="text-xs uppercase text-muted-foreground">
                  <tr>
                    <th className="px-5 py-3 text-left">Symbol</th>
                    <th className="px-5 py-3 text-right">Qty</th>
                    <th className="px-5 py-3 text-right">Avg</th>
                    <th className="px-5 py-3 text-right">LTP</th>
                    <th className="px-5 py-3 text-right">Value</th>
                    <th className="px-5 py-3 text-right">P/L</th>
                    <th className="px-5 py-3">Chart</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-border">
                  {positions.map((p) => {
                    const ltp = ltpFor(p.symbol, Number(p.avg_cost));
                    const value = Number(p.qty) * ltp;
                    const pl = value - Number(p.qty) * Number(p.avg_cost);
                    const plPct = ((ltp - Number(p.avg_cost)) / Number(p.avg_cost)) * 100;
                    const meta = allSymbolMeta?.find((s) => s.ticker === p.symbol);
                    return (
                      <tr key={p.id}>
                        <td className="px-5 py-3">
                          <p className="font-medium">
                            {p.symbol}
                            {p.instrument_type === "futures" && (
                              <span className="ml-1.5 rounded bg-amber-500/15 px-1 py-0.5 text-[10px] font-semibold text-amber-600">
                                FUT
                              </span>
                            )}
                          </p>
                          {meta && (
                            <p className="text-xs text-muted-foreground">
                              {meta.name} · {meta.sector}
                            </p>
                          )}
                        </td>
                        <td className="num px-5 py-3 text-right">
                          {Number(p.qty)}
                          {p.instrument_type === "futures" && p.lot_size ? (
                            <span className="ml-1 text-xs text-muted-foreground">
                              ({Number(p.qty) / p.lot_size} lot
                              {Number(p.qty) / p.lot_size === 1 ? "" : "s"})
                            </span>
                          ) : null}
                        </td>
                        <td className="num px-5 py-3 text-right">{price(Number(p.avg_cost))}</td>
                        <td className="num px-5 py-3 text-right">{price(ltp)}</td>
                        <td className="num px-5 py-3 text-right">{inr(value)}</td>
                        <td className="px-5 py-3 text-right">
                          <PnL value={pl} suffix={`(${pct(plPct)})`} />
                        </td>
                        <td className="w-32 px-5 py-2">
                          <LivePriceSpark symbol={p.symbol} height={28} points={30} />
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          ) : (
            <div className="p-6 text-sm text-muted-foreground">
              No paper positions yet. Deploy a strategy in paper mode to start.
            </div>
          )}
        </Section>

        <Section
          title="Recent orders"
          actions={
            <Link to="/app/trades" className="text-xs text-primary hover:underline">
              View all →
            </Link>
          }
        >
          {orders && orders.length > 0 ? (
            <ul className="divide-y divide-border">
              {orders.map((o) => (
                <li key={o.id} className="px-5 py-3 text-sm">
                  <div className="flex items-center justify-between">
                    <p>
                      <Side side={o.side} /> {Number(o.qty)} {o.symbol}
                    </p>
                    <span
                      className={`num text-[10px] uppercase ${o.status === "rejected" ? "text-destructive" : "text-muted-foreground"}`}
                    >
                      {o.status}
                    </span>
                  </div>
                  <p className="num mt-0.5 text-[11px] text-muted-foreground">
                    {dateTime(o.created_at)}
                  </p>
                  {o.reason && <p className="mt-0.5 text-xs text-muted-foreground">{o.reason}</p>}
                </li>
              ))}
            </ul>
          ) : (
            <div className="p-6 text-sm text-muted-foreground">No orders yet.</div>
          )}
        </Section>
      </PageBody>
    </>
  );
}
