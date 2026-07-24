import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthUser, useIsAdmin } from "@/lib/use-auth";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { ArrowLeft, ShieldOff } from "lucide-react";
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

  async function haltAll() {
    try {
      await adminApi.haltAutomations();
      qc.invalidateQueries();
      toast.success("All running automations halted, across every user");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to halt automations");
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
                      {inr(Number(a.capital), { compact: true })}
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
                      {inr(Number(t.pnl), { sign: true, compact: true })}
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
          <TabsContent value="system" className="mt-4">
            <div className="grid gap-4 md:grid-cols-3">
              {[
                { k: "CPU (simulated)", v: "23%" },
                { k: "Memory (simulated)", v: "512 MB / 2 GB" },
                { k: "Queue depth", v: "0 orders" },
                { k: "Simulation speed", v: "1× realtime" },
                { k: "Errors (24h)", v: "0" },
                { k: "Feature flags", v: "6 active" },
              ].map((s) => (
                <div key={s.k} className="rounded-xl border border-border bg-card p-5">
                  <p className="text-xs uppercase text-muted-foreground">{s.k}</p>
                  <p className="num mt-2 text-xl font-semibold">{s.v}</p>
                </div>
              ))}
            </div>
          </TabsContent>
        </Tabs>
      </main>
    </div>
  );
}
