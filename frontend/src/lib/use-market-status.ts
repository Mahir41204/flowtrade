import { useQuery } from "@tanstack/react-query";
import { marketApi } from "@/lib/api/resources";
import { useAuthUser } from "@/lib/use-auth";

/**
 * Whether NSE is currently in session -- the single source every
 * market-price-dependent poll (quotes, candles, mark-to-market P&L) checks
 * before deciding whether to keep refetching.
 *
 * This query itself keeps polling regardless of `isOpen`: it's the one
 * thing that has to keep checking in order to ever notice the market
 * re-opening. Every OTHER query gates its own `refetchInterval` on this
 * hook's `isOpen` instead of running unconditionally -- outside NSE hours,
 * prices aren't moving, so polling them is pure wasted bandwidth against
 * data that hasn't changed. The last successful fetch stays on screen as
 * the "as of market close" figure; nothing is cleared when polling stops.
 *
 * Same 5-minute cadence as the dashboard's original inline version of this
 * check -- the only things that change `open` are the clock crossing
 * 9:00/15:35 IST (close moved from 15:30 on 2026-08-03, see backend
 * risk.IsMarketOpen's doc comment) or the calendar day changing, neither of
 * which needs second-level freshness.
 */
export function useMarketOpen() {
  const { user } = useAuthUser();
  const { data, isLoading } = useQuery({
    queryKey: ["market-status"],
    queryFn: () => marketApi.status(),
    enabled: !!user,
    refetchInterval: 5 * 60 * 1000,
  });
  return { isOpen: data?.open ?? false, reason: data?.reason, isLoading };
}
