import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { adminApi, strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { SEBIRegistration } from "@/lib/api/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import { relTime } from "@/lib/format";
import { toast } from "sonner";
import { RefreshCw } from "lucide-react";
import type { OpenPromptDialog } from "@/components/rf/admin/prompt-dialog";

function formatUptime(seconds: number): string {
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export function SystemTab({
  isAdmin,
  canTradingOps,
  canPlatformAdmin,
  openPromptDialog,
}: {
  isAdmin: boolean;
  canTradingOps: boolean;
  canPlatformAdmin: boolean;
  openPromptDialog: OpenPromptDialog;
}) {
  const qc = useQueryClient();
  const { data: sysStats } = useQuery({
    queryKey: ["adm-system-stats"],
    queryFn: () => adminApi.systemStats(),
    enabled: isAdmin,
    refetchInterval: 15_000,
  });
  const { data: strategies } = useQuery({
    queryKey: ["adm-strategies"],
    queryFn: () => strategiesApi.listPublic(),
    enabled: isAdmin,
  });
  const { data: featureFlags } = useQuery({
    queryKey: ["adm-feature-flags"],
    queryFn: () => adminApi.featureFlags(),
    enabled: isAdmin,
  });
  const [togglingFlag, setTogglingFlag] = useState<string | null>(null);
  async function toggleFlag(key: string, enabled: boolean) {
    setTogglingFlag(key);
    try {
      await adminApi.setFeatureFlag(key, enabled);
      qc.invalidateQueries({ queryKey: ["adm-feature-flags"] });
      toast.success(`${key} ${enabled ? "enabled" : "disabled"}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update feature flag");
    } finally {
      setTogglingFlag(null);
    }
  }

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

  async function setMinCapital(strategyId: string, minCapital: number) {
    if (!(minCapital > 0)) {
      toast.error("Minimum capital must be greater than zero");
      return;
    }
    try {
      await adminApi.updateMinCapital(strategyId, minCapital);
      qc.invalidateQueries({ queryKey: ["adm-strategies"] });
      toast.success("Minimum capital updated");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update minimum capital");
    }
  }

  // ---- SEBI registration (see models.SEBIRegistration) -------------------
  const [sebiManage, setSebiManage] = useState<{ id: string; name: string } | null>(null);
  const [sebiFileStatus, setSebiFileStatus] = useState<"pending" | "registered">("pending");
  const [sebiRegNumber, setSebiRegNumber] = useState("");
  const [sebiDocRef, setSebiDocRef] = useState("");
  const [sebiNotes, setSebiNotes] = useState("");
  const [filingSebi, setFilingSebi] = useState(false);

  const { data: sebiHistory } = useQuery({
    queryKey: ["adm-sebi-registrations", sebiManage?.id],
    queryFn: () => adminApi.sebiRegistrations(sebiManage!.id),
    enabled: isAdmin && !!sebiManage,
  });

  function openSebiManage(strategyId: string, strategyName: string) {
    setSebiManage({ id: strategyId, name: strategyName });
    setSebiFileStatus("pending");
    setSebiRegNumber("");
    setSebiDocRef("");
    setSebiNotes("");
  }

  async function fileSebiRegistration() {
    if (!sebiManage) return;
    setFilingSebi(true);
    try {
      await adminApi.fileSebiRegistration(sebiManage.id, {
        status: sebiFileStatus,
        registration_number: sebiRegNumber.trim(),
        document_reference: sebiDocRef.trim(),
        notes: sebiNotes.trim(),
      });
      qc.invalidateQueries({ queryKey: ["adm-strategies"] });
      qc.invalidateQueries({ queryKey: ["adm-sebi-registrations", sebiManage.id] });
      setSebiRegNumber("");
      setSebiDocRef("");
      setSebiNotes("");
      toast.success("SEBI registration filed");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to file SEBI registration");
    } finally {
      setFilingSebi(false);
    }
  }

  function revokeSebiRegistration(id: string) {
    openPromptDialog({
      title: "Revoke SEBI registration",
      description: "Reason for revoking this registration -- kept on record. Required.",
      required: true,
      submitLabel: "Revoke",
      onSubmit: async (reason) => {
        try {
          await adminApi.revokeSebiRegistration(id, reason);
          qc.invalidateQueries({ queryKey: ["adm-strategies"] });
          if (sebiManage)
            qc.invalidateQueries({ queryKey: ["adm-sebi-registrations", sebiManage.id] });
          toast.success("SEBI registration revoked");
        } catch (err) {
          toast.error(err instanceof ApiError ? err.message : "Failed to revoke SEBI registration");
        }
      },
    });
  }

  return (
    <>
      <div className="flex justify-end">
        <Button
          size="sm"
          variant="outline"
          disabled={recomputingBacktests || !canTradingOps}
          onClick={recomputeBacktests}
        >
          <RefreshCw className="mr-1 h-3.5 w-3.5" /> Recompute all backtests
        </Button>
      </div>

      <div className="mt-4 grid gap-4 md:grid-cols-3">
        {[
          { k: "Backend uptime", v: sysStats ? formatUptime(sysStats.uptime_seconds) : "…" },
          {
            k: "Memory in use (Go heap)",
            v: sysStats ? `${sysStats.memory_alloc_mb.toFixed(1)} MB` : "…",
          },
          {
            k: "DB connections",
            v: sysStats
              ? `${sysStats.db_open_connections} open / ${sysStats.db_idle_connections} idle`
              : "…",
          },
          { k: "Orders pending", v: sysStats ? `${sysStats.orders_pending}` : "…" },
          {
            k: "Orders rejected (24h)",
            v: sysStats ? `${sysStats.orders_rejected_24h}` : "…",
          },
          {
            k: "NSE session",
            v: sysStats ? (sysStats.market_open ? "Open" : "Closed") : "…",
            sub: sysStats?.market_status,
          },
          {
            k: "Engine tick interval",
            v: sysStats ? `${sysStats.engine_tick_seconds}s` : "…",
          },
          { k: "Goroutines", v: sysStats ? `${sysStats.goroutines}` : "…" },
          {
            k: "Static IP confirmed (SEBI)",
            v: sysStats ? (sysStats.static_ip_confirmed ? "Yes" : "Not confirmed") : "…",
            sub: "STATIC_IP_CONFIRMED env var -- set once actually verified with the broker",
          },
        ].map((s) => (
          <div key={s.k} className="rounded-xl border border-border bg-card p-5">
            <p className="text-xs uppercase text-muted-foreground">{s.k}</p>
            <p className="num mt-2 text-xl font-semibold">{s.v}</p>
            {s.sub && <p className="mt-1 text-xs text-muted-foreground">{s.sub}</p>}
          </div>
        ))}
      </div>

      <div className="mt-6 rounded-xl border border-border bg-card">
        <div className="border-b border-border p-4">
          <p className="text-sm font-medium">Third-party integrations</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Whether each "ready but not activated" integration has real credentials set in the
            running backend process right now -- a silently-missing env var binding or a forgotten
            setup step shows up here instead of only surfacing when a customer hits it.
          </p>
        </div>
        <ul className="divide-y divide-border">
          {[
            { key: "motilal_oswal", label: "Motilal Oswal (broker)" },
            { key: "upstox", label: "Upstox (broker)" },
            { key: "persona", label: "Persona (identity verification)" },
            { key: "cashfree", label: "Cashfree (PAN verification)" },
            { key: "razorpay", label: "Razorpay (billing)" },
            { key: "email", label: "Email (SMTP or Brevo)" },
          ].map((i) => {
            const configured = sysStats?.integrations?.[i.key];
            return (
              <li key={i.key} className="flex items-center justify-between p-4">
                <span className="text-sm">{i.label}</span>
                <span
                  className={`rounded-full px-2 py-1 text-[10px] uppercase ${
                    configured === undefined
                      ? "bg-muted text-muted-foreground"
                      : configured
                        ? "bg-success/10 text-success"
                        : "bg-destructive/10 text-destructive"
                  }`}
                >
                  {configured === undefined ? "…" : configured ? "Configured" : "Not configured"}
                </span>
              </li>
            );
          })}
        </ul>
      </div>

      <div className="mt-6 rounded-xl border border-border bg-card">
        <div className="border-b border-border p-4">
          <p className="text-sm font-medium">Phase 2 feature flags</p>
          <p className="mt-1 text-xs text-muted-foreground">
            Off means admin-only -- an admin always sees the feature regardless of this switch. Flip
            on to open a feature to every customer.
            {!canPlatformAdmin && " Requires platform-admin access to change."}
          </p>
        </div>
        <ul className="divide-y divide-border">
          {(featureFlags ?? []).map((f) => (
            <li key={f.key} className="flex items-center justify-between gap-4 p-4">
              <div className="min-w-0">
                <p className="num text-sm font-medium">{f.key}</p>
                <p className="mt-0.5 text-xs text-muted-foreground">{f.description}</p>
                {f.updated_by && (
                  <p className="mt-1 text-xs text-muted-foreground">
                    last changed {relTime(f.updated_at)}
                  </p>
                )}
              </div>
              <Switch
                checked={f.enabled}
                disabled={!canPlatformAdmin || togglingFlag === f.key}
                onCheckedChange={(checked) => toggleFlag(f.key, checked)}
              />
            </li>
          ))}
          {featureFlags?.length === 0 && (
            <li className="p-4 text-xs text-muted-foreground">No feature flags registered yet.</li>
          )}
        </ul>
      </div>

      <div className="mt-6 rounded-xl border border-border bg-card">
        <div className="border-b border-border p-4">
          <p className="text-sm font-medium">SEBI algo-registration status by strategy</p>
          <p className="mt-1 text-xs text-muted-foreground">
            An operator attestation, not a verified fact -- but a real gate: a strategy can't be
            deployed in "live" mode (real broker orders) until it's marked "registered" here.
          </p>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-sm">
            <thead className="text-xs uppercase text-muted-foreground">
              <tr>
                <th className="p-4 text-left">Strategy</th>
                <th className="p-4 text-left">Status</th>
                <th className="p-4 text-right">Change</th>
                <th className="p-4 text-right">Min capital (Rs.)</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {(strategies ?? []).map((s) => (
                <tr key={s.id}>
                  <td className="p-4 font-medium">{s.name}</td>
                  <td className="p-4">
                    <span
                      className={`rounded-full px-2 py-1 text-[10px] uppercase ${
                        s.sebi_registration_status === "registered"
                          ? "bg-success/10 text-success"
                          : s.sebi_registration_status === "pending"
                            ? "bg-warning/10 text-warning"
                            : s.sebi_registration_status === "revoked"
                              ? "bg-destructive/10 text-destructive"
                              : "bg-muted text-muted-foreground"
                      }`}
                    >
                      {s.sebi_registration_status}
                    </span>
                  </td>
                  <td className="p-4 text-right">
                    <Button
                      size="sm"
                      variant="outline"
                      onClick={() => openSebiManage(s.id, s.name)}
                    >
                      Manage
                    </Button>
                  </td>
                  <td className="p-4 text-right">
                    <input
                      key={`${s.id}-${s.min_capital}`}
                      type="number"
                      min={1}
                      step={1000}
                      defaultValue={s.min_capital}
                      disabled={!canPlatformAdmin}
                      title={canPlatformAdmin ? undefined : "Requires platform-admin access"}
                      onBlur={(e) => {
                        const next = Number(e.target.value);
                        if (next !== s.min_capital) setMinCapital(s.id, next);
                      }}
                      className="w-28 rounded-md border border-border bg-surface px-2 py-1 text-right text-xs"
                    />
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <Dialog open={!!sebiManage} onOpenChange={(open) => !open && setSebiManage(null)}>
        <DialogContent className="sm:max-w-lg">
          <DialogHeader>
            <DialogTitle>SEBI registration — {sebiManage?.name}</DialogTitle>
            <DialogDescription>
              An operator attestation, not a verified fact -- but a real gate: mode "live"
              deployment is refused for this strategy until its most recent filing here reads
              "registered".
            </DialogDescription>
          </DialogHeader>

          <div className="space-y-4">
            <div>
              <p className="mb-2 text-xs font-medium uppercase text-muted-foreground">
                Filing history
              </p>
              {(sebiHistory ?? []).length > 0 ? (
                <ul className="max-h-52 divide-y divide-border overflow-y-auto rounded-md border border-border">
                  {((sebiHistory as SEBIRegistration[] | undefined) ?? []).map((r) => (
                    <li key={r.id} className="p-3 text-sm">
                      <div className="flex items-center justify-between gap-3">
                        <p className="font-medium">
                          {r.status}
                          {r.revoked_at && (
                            <span className="ml-2 text-xs uppercase text-destructive">revoked</span>
                          )}
                          {r.registration_number && (
                            <span className="ml-2 text-xs text-muted-foreground">
                              reg# {r.registration_number}
                            </span>
                          )}
                        </p>
                        {!r.revoked_at && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={!canTradingOps}
                            onClick={() => revokeSebiRegistration(r.id)}
                          >
                            Revoke
                          </Button>
                        )}
                      </div>
                      <p className="mt-1 text-xs text-muted-foreground">
                        filed {relTime(r.filed_at)}
                        {r.notes ? ` · ${r.notes}` : ""}
                        {r.revoked_at
                          ? ` · revoked ${relTime(r.revoked_at)}: ${r.revoked_reason}`
                          : ""}
                      </p>
                    </li>
                  ))}
                </ul>
              ) : (
                <p className="text-xs text-muted-foreground">No filings yet for this strategy.</p>
              )}
            </div>

            <div className="border-t border-border pt-4">
              <p className="mb-2 text-xs font-medium uppercase text-muted-foreground">
                File a new registration
              </p>
              <p className="mb-3 text-xs text-muted-foreground">
                Refused while an active (non-revoked) filing already exists -- revoke it first if
                the facts have changed.
                {!canTradingOps && " Requires trading-ops or platform-admin access."}
              </p>
              <div className="grid gap-2">
                <select
                  value={sebiFileStatus}
                  onChange={(e) => setSebiFileStatus(e.target.value as "pending" | "registered")}
                  className="rounded-md border border-border bg-surface px-2 py-2 text-sm"
                >
                  <option value="pending">Pending</option>
                  <option value="registered">Registered</option>
                </select>
                <Input
                  value={sebiRegNumber}
                  onChange={(e) => setSebiRegNumber(e.target.value)}
                  placeholder="Registration / certificate number"
                />
                <Input
                  value={sebiDocRef}
                  onChange={(e) => setSebiDocRef(e.target.value)}
                  placeholder="Document reference (optional)"
                />
                <Input
                  value={sebiNotes}
                  onChange={(e) => setSebiNotes(e.target.value)}
                  placeholder="Notes (optional)"
                />
              </div>
            </div>
          </div>

          <DialogFooter>
            <Button variant="outline" onClick={() => setSebiManage(null)}>
              Close
            </Button>
            <Button disabled={filingSebi || !canTradingOps} onClick={fileSebiRegistration}>
              {filingSebi ? "Filing…" : "File registration"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </>
  );
}
