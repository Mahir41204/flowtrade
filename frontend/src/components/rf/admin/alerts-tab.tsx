import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";
import { relTime } from "@/lib/format";
import { Bell, BellOff, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import type { OpenPromptDialog } from "@/components/rf/admin/prompt-dialog";

export function AlertsTab({
  isAdmin,
  canTradingOps,
  openPromptDialog,
}: {
  isAdmin: boolean;
  canTradingOps: boolean;
  openPromptDialog: OpenPromptDialog;
}) {
  const qc = useQueryClient();
  const [alertFilter, setAlertFilter] = useState<"unacknowledged" | "all">("unacknowledged");
  const { data: alerts } = useQuery({
    queryKey: ["adm-alerts", alertFilter],
    queryFn: () => adminApi.alerts(alertFilter === "unacknowledged"),
    enabled: isAdmin,
    refetchInterval: 30_000,
  });

  const [recomputingBacktests, setRecomputingBacktests] = useState(false);
  async function recomputeBacktests() {
    setRecomputingBacktests(true);
    try {
      const res = await adminApi.recomputeBacktests();
      toast.success(res.message);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to start backtest sweep");
    } finally {
      setRecomputingBacktests(false);
    }
  }

  async function raiseTestAlert() {
    try {
      await adminApi.raiseTestAlert();
      qc.invalidateQueries({ queryKey: ["adm-alerts"] });
      toast.success("Test alert raised");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to raise test alert");
    }
  }

  function acknowledgeAlert(id: string) {
    openPromptDialog({
      title: "Acknowledge alert",
      description: "Optional note -- what was done about this?",
      submitLabel: "Acknowledge",
      onSubmit: async (note) => {
        try {
          await adminApi.acknowledgeAlert(id, note);
          qc.invalidateQueries({ queryKey: ["adm-alerts"] });
          toast.success("Alert acknowledged");
        } catch (err) {
          toast.error(err instanceof ApiError ? err.message : "Failed to acknowledge alert");
        }
      },
    });
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-border bg-card p-4">
        <div className="flex gap-2">
          <Button
            size="sm"
            variant={alertFilter === "unacknowledged" ? "default" : "outline"}
            onClick={() => setAlertFilter("unacknowledged")}
          >
            Unacknowledged
          </Button>
          <Button
            size="sm"
            variant={alertFilter === "all" ? "default" : "outline"}
            onClick={() => setAlertFilter("all")}
          >
            All
          </Button>
        </div>
        <div className="flex gap-2">
          <Button
            size="sm"
            variant="outline"
            disabled={recomputingBacktests || !canTradingOps}
            onClick={recomputeBacktests}
          >
            <RefreshCw className="mr-1 h-3.5 w-3.5" /> Recompute all backtests
          </Button>
          <Button size="sm" variant="outline" disabled={!canTradingOps} onClick={raiseTestAlert}>
            <Bell className="mr-1 h-3.5 w-3.5" /> Raise test alert
          </Button>
        </div>
      </div>
      <div className="rounded-xl border border-border bg-card">
        {(alerts ?? []).length > 0 ? (
          <ul className="divide-y divide-border">
            {(alerts ?? []).map((a) => (
              <li key={a.id} className="flex items-start justify-between gap-4 p-4 text-sm">
                <div className="min-w-0">
                  <p className="flex items-center gap-2">
                    <span
                      className={`rounded px-2 py-0.5 text-[10px] uppercase ${
                        a.severity === "critical"
                          ? "bg-destructive/15 text-destructive"
                          : a.severity === "warning"
                            ? "bg-warning/15 text-warning"
                            : "bg-muted text-muted-foreground"
                      }`}
                    >
                      {a.severity}
                    </span>
                    <span className="font-medium">{a.title}</span>
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground">{a.body}</p>
                  <p className="mt-1 text-[10px] text-muted-foreground">
                    {a.source} · {relTime(a.created_at)}
                    {a.acknowledged_at && (
                      <>
                        {" "}
                        · acknowledged {relTime(a.acknowledged_at)}
                        {a.acknowledged_note ? `: "${a.acknowledged_note}"` : ""}
                      </>
                    )}
                  </p>
                </div>
                {!a.acknowledged_at && (
                  <Button
                    size="sm"
                    variant="outline"
                    className="shrink-0"
                    onClick={() => acknowledgeAlert(a.id)}
                  >
                    <BellOff className="mr-1 h-3.5 w-3.5" /> Acknowledge
                  </Button>
                )}
              </li>
            ))}
          </ul>
        ) : (
          <div className="p-6 text-sm text-muted-foreground">
            {alertFilter === "unacknowledged" ? "Nothing needs attention." : "No alerts yet."}
          </div>
        )}
      </div>
    </div>
  );
}
