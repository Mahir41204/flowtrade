import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { adminApi, strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { ArrowLeft, ShieldOff, ShieldCheck } from "lucide-react";
import { inr, relTime } from "@/lib/format";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/admin/")({
  component: Admin,
});

function Admin() {
  useAuthUser();
  const isAdmin = useIsAdmin();
  const qc = useQueryClient();

  const { data: automations } = useQuery({
    queryKey: ["adm-automations"],
    queryFn: () => adminApi.automations(),
    enabled: isAdmin,
  });
  const { data: trades } = useQuery({
    queryKey: ["adm-trades"],
    queryFn: () => adminApi.trades(),
    enabled: isAdmin,
  });
  const { data: brokers } = useQuery({
    queryKey: ["adm-brokers"],
    queryFn: () => adminApi.brokers(),
    enabled: isAdmin,
  });
  const { data: risk } = useQuery({
    queryKey: ["adm-risk"],
    queryFn: () => adminApi.riskEvents(),
    enabled: isAdmin,
  });
  const { data: sysStats } = useQuery({
    queryKey: ["adm-system-stats"],
    queryFn: () => adminApi.systemStats(),
    enabled: isAdmin,
    refetchInterval: 15_000,
  });
  const { data: kycQueue } = useQuery({
    queryKey: ["adm-kyc"],
    queryFn: () => adminApi.kycSubmissions("submitted"),
    enabled: isAdmin,
  });
  const { data: strategies } = useQuery({
    queryKey: ["adm-strategies"],
    queryFn: () => strategiesApi.listPublic(),
    enabled: isAdmin,
  });

  async function setSebiStatus(strategyId: string, status: "unregistered" | "pending" | "registered") {
    try {
      await adminApi.updateSebiStatus(strategyId, status);
      qc.invalidateQueries({ queryKey: ["adm-strategies"] });
      toast.success("SEBI registration status updated");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update status");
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

  async function decideKyc(userId: string, decision: "approve" | "reject") {
    const notes =
      decision === "reject" ? window.prompt("Reason for rejection (shown to the user):") ?? "" : "";
    if (decision === "reject" && notes === "") return; // prompt cancelled
    try {
      await adminApi.reviewKYC(userId, decision, notes);
      qc.invalidateQueries({ queryKey: ["adm-kyc"] });
      toast.success(decision === "approve" ? "KYC approved" : "KYC rejected");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to record decision");
    }
  }

  async function haltAll() {
    try {
      await adminApi.haltAutomations();
      qc.invalidateQueries();
      toast.success("All running automations halted, across every user");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to halt automations");
    }
  }

  async function resumeAll() {
    try {
      const res = await adminApi.resumeAutomations();
      qc.invalidateQueries();
      toast.success(`${res.resumed} automation(s) resumed`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to resume automations");
    }
  }

  if (!isAdmin) {
    return (
      <div className="mx-auto max-w-md p-10 text-center">
        <p className="text-lg font-medium">Admin access required</p>
        <p className="mt-2 text-sm text-muted-foreground">
          Admin roles are granted directly in the database (there's no self-service grant here on
          purpose -- see <code>docs/SECURITY.md</code>). Ask whoever manages your deployment to run:
        </p>
        <pre className="mt-3 overflow-x-auto rounded-md bg-surface p-3 text-left text-xs text-muted-foreground">
          UPDATE user_roles SET role = 'admin' WHERE user_id = '&lt;your-user-id&gt;';
        </pre>
        <div className="mt-6 flex justify-center gap-2">
          <Link to="/app">
            <Button variant="outline">Back</Button>
          </Link>
        </div>
      </div>
    );
  }

  return (
    <div className="min-h-screen bg-background">
      <header className="border-b border-border bg-surface/50 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-6 py-5">
          <div>
            <p className="text-xs uppercase tracking-widest text-primary">Admin & Operations</p>
            <h1 className="mt-1 text-2xl font-semibold tracking-tight">System overview</h1>
          </div>
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" onClick={resumeAll}>
              <ShieldCheck className="mr-1 h-3.5 w-3.5" /> Resume all (from halt)
            </Button>
            <Button variant="destructive" size="sm" onClick={haltAll}>
              <ShieldOff className="mr-1 h-3.5 w-3.5" /> Emergency halt (all users)
            </Button>
            <Link to="/app">
              <Button variant="outline" size="sm">
                <ArrowLeft className="mr-1 h-3.5 w-3.5" /> Portal
              </Button>
            </Link>
          </div>
        </div>
      </header>
      <main className="mx-auto max-w-7xl space-y-6 px-6 py-8">
        <div className="grid gap-4 md:grid-cols-4">
          {[
            {
              k: "Active automations",
              v: (automations ?? []).filter((a) => a.status === "running").length,
            },
            { k: "Total trades (recent)", v: trades?.length ?? 0 },
            { k: "Broker connections", v: brokers?.length ?? 0 },
            { k: "Risk events (recent)", v: risk?.length ?? 0 },
          ].map((s) => (
            <div key={s.k} className="rounded-xl border border-border bg-card p-5">
              <p className="text-xs uppercase text-muted-foreground">{s.k}</p>
              <p className="num mt-2 text-2xl font-semibold">{s.v}</p>
            </div>
          ))}
        </div>

        <Tabs defaultValue="automations" className="w-full">
          <TabsList>
            <TabsTrigger value="automations">Automations</TabsTrigger>
            <TabsTrigger value="trades">Trades</TabsTrigger>
            <TabsTrigger value="brokers">Broker health</TabsTrigger>
            <TabsTrigger value="risk">Risk events</TabsTrigger>
            <TabsTrigger value="kyc">
              KYC{kycQueue && kycQueue.length > 0 ? ` (${kycQueue.length})` : ""}
            </TabsTrigger>
            <TabsTrigger value="system">System</TabsTrigger>
          </TabsList>
          <TabsContent value="automations" className="mt-4 rounded-xl border border-border bg-card">
            <table className="w-full text-sm">
              <thead className="text-xs uppercase text-muted-foreground">
                <tr>
                  <th className="p-4 text-left">Strategy</th>
                  <th className="p-4">Mode</th>
                  <th className="p-4 text-right">Capital</th>
                  <th className="p-4">Status</th>
                  <th className="p-4 text-right">Started</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {(automations ?? []).map((a) => (
                  <tr key={a.id}>
                    <td className="p-4 font-medium">{a.strategies?.name}</td>
                    <td className="p-4 text-xs uppercase">{a.mode}</td>
                    <td className="num p-4 text-right">
                      {inr(Number(a.capital))}
                    </td>
                    <td className="p-4">
                      <span className="rounded-full bg-surface-2 px-2 py-1 text-[10px] uppercase">
                        {a.status}
                      </span>
                    </td>
                    <td className="p-4 text-right text-xs text-muted-foreground">
                      {relTime(a.started_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TabsContent>
          <TabsContent value="trades" className="mt-4 rounded-xl border border-border bg-card">
            <table className="w-full text-sm">
              <thead className="text-xs uppercase text-muted-foreground">
                <tr>
                  <th className="p-4 text-left">Symbol</th>
                  <th className="p-4">Side</th>
                  <th className="p-4 text-right">Qty</th>
                  <th className="p-4 text-right">Price</th>
                  <th className="p-4 text-right">P/L</th>
                  <th className="p-4 text-right">When</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {(trades ?? []).map((t) => (
                  <tr key={t.id}>
                    <td className="p-4 font-medium">{t.symbol}</td>
                    <td
                      className={`p-4 text-xs uppercase ${t.side === "buy" ? "text-success" : "text-destructive"}`}
                    >
                      {t.side}
                    </td>
                    <td className="num p-4 text-right">{Number(t.qty)}</td>
                    <td className="num p-4 text-right">₹{Number(t.price).toFixed(2)}</td>
                    <td
                      className={`num p-4 text-right ${Number(t.pnl) >= 0 ? "text-success" : "text-destructive"}`}
                    >
                      {inr(Number(t.pnl), { sign: true })}
                    </td>
                    <td className="p-4 text-right text-xs text-muted-foreground">
                      {relTime(t.executed_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TabsContent>
          <TabsContent value="brokers" className="mt-4 rounded-xl border border-border bg-card">
            <table className="w-full text-sm">
              <thead className="text-xs uppercase text-muted-foreground">
                <tr>
                  <th className="p-4 text-left">Broker</th>
                  <th className="p-4">Status</th>
                  <th className="p-4 text-right">Connected</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-border">
                {(brokers ?? []).map((b) => (
                  <tr key={b.id}>
                    <td className="p-4 font-medium">{b.broker}</td>
                    <td className="p-4">
                      <span
                        className={`rounded-full px-2 py-1 text-[10px] uppercase ${b.status === "connected" ? "bg-success/10 text-success" : "bg-destructive/10 text-destructive"}`}
                      >
                        {b.status}
                      </span>
                    </td>
                    <td className="p-4 text-right text-xs text-muted-foreground">
                      {relTime(b.connected_at)}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </TabsContent>
          <TabsContent value="risk" className="mt-4 rounded-xl border border-border bg-card">
            {(risk ?? []).length > 0 ? (
              <ul className="divide-y divide-border">
                {(risk ?? []).map((r) => (
                  <li key={r.id} className="p-4 text-sm">
                    <p>
                      <span className="rounded bg-warning/15 px-2 py-0.5 text-[10px] uppercase text-warning">
                        {r.severity}
                      </span>{" "}
                      · <span className="font-medium">{r.kind}</span>
                    </p>
                    <p className="mt-1 text-xs text-muted-foreground">
                      {JSON.stringify(r.payload)}
                    </p>
                    <p className="mt-1 text-[10px] text-muted-foreground">
                      {relTime(r.created_at)}
                    </p>
                  </li>
                ))}
              </ul>
            ) : (
              <div className="p-6 text-sm text-muted-foreground">No risk events yet.</div>
            )}
          </TabsContent>
          <TabsContent value="kyc" className="mt-4 rounded-xl border border-border bg-card">
            {(kycQueue ?? []).length > 0 ? (
              <ul className="divide-y divide-border">
                {(kycQueue ?? []).map((k) => (
                  <li key={k.id} className="flex items-center justify-between gap-4 p-4 text-sm">
                    <div className="min-w-0">
                      <p className="font-medium">{k.full_name || "(no name given)"}</p>
                      <p className="text-xs text-muted-foreground">{k.email}</p>
                      {/* Masked, not the real PAN. It's encrypted at rest and
                          never leaves the server (see models.Profile). A
                          reviewer's job is to confirm a plausible, well-formed
                          submission with a matching name -- which doesn't
                          require handing every administrator a bulk export of
                          every user's government ID. */}
                      <p className="mt-1 text-xs text-muted-foreground">
                        PAN {k.pan_mask || "not submitted"} · submitted{" "}
                        {k.kyc_submitted_at ? relTime(k.kyc_submitted_at) : "—"}
                      </p>
                    </div>
                    <div className="flex shrink-0 gap-2">
                      <Button size="sm" variant="outline" onClick={() => decideKyc(k.id, "reject")}>
                        Reject
                      </Button>
                      <Button
                        size="sm"
                        className="bg-success text-success-foreground hover:bg-success/90"
                        onClick={() => decideKyc(k.id, "approve")}
                      >
                        Approve
                      </Button>
                    </div>
                  </li>
                ))}
              </ul>
            ) : (
              <div className="p-6 text-sm text-muted-foreground">No KYC submissions pending review.</div>
            )}
          </TabsContent>
          <TabsContent value="system" className="mt-4">
            <div className="grid gap-4 md:grid-cols-3">
              {[
                { k: "Backend uptime", v: sysStats ? formatUptime(sysStats.uptime_seconds) : "…" },
                {
                  k: "Memory in use (Go heap)",
                  v: sysStats ? `${sysStats.memory_alloc_mb.toFixed(1)} MB` : "…",
                },
                {
                  k: "DB connections",
                  v: sysStats ? `${sysStats.db_open_connections} open / ${sysStats.db_idle_connections} idle` : "…",
                },
                { k: "Orders pending", v: sysStats ? `${sysStats.orders_pending}` : "…" },
                { k: "Orders rejected (24h)", v: sysStats ? `${sysStats.orders_rejected_24h}` : "…" },
                {
                  k: "NSE session",
                  v: sysStats ? (sysStats.market_open ? "Open" : "Closed") : "…",
                  sub: sysStats?.market_status,
                },
                { k: "Engine tick interval", v: sysStats ? `${sysStats.engine_tick_seconds}s` : "…" },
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
                <p className="text-sm font-medium">SEBI algo-registration status by strategy</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  Record-keeping only -- nothing in the trading path is gated on this yet, since no
                  automation places a real broker order today (every "live-sim" fill is still
                  simulated). Track actual registration progress here ahead of that changing.
                </p>
              </div>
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
                                : "bg-muted text-muted-foreground"
                          }`}
                        >
                          {s.sebi_registration_status}
                        </span>
                      </td>
                      <td className="p-4 text-right">
                        <select
                          value={s.sebi_registration_status}
                          onChange={(e) =>
                            setSebiStatus(
                              s.id,
                              e.target.value as "unregistered" | "pending" | "registered",
                            )
                          }
                          className="rounded-md border border-border bg-surface px-2 py-1 text-xs"
                        >
                          <option value="unregistered">Unregistered</option>
                          <option value="pending">Pending</option>
                          <option value="registered">Registered</option>
                        </select>
                      </td>
                      <td className="p-4 text-right">
                        <input
                          key={`${s.id}-${s.min_capital}`}
                          type="number"
                          min={1}
                          step={1000}
                          defaultValue={s.min_capital}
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
          </TabsContent>
        </Tabs>
      </main>
    </div>
  );
}

function formatUptime(seconds: number): string {
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}
