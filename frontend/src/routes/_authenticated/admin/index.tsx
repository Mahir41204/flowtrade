import { createFileRoute, Link } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthUser, useIsAdmin, useAdminScopes } from "@/lib/use-auth";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { usePromptDialog, PromptDialog } from "@/components/rf/admin/prompt-dialog";
import { AutomationsTab } from "@/components/rf/admin/automations-tab";
import { StrategiesTab } from "@/components/rf/admin/strategies-tab";
import { StrategyGuideTab } from "@/components/rf/admin/strategy-guide-tab";
import { TradesTab } from "@/components/rf/admin/trades-tab";
import { BrokerHealthTab } from "@/components/rf/admin/brokers-tab";
import { RiskEventsTab } from "@/components/rf/admin/risk-events-tab";
import { KycTab } from "@/components/rf/admin/kyc-tab";
import { AlertsTab } from "@/components/rf/admin/alerts-tab";
import { CustomersTab } from "@/components/rf/admin/customers-tab";
import { SystemTab } from "@/components/rf/admin/system-tab";
import { AuditLogTab } from "@/components/rf/admin/audit-log-tab";
import { ArrowLeft, ShieldOff, ShieldCheck } from "lucide-react";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/admin/")({
  component: Admin,
});

function Admin() {
  useAuthUser();
  const isAdmin = useIsAdmin();
  const scopes = useAdminScopes();
  // Mirrors routes.go's tradingOrHigher / platformAdminOnly middleware groups
  // -- these only decide what the UI *offers*; the backend enforces the same
  // split independently via middleware.RequireScope regardless of what a
  // client sends.
  const canTradingOps = scopes.includes("trading_ops") || scopes.includes("platform_admin");
  const canPlatformAdmin = scopes.includes("platform_admin");
  const qc = useQueryClient();

  // One shared instance for every admin action that used to reach for
  // window.prompt() -- see prompt-dialog.tsx's doc comment. Passed down as
  // `promptDialog.open` to whichever tab needs to trigger it.
  const promptDialog = usePromptDialog();
  const [confirmHaltAll, setConfirmHaltAll] = useState(false);

  // Fetched here (rather than inside each tab) because these same numbers
  // also drive the summary tiles and tab-trigger badges above/around the
  // Tabs component, not just the tab body itself.
  const { data: automations } = useQuery({
    queryKey: ["adm-automations"],
    queryFn: () => adminApi.automations(),
    enabled: isAdmin,
  });
  // GetDashboard's own COUNT() query, not a client-side count over
  // `automations` above -- that list is capped at 100 rows ordered by
  // started_at desc, so once the platform has more than 100 automations
  // the "Active automations" tile would silently undercount (and older,
  // long-running automations are exactly the ones most likely to fall off
  // that cap). Found 2026-09-21.
  const { data: dashboard } = useQuery({
    queryKey: ["adm-dashboard"],
    queryFn: () => adminApi.dashboard(),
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
  const { data: kycQueue } = useQuery({
    queryKey: ["adm-kyc"],
    queryFn: () => adminApi.kycSubmissions("submitted"),
    enabled: isAdmin,
  });
  const { data: unacknowledgedAlerts } = useQuery({
    queryKey: ["adm-alerts", "unacknowledged"],
    queryFn: () => adminApi.alerts(true),
    enabled: isAdmin,
    refetchInterval: 30_000,
  });

  async function haltAll() {
    try {
      await adminApi.haltAutomations();
      qc.invalidateQueries();
      toast.success("All running automations halted, across every user");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to halt automations");
    } finally {
      setConfirmHaltAll(false);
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
      <PromptDialog state={promptDialog} />
      <header className="border-b border-border bg-surface/50 backdrop-blur">
        <div className="mx-auto flex max-w-7xl items-center justify-between px-6 py-5">
          <div>
            <p className="text-xs uppercase tracking-widest text-primary">Admin & Operations</p>
            <h1 className="mt-1 text-2xl font-semibold tracking-tight">System overview</h1>
          </div>
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" disabled={!canTradingOps} onClick={resumeAll}>
              <ShieldCheck className="mr-1 h-3.5 w-3.5" /> Resume all (from halt)
            </Button>
            <Button
              variant="destructive"
              size="sm"
              disabled={!canTradingOps}
              onClick={() => setConfirmHaltAll(true)}
            >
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
            // Backend's own full-table COUNT (running + suspended -- see
            // models.Automation.IsEvaluated), not a client-side filter over
            // a capped, recency-ordered page. See the `dashboard` query's
            // own comment above.
            { k: "Active automations", v: dashboard?.automations ?? 0 },
            { k: "Total trades (recent)", v: trades?.length ?? 0 },
            // Undisclosed cap fixed to match its siblings: GetBrokerConnections
            // caps an unscoped request at 200 rows, so this can silently
            // undercount past that -- labeled "(recent)" like the other
            // capped tiles instead of reading as a true total. Found 2026-09-21.
            { k: "Broker connections (recent)", v: brokers?.length ?? 0 },
            { k: "Risk events (recent)", v: risk?.length ?? 0 },
          ].map((s) => (
            <div key={s.k} className="rounded-xl border border-border bg-card p-5">
              <p className="text-xs uppercase text-muted-foreground">{s.k}</p>
              <p className="num mt-2 text-2xl font-semibold">{s.v}</p>
            </div>
          ))}
        </div>

        <Tabs defaultValue="automations" className="w-full">
          <div className="overflow-x-auto">
            <TabsList>
              <TabsTrigger value="automations">Automations</TabsTrigger>
              <TabsTrigger value="alerts">
                Alerts
                {unacknowledgedAlerts && unacknowledgedAlerts.length > 0
                  ? ` (${unacknowledgedAlerts.length})`
                  : ""}
              </TabsTrigger>
              <TabsTrigger value="kyc">
                KYC{kycQueue && kycQueue.length > 0 ? ` (${kycQueue.length})` : ""}
              </TabsTrigger>
              <TabsTrigger value="customers">Customers</TabsTrigger>
              <TabsTrigger value="strategies">Strategies</TabsTrigger>
              <TabsTrigger value="strategy-guide">Strategy guide</TabsTrigger>
              <TabsTrigger value="trades">Trades</TabsTrigger>
              <TabsTrigger value="brokers">Broker health</TabsTrigger>
              <TabsTrigger value="risk">Risk events</TabsTrigger>
              <TabsTrigger value="audit">Audit</TabsTrigger>
              <TabsTrigger value="system">System</TabsTrigger>
            </TabsList>
          </div>
          <TabsContent value="automations" className="mt-4 rounded-xl border border-border bg-card">
            <AutomationsTab automations={automations} />
          </TabsContent>
          <TabsContent value="alerts" className="mt-4 space-y-4">
            <AlertsTab
              isAdmin={isAdmin}
              canTradingOps={canTradingOps}
              openPromptDialog={promptDialog.open}
            />
          </TabsContent>
          <TabsContent value="kyc" className="mt-4 rounded-xl border border-border bg-card">
            <KycTab kycQueue={kycQueue} openPromptDialog={promptDialog.open} />
          </TabsContent>
          <TabsContent value="customers" className="mt-4 space-y-4">
            <CustomersTab
              isAdmin={isAdmin}
              canTradingOps={canTradingOps}
              canPlatformAdmin={canPlatformAdmin}
            />
          </TabsContent>
          <TabsContent value="strategies" className="mt-4 space-y-4">
            <StrategiesTab canTradingOps={canTradingOps} openPromptDialog={promptDialog.open} />
          </TabsContent>
          <TabsContent value="strategy-guide" className="mt-4">
            <StrategyGuideTab />
          </TabsContent>
          <TabsContent value="trades" className="mt-4 rounded-xl border border-border bg-card">
            <TradesTab trades={trades} />
          </TabsContent>
          <TabsContent value="brokers" className="mt-4 rounded-xl border border-border bg-card">
            <BrokerHealthTab brokers={brokers} />
          </TabsContent>
          <TabsContent value="risk" className="mt-4 rounded-xl border border-border bg-card">
            <RiskEventsTab risk={risk} />
          </TabsContent>
          <TabsContent value="audit" className="mt-4 rounded-xl border border-border bg-card">
            <AuditLogTab canPlatformAdmin={canPlatformAdmin} />
          </TabsContent>
          <TabsContent value="system" className="mt-4">
            <SystemTab
              isAdmin={isAdmin}
              canTradingOps={canTradingOps}
              canPlatformAdmin={canPlatformAdmin}
              openPromptDialog={promptDialog.open}
            />
          </TabsContent>
        </Tabs>
      </main>

      {confirmHaltAll && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
          <div className="w-full max-w-md rounded-xl border border-destructive/40 bg-card p-6">
            <div className="flex items-center gap-2 text-destructive">
              <ShieldOff className="h-5 w-5" />
              <h2 className="text-lg font-medium">Halt every running automation?</h2>
            </div>
            <p className="mt-2 text-sm text-muted-foreground">
              Stops every running automation for every user on the platform, immediately. This isn't
              scoped to one account -- everyone's engine stops until you resume it.
            </p>
            <div className="mt-5 flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setConfirmHaltAll(false)}>
                Cancel
              </Button>
              <Button size="sm" variant="destructive" disabled={!canTradingOps} onClick={haltAll}>
                <ShieldOff className="mr-1.5 h-3.5 w-3.5" /> Halt all
              </Button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
