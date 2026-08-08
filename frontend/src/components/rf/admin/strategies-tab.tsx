import { useQuery } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { useMarketOpen } from "@/lib/use-market-status";
import { inr } from "@/lib/format";

/**
 * Per-strategy performance combined across every user who has ever deployed
 * it -- what a strategy's own backtest stats (shown on the marketplace card)
 * can't answer: how it's actually doing in the hands of real users. See
 * handlers.AdminHandler.GetStrategyPnL.
 */
export function StrategiesTab() {
  const { isOpen: marketOpen } = useMarketOpen();
  const { data: rows, isLoading } = useQuery({
    queryKey: ["adm-strategy-pnl"],
    queryFn: () => adminApi.strategyPnL(),
    refetchInterval: marketOpen ? 60_000 : false,
  });

  const sorted = [...(rows ?? [])].sort((a, b) => b.total_pnl - a.total_pnl);
  const deployed = sorted.filter((r) => r.num_automations > 0);
  const undeployed = sorted.filter((r) => r.num_automations === 0);

  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead className="text-xs uppercase text-muted-foreground">
          <tr>
            <th className="p-4 text-left">Strategy</th>
            <th className="p-4 text-right">Users</th>
            <th className="p-4 text-right">Automations</th>
            <th className="p-4 text-right">Running</th>
            <th className="p-4 text-right">Capital allocated</th>
            <th className="p-4 text-right">Deployed</th>
            <th className="p-4 text-right">Realized P/L</th>
            <th className="p-4 text-right">Unrealized P/L</th>
            <th className="p-4 text-right">Total P/L</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border">
          {deployed.map((r) => (
            <tr key={r.strategy_id}>
              <td className="p-4 font-medium">{r.name}</td>
              <td className="num p-4 text-right">{r.num_users}</td>
              <td className="num p-4 text-right">{r.num_automations}</td>
              <td className="num p-4 text-right">{r.num_running}</td>
              <td className="num p-4 text-right">{inr(r.total_capital)}</td>
              <td className="num p-4 text-right text-muted-foreground">
                {inr(r.deployed_capital)}
              </td>
              <td
                className={`num p-4 text-right ${r.realized_pnl >= 0 ? "text-success" : "text-destructive"}`}
              >
                {inr(r.realized_pnl, { sign: true })}
              </td>
              <td
                className={`num p-4 text-right ${r.unrealized_pnl >= 0 ? "text-success" : "text-destructive"}`}
              >
                {inr(r.unrealized_pnl, { sign: true })}
              </td>
              <td
                className={`num p-4 text-right font-medium ${r.total_pnl >= 0 ? "text-success" : "text-destructive"}`}
              >
                {inr(r.total_pnl, { sign: true })}
              </td>
            </tr>
          ))}
        </tbody>
      </table>

      {!isLoading && deployed.length === 0 && (
        <p className="p-8 text-center text-sm text-muted-foreground">
          No strategy has been deployed by any user yet.
        </p>
      )}

      {undeployed.length > 0 && (
        <p className="border-t border-border p-4 text-xs text-muted-foreground">
          {undeployed.length} strategy(ies) with no deployments yet: {undeployed.map((r) => r.name).join(", ")}
        </p>
      )}
    </div>
  );
}
