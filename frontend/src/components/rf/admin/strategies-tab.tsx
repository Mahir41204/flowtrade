import { useQuery, useQueryClient } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { useMarketOpen } from "@/lib/use-market-status";
import { inr, relTime } from "@/lib/format";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import type { OpenPromptDialog } from "@/components/rf/admin/prompt-dialog";

/**
 * Per-strategy performance combined across every user who has ever deployed
 * it -- what a strategy's own backtest stats (shown on the marketplace card)
 * can't answer: how it's actually doing in the hands of real users. See
 * handlers.AdminHandler.GetStrategyPnL.
 */
export function StrategiesTab({
  canTradingOps,
  openPromptDialog,
}: {
  canTradingOps: boolean;
  openPromptDialog: OpenPromptDialog;
}) {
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
    <>
      <div className="rounded-xl border border-border bg-card">
        <StrategyReportsSection
          canTradingOps={canTradingOps}
          openPromptDialog={openPromptDialog}
        />
      </div>
      <div className="overflow-x-auto rounded-xl border border-border bg-card">
        <table className="w-full text-sm">
          <thead className="text-xs uppercase text-muted-foreground">
            <tr>
              <th className="p-4 text-left">Strategy</th>
              <th className="p-4 text-right">Users</th>
              <th className="p-4 text-right">Automations</th>
              {/* Backend counts running + suspended (see
                  models.Automation.IsEvaluated) -- "Active" rather than
                  "Running" so the header doesn't undersell a
                  Risk-Engine-suspended automation as not counted here.
                  Found 2026-09-21. */}
              <th className="p-4 text-right">Active</th>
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
            {undeployed.length} strategy(ies) with no deployments yet:{" "}
            {undeployed.map((r) => r.name).join(", ")}
          </p>
        )}
      </div>
    </>
  );
}

/**
 * Community-strategy moderation queue -- open reports first, see
 * handlers.AdminHandler.ListStrategyReports/ResolveStrategyReport. "Dismiss"
 * resolves without touching the strategy (no note needed -- a report can be
 * groundless); "Unpublish" resolves AND flips the strategy's IsPublic to
 * false, reusing the same required-reason prompt KYC rejection already uses
 * so the decision has a note attached either way.
 */
function StrategyReportsSection({
  canTradingOps,
  openPromptDialog,
}: {
  canTradingOps: boolean;
  openPromptDialog: OpenPromptDialog;
}) {
  const qc = useQueryClient();
  const { data: reports, isLoading } = useQuery({
    queryKey: ["adm-strategy-reports"],
    queryFn: () => adminApi.strategyReports("open"),
  });

  async function resolve(id: string, note: string, unpublish: boolean) {
    try {
      await adminApi.resolveStrategyReport(id, note, unpublish);
      qc.invalidateQueries({ queryKey: ["adm-strategy-reports"] });
      qc.invalidateQueries({ queryKey: ["adm-strategy-pnl"] });
      toast.success(unpublish ? "Report resolved -- strategy unpublished" : "Report dismissed");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to resolve report");
    }
  }

  function unpublish(id: string) {
    openPromptDialog({
      title: "Unpublish strategy",
      description: "Reason -- kept with the report as a record of this decision. Required.",
      required: true,
      submitLabel: "Unpublish",
      onSubmit: (note) => resolve(id, note, true),
    });
  }

  if (isLoading) {
    return <div className="p-6 text-sm text-muted-foreground">Loading reports…</div>;
  }
  if ((reports ?? []).length === 0) {
    return (
      <div className="p-6 text-sm text-muted-foreground">
        No open reports on any community-submitted strategy.
      </div>
    );
  }

  return (
    <div>
      <p className="p-4 pb-0 text-xs uppercase tracking-widest text-muted-foreground">
        Reported strategies
      </p>
      <ul className="divide-y divide-border">
        {(reports ?? []).map((r) => (
          <li key={r.id} className="flex items-center justify-between gap-4 p-4 text-sm">
            <div className="min-w-0">
              <p className="text-xs text-muted-foreground">
                Strategy {r.strategy_id.slice(0, 8)} · reported {relTime(r.created_at)}
              </p>
              <p className="mt-1">{r.reason}</p>
            </div>
            <div className="flex shrink-0 gap-2">
              <Button
                size="sm"
                variant="outline"
                disabled={!canTradingOps}
                onClick={() => resolve(r.id, "", false)}
              >
                Dismiss
              </Button>
              <Button
                size="sm"
                variant="destructive"
                disabled={!canTradingOps}
                onClick={() => unpublish(r.id)}
              >
                Unpublish
              </Button>
            </div>
          </li>
        ))}
      </ul>
    </div>
  );
}
