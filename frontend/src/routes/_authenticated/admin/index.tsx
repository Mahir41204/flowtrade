import { createFileRoute, Link } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useAuthUser, useIsAdmin, useAdminScopes } from "@/lib/use-auth";
import { adminApi, strategiesApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { AdminUserSummary, SEBIRegistration } from "@/lib/api/types";
import { Tabs, TabsList, TabsTrigger, TabsContent } from "@/components/ui/tabs";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Textarea } from "@/components/ui/textarea";
import { Side, PnL } from "@/components/rf/badges";
import {
  Dialog,
  DialogContent,
  DialogHeader,
  DialogTitle,
  DialogDescription,
  DialogFooter,
} from "@/components/ui/dialog";
import {
  ArrowLeft,
  ShieldOff,
  ShieldCheck,
  Search,
  Flame,
  Bell,
  BellOff,
  Pause,
  Play,
  RefreshCw,
} from "lucide-react";
import { inr, relTime } from "@/lib/format";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/admin/")({
  component: Admin,
});

// Granular admin scopes, narrowest to widest -- see models.AdminScopes on
// the backend. Kept as a small local const + label map rather than pulled
// from an endpoint: the set changes about as often as the route table does.
const ADMIN_SCOPES = ["customer_support", "trading_ops", "platform_admin"] as const;
function scopeLabel(scope: string): string {
  switch (scope) {
    case "customer_support":
      return "Customer support — read-only views + KYC review";
    case "trading_ops":
      return "Trading ops — halt/resume, restrictions, flatten, SEBI filing, alerts";
    case "platform_admin":
      return "Platform admin — minimum-capital changes, granting scopes";
    default:
      return scope;
  }
}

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

  // One shared note/reason dialog for every admin action that used to reach
  // for window.prompt() (acknowledge alert, revoke SEBI registration, reject
  // KYC) -- a native prompt looks out of place next to the rest of the UI
  // and can't be styled or made to require a non-empty answer client-side.
  const [promptDialog, setPromptDialog] = useState<{
    title: string;
    description?: string;
    required?: boolean;
    submitLabel?: string;
    onSubmit: (value: string) => void | Promise<void>;
  } | null>(null);
  const [promptValue, setPromptValue] = useState("");
  function closePromptDialog() {
    setPromptDialog(null);
    setPromptValue("");
  }
  async function submitPromptDialog() {
    if (!promptDialog) return;
    if (promptDialog.required && !promptValue.trim()) return;
    const { onSubmit } = promptDialog;
    const value = promptValue;
    closePromptDialog();
    await onSubmit(value);
  }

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

  // ---- Alerts (SPEC.md's Phase 1 "basic incident/alert flow") -----------
  const [alertFilter, setAlertFilter] = useState<"unacknowledged" | "all">("unacknowledged");
  const { data: alerts } = useQuery({
    queryKey: ["adm-alerts", alertFilter],
    queryFn: () => adminApi.alerts(alertFilter === "unacknowledged"),
    enabled: isAdmin,
    refetchInterval: 30_000,
  });
  const { data: unacknowledgedAlerts } = useQuery({
    queryKey: ["adm-alerts", "unacknowledged"],
    queryFn: () => adminApi.alerts(true),
    enabled: isAdmin,
    refetchInterval: 30_000,
  });

  function acknowledgeAlert(id: string) {
    setPromptValue("");
    setPromptDialog({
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

  async function raiseTestAlert() {
    try {
      await adminApi.raiseTestAlert();
      qc.invalidateQueries({ queryKey: ["adm-alerts"] });
      toast.success("Test alert raised");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to raise test alert");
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

  // ---- Customer lookup (see AdminHandler.SearchUsers) --------------------
  // Previously there was no way for an admin to find a userId at all short
  // of querying the database directly, which made FlattenAll below --
  // described in its own doc comment as "the single most consequential
  // endpoint in this codebase" -- reachable only via curl. selectedUser is
  // stored as the full row (not just an id) so the detail panel keeps
  // showing who's selected even after a new search replaces the results list.
  const [customerQuery, setCustomerQuery] = useState("");
  const [selectedUser, setSelectedUser] = useState<AdminUserSummary | null>(null);
  const [flattenConfirm, setFlattenConfirm] = useState("");
  const [flattening, setFlattening] = useState(false);

  const trimmedQuery = customerQuery.trim();
  const { data: customerResults, isFetching: searchingCustomers } = useQuery({
    queryKey: ["adm-user-search", trimmedQuery],
    queryFn: () => adminApi.searchUsers(trimmedQuery),
    enabled: isAdmin && trimmedQuery.length >= 3,
  });
  const { data: customerAutomations } = useQuery({
    queryKey: ["adm-automations", selectedUser?.id],
    queryFn: () => adminApi.automations(selectedUser!.id),
    enabled: isAdmin && !!selectedUser,
  });
  const { data: customerTrades } = useQuery({
    queryKey: ["adm-trades", selectedUser?.id],
    queryFn: () => adminApi.trades(selectedUser!.id),
    enabled: isAdmin && !!selectedUser,
  });
  const { data: customerRiskEvents } = useQuery({
    queryKey: ["adm-risk", selectedUser?.id],
    queryFn: () => adminApi.riskEvents(selectedUser!.id),
    enabled: isAdmin && !!selectedUser,
  });
  const { data: customerBrokers } = useQuery({
    queryKey: ["adm-brokers", selectedUser?.id],
    queryFn: () => adminApi.brokers(selectedUser!.id),
    enabled: isAdmin && !!selectedUser,
  });
  const { data: customerRestrictions } = useQuery({
    queryKey: ["adm-restrictions", selectedUser?.id],
    queryFn: () => adminApi.userRestrictions(selectedUser!.id),
    enabled: isAdmin && !!selectedUser,
  });
  const activeRestrictionKinds = new Set(
    (customerRestrictions ?? []).filter((r) => !r.lifted_at).map((r) => r.kind),
  );
  const [restrictionKind, setRestrictionKind] = useState("manual_trading_blocked");
  const [restrictionReason, setRestrictionReason] = useState("");
  const [imposingRestriction, setImposingRestriction] = useState(false);
  const [haltingUser, setHaltingUser] = useState(false);

  async function imposeRestriction() {
    if (!selectedUser) return;
    if (!restrictionReason.trim()) {
      toast.error("A reason is required -- it's shown to the user and kept on record");
      return;
    }
    setImposingRestriction(true);
    try {
      await adminApi.imposeRestriction(selectedUser.id, restrictionKind, restrictionReason.trim());
      qc.invalidateQueries({ queryKey: ["adm-restrictions", selectedUser.id] });
      setRestrictionReason("");
      toast.success("Restriction imposed");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to impose restriction");
    } finally {
      setImposingRestriction(false);
    }
  }

  async function liftRestriction(id: string) {
    if (!selectedUser) return;
    try {
      await adminApi.liftRestriction(id);
      qc.invalidateQueries({ queryKey: ["adm-restrictions", selectedUser.id] });
      toast.success("Restriction lifted");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to lift restriction");
    }
  }

  const [scopeBusy, setScopeBusy] = useState<string | null>(null);
  async function grantScope(scope: string) {
    if (!selectedUser) return;
    setScopeBusy(scope);
    try {
      await adminApi.grantAdminScope(selectedUser.id, scope);
      setSelectedUser({
        ...selectedUser,
        admin_scopes: [...(selectedUser.admin_scopes ?? []), scope],
      });
      qc.invalidateQueries({ queryKey: ["adm-user-search"] });
      toast.success(`Granted ${scopeLabel(scope).split(" — ")[0]}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to grant scope");
    } finally {
      setScopeBusy(null);
    }
  }

  async function revokeScope(scope: string) {
    if (!selectedUser) return;
    setScopeBusy(scope);
    try {
      await adminApi.revokeAdminScope(selectedUser.id, scope);
      setSelectedUser({
        ...selectedUser,
        admin_scopes: (selectedUser.admin_scopes ?? []).filter((s) => s !== scope),
      });
      qc.invalidateQueries({ queryKey: ["adm-user-search"] });
      toast.success(`Revoked ${scopeLabel(scope).split(" — ")[0]}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to revoke scope");
    } finally {
      setScopeBusy(null);
    }
  }

  async function haltThisUser() {
    if (!selectedUser) return;
    setHaltingUser(true);
    try {
      const res = await adminApi.haltUser(selectedUser.id);
      qc.invalidateQueries({ queryKey: ["adm-automations", selectedUser.id] });
      toast.success(`${res.paused} automation(s) paused for this user`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to halt this user's automations");
    } finally {
      setHaltingUser(false);
    }
  }

  async function resumeThisUser() {
    if (!selectedUser) return;
    setHaltingUser(true);
    try {
      const res = await adminApi.resumeUser(selectedUser.id);
      qc.invalidateQueries({ queryKey: ["adm-automations", selectedUser.id] });
      toast.success(`${res.resumed} automation(s) resumed for this user`);
    } catch (err) {
      toast.error(
        err instanceof ApiError ? err.message : "Failed to resume this user's automations",
      );
    } finally {
      setHaltingUser(false);
    }
  }

  const flattenPhrase = "FLATTEN ALL POSITIONS";
  async function flattenAll() {
    if (!selectedUser) return;
    if (flattenConfirm !== flattenPhrase) {
      toast.error(`Type "${flattenPhrase}" exactly to confirm`);
      return;
    }
    setFlattening(true);
    try {
      const result = await adminApi.flattenAll(selectedUser.id, flattenConfirm);
      if (result.errors > 0) {
        toast.warning(
          `${result.positions_closed} position(s) closed, ${result.orders_cancelled} order(s) cancelled -- ${result.errors} error(s), see details below`,
        );
      } else {
        toast.success(
          `${result.positions_closed} position(s) closed, ${result.orders_cancelled} order(s) cancelled`,
        );
      }
      setFlattenConfirm("");
      qc.invalidateQueries({ queryKey: ["adm-brokers", selectedUser.id] });
      qc.invalidateQueries({ queryKey: ["adm-trades", selectedUser.id] });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Flatten failed");
    } finally {
      setFlattening(false);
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
    setPromptValue("");
    setPromptDialog({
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

  async function recordKycDecision(userId: string, decision: "approve" | "reject", notes: string) {
    try {
      await adminApi.reviewKYC(userId, decision, notes);
      qc.invalidateQueries({ queryKey: ["adm-kyc"] });
      toast.success(decision === "approve" ? "KYC approved" : "KYC rejected");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to record decision");
    }
  }

  function decideKyc(userId: string, decision: "approve" | "reject") {
    if (decision === "approve") {
      void recordKycDecision(userId, "approve", "");
      return;
    }
    setPromptValue("");
    setPromptDialog({
      title: "Reject KYC",
      description: "Reason for rejection -- shown to the user. Required.",
      required: true,
      submitLabel: "Reject",
      onSubmit: (notes) => recordKycDecision(userId, "reject", notes),
    });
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
      <Dialog open={!!promptDialog} onOpenChange={(open) => !open && closePromptDialog()}>
        <DialogContent className="sm:max-w-md">
          <DialogHeader>
            <DialogTitle>{promptDialog?.title}</DialogTitle>
            {promptDialog?.description && (
              <DialogDescription>{promptDialog.description}</DialogDescription>
            )}
          </DialogHeader>
          <Textarea
            value={promptValue}
            onChange={(e) => setPromptValue(e.target.value)}
            placeholder="Note…"
            autoFocus
            onKeyDown={(e) => {
              if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) submitPromptDialog();
            }}
          />
          <DialogFooter>
            <Button variant="outline" onClick={closePromptDialog}>
              Cancel
            </Button>
            <Button
              onClick={submitPromptDialog}
              disabled={!!promptDialog?.required && !promptValue.trim()}
            >
              {promptDialog?.submitLabel ?? "Submit"}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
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
            <Button variant="destructive" size="sm" disabled={!canTradingOps} onClick={haltAll}>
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
            <TabsTrigger value="alerts">
              Alerts
              {unacknowledgedAlerts && unacknowledgedAlerts.length > 0
                ? ` (${unacknowledgedAlerts.length})`
                : ""}
            </TabsTrigger>
            <TabsTrigger value="customers">Customers</TabsTrigger>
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
                    <td className="num p-4 text-right">{inr(Number(a.capital))}</td>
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
                    <td className="p-4">
                      <Side side={t.side} />
                    </td>
                    <td className="num p-4 text-right">{Number(t.qty)}</td>
                    <td className="num p-4 text-right">₹{Number(t.price).toFixed(2)}</td>
                    <td className="p-4 text-right">
                      <PnL value={Number(t.pnl)} />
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
                      {/* Real vendor evidence when Cashfree PAN verification
                          is configured (see internal/kyc/cashfree) --
                          absent, not a red flag, when it isn't: this is
                          "ready but not activated" the same way the Upstox
                          broker adapter is. Never a decision on its own. */}
                      {k.pan_verification_checked && (
                        <p className="mt-1 flex items-center gap-1.5 text-xs">
                          <span
                            className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                              k.pan_verification_valid
                                ? "bg-success/10 text-success"
                                : "bg-destructive/10 text-destructive"
                            }`}
                          >
                            PAN{" "}
                            {k.pan_verification_status ||
                              (k.pan_verification_valid ? "valid" : "invalid")}
                          </span>
                          {k.pan_verification_name_match && (
                            <span
                              className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                                k.pan_verification_name_match === "DIRECT_MATCH"
                                  ? "bg-success/10 text-success"
                                  : k.pan_verification_name_match === "NO_MATCH"
                                    ? "bg-destructive/10 text-destructive"
                                    : "bg-warning/10 text-warning"
                              }`}
                            >
                              name {k.pan_verification_name_match.replace(/_/g, " ").toLowerCase()}
                            </span>
                          )}
                        </p>
                      )}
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
              <div className="p-6 text-sm text-muted-foreground">
                No KYC submissions pending review.
              </div>
            )}
          </TabsContent>
          <TabsContent value="alerts" className="mt-4 space-y-4">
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
                <Button
                  size="sm"
                  variant="outline"
                  disabled={!canTradingOps}
                  onClick={raiseTestAlert}
                >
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
          </TabsContent>
          <TabsContent value="customers" className="mt-4 space-y-4">
            <div className="rounded-xl border border-border bg-card p-4">
              <div className="relative">
                <Search className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-muted-foreground" />
                <Input
                  value={customerQuery}
                  onChange={(e) => setCustomerQuery(e.target.value)}
                  placeholder="Search by email (3+ characters)"
                  className="pl-9"
                />
              </div>
              {trimmedQuery.length >= 3 && (
                <div className="mt-3 divide-y divide-border rounded-md border border-border">
                  {searchingCustomers && (
                    <p className="p-3 text-xs text-muted-foreground">Searching…</p>
                  )}
                  {!searchingCustomers && (customerResults ?? []).length === 0 && (
                    <p className="p-3 text-xs text-muted-foreground">No matching accounts.</p>
                  )}
                  {(customerResults ?? []).map((u) => (
                    <button
                      key={u.id}
                      onClick={() => {
                        setSelectedUser(u);
                        setFlattenConfirm("");
                      }}
                      className={`flex w-full items-center justify-between gap-4 p-3 text-left text-sm transition-colors hover:bg-surface-2 ${selectedUser?.id === u.id ? "bg-primary/5" : ""}`}
                    >
                      <div className="min-w-0">
                        <p className="truncate font-medium">{u.email}</p>
                        <p className="truncate text-xs text-muted-foreground">
                          {u.full_name || "(no name given)"} · joined {relTime(u.created_at)}
                        </p>
                      </div>
                      <div className="flex shrink-0 items-center gap-2">
                        {u.role === "admin" && (
                          <span className="rounded-full bg-primary/10 px-2 py-0.5 text-[10px] uppercase text-primary">
                            admin
                          </span>
                        )}
                        <span
                          className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                            u.kyc_status === "verified"
                              ? "bg-success/10 text-success"
                              : u.kyc_status === "rejected"
                                ? "bg-destructive/10 text-destructive"
                                : "bg-muted text-muted-foreground"
                          }`}
                        >
                          KYC {u.kyc_status}
                        </span>
                      </div>
                    </button>
                  ))}
                </div>
              )}
            </div>

            {selectedUser && (
              <div className="space-y-4">
                <div className="rounded-xl border border-border bg-card p-4">
                  <p className="text-sm font-medium">{selectedUser.email}</p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    {selectedUser.full_name || "(no name given)"} · role {selectedUser.role} · MFA{" "}
                    {selectedUser.mfa_enabled ? "enabled" : "not enabled"} · joined{" "}
                    {relTime(selectedUser.created_at)}
                  </p>
                </div>

                {canPlatformAdmin && selectedUser.role === "admin" && (
                  <div className="rounded-xl border border-primary/30 bg-primary/5 p-4">
                    <p className="text-sm font-medium">Admin scopes</p>
                    <p className="mt-1 text-xs text-muted-foreground">
                      Granular permissions within the admin panel. The coarse "admin" role itself
                      stays a direct database grant, on purpose -- see the message shown to a
                      signed-in user with no admin role at all.
                    </p>
                    <ul className="mt-3 divide-y divide-border rounded-md border border-border bg-card">
                      {ADMIN_SCOPES.map((scope) => {
                        const held = (selectedUser.admin_scopes ?? []).includes(scope);
                        return (
                          <li
                            key={scope}
                            className="flex items-center justify-between gap-3 p-3 text-sm"
                          >
                            <span className={held ? "font-medium" : "text-muted-foreground"}>
                              {scopeLabel(scope)}
                            </span>
                            <Button
                              size="sm"
                              variant="outline"
                              className="shrink-0"
                              disabled={scopeBusy === scope}
                              onClick={() => (held ? revokeScope(scope) : grantScope(scope))}
                            >
                              {held ? "Revoke" : "Grant"}
                            </Button>
                          </li>
                        );
                      })}
                    </ul>
                  </div>
                )}

                <div className="grid gap-4 lg:grid-cols-2">
                  <div className="rounded-xl border border-border bg-card">
                    <p className="border-b border-border p-4 text-sm font-medium">
                      Automations ({(customerAutomations ?? []).length})
                    </p>
                    {(customerAutomations ?? []).length > 0 ? (
                      <ul className="divide-y divide-border">
                        {(customerAutomations ?? []).map((a) => (
                          <li
                            key={a.id}
                            className="flex items-center justify-between gap-3 p-3 text-sm"
                          >
                            <span className="min-w-0 truncate">{a.strategies?.name}</span>
                            <span className="shrink-0 text-xs uppercase text-muted-foreground">
                              {a.mode} · {a.status}
                            </span>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="p-4 text-xs text-muted-foreground">No automations.</p>
                    )}
                  </div>

                  <div className="rounded-xl border border-border bg-card">
                    <p className="border-b border-border p-4 text-sm font-medium">
                      Broker connections ({(customerBrokers ?? []).length})
                    </p>
                    {(customerBrokers ?? []).length > 0 ? (
                      <ul className="divide-y divide-border">
                        {(customerBrokers ?? []).map((b) => (
                          <li
                            key={b.id}
                            className="flex items-center justify-between gap-3 p-3 text-sm"
                          >
                            <span>{b.broker}</span>
                            <span
                              className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${b.status === "connected" ? "bg-success/10 text-success" : "bg-destructive/10 text-destructive"}`}
                            >
                              {b.status}
                            </span>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="p-4 text-xs text-muted-foreground">No broker connections.</p>
                    )}
                  </div>

                  <div className="rounded-xl border border-border bg-card">
                    <p className="border-b border-border p-4 text-sm font-medium">
                      Recent trades ({(customerTrades ?? []).length})
                    </p>
                    {(customerTrades ?? []).length > 0 ? (
                      <ul className="max-h-64 divide-y divide-border overflow-y-auto">
                        {(customerTrades ?? []).map((t) => (
                          <li
                            key={t.id}
                            className="flex items-center justify-between gap-3 p-3 text-sm"
                          >
                            <span>
                              <Side side={t.side} /> {t.symbol}
                            </span>
                            <span className="text-xs text-muted-foreground">
                              {Number(t.qty)} @ ₹{Number(t.price).toFixed(2)}
                            </span>
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="p-4 text-xs text-muted-foreground">No trades.</p>
                    )}
                  </div>

                  <div className="rounded-xl border border-border bg-card">
                    <p className="border-b border-border p-4 text-sm font-medium">
                      Risk events ({(customerRiskEvents ?? []).length})
                    </p>
                    {(customerRiskEvents ?? []).length > 0 ? (
                      <ul className="max-h-64 divide-y divide-border overflow-y-auto">
                        {(customerRiskEvents ?? []).map((r) => (
                          <li key={r.id} className="p-3 text-sm">
                            <span className="rounded bg-warning/15 px-1.5 py-0.5 text-[10px] uppercase text-warning">
                              {r.severity}
                            </span>{" "}
                            {r.kind}
                          </li>
                        ))}
                      </ul>
                    ) : (
                      <p className="p-4 text-xs text-muted-foreground">No risk events.</p>
                    )}
                  </div>
                </div>

                <div className="rounded-xl border border-warning/40 bg-warning/5 p-4">
                  <div className="flex flex-wrap items-center justify-between gap-3">
                    <div>
                      <p className="text-sm font-medium text-warning">Automations (this user)</p>
                      <p className="mt-1 text-xs text-muted-foreground">
                        Pauses every running/suspended automation for just this account, without
                        stopping the platform for anyone else. Mirrors the platform-wide halt above,
                        scoped to one user.
                        {!canTradingOps && " Requires trading-ops or platform-admin access."}
                      </p>
                    </div>
                    <div className="flex shrink-0 gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={haltingUser || !canTradingOps}
                        onClick={resumeThisUser}
                      >
                        <Play className="mr-1 h-3.5 w-3.5" /> Resume
                      </Button>
                      <Button
                        size="sm"
                        variant="destructive"
                        disabled={haltingUser || !canTradingOps}
                        onClick={haltThisUser}
                      >
                        <Pause className="mr-1 h-3.5 w-3.5" /> Halt
                      </Button>
                    </div>
                  </div>

                  <div className="mt-4 border-t border-warning/20 pt-4">
                    <p className="text-sm font-medium text-warning">Restrictions</p>
                    <p className="mt-1 text-xs text-muted-foreground">
                      Narrower than halting: each kind blocks one specific NEW action while leaving
                      everything else (existing automations, existing positions) alone. Reducing
                      risk is never restricted -- selling out of a position always works.
                      {!canTradingOps && " Requires trading-ops or platform-admin access."}
                    </p>

                    {(customerRestrictions ?? []).length > 0 && (
                      <ul className="mt-3 divide-y divide-border rounded-md border border-border bg-card">
                        {(customerRestrictions ?? []).map((r) => (
                          <li
                            key={r.id}
                            className="flex items-center justify-between gap-3 p-3 text-sm"
                          >
                            <div className="min-w-0">
                              <p className="font-medium">
                                {r.kind === "manual_trading_blocked"
                                  ? "Manual buy orders blocked"
                                  : "New automation deployments blocked"}
                                {r.lifted_at && (
                                  <span className="ml-2 text-xs uppercase text-muted-foreground">
                                    lifted
                                  </span>
                                )}
                              </p>
                              <p className="truncate text-xs text-muted-foreground">
                                {r.reason} · imposed {relTime(r.imposed_at)}
                                {r.lifted_at ? ` · lifted ${relTime(r.lifted_at)}` : ""}
                              </p>
                            </div>
                            {!r.lifted_at && (
                              <Button
                                size="sm"
                                variant="outline"
                                className="shrink-0"
                                disabled={!canTradingOps}
                                onClick={() => liftRestriction(r.id)}
                              >
                                Lift
                              </Button>
                            )}
                          </li>
                        ))}
                      </ul>
                    )}

                    <div className="mt-3 flex flex-wrap items-center gap-2">
                      <select
                        value={restrictionKind}
                        onChange={(e) => setRestrictionKind(e.target.value)}
                        className="rounded-md border border-border bg-surface px-2 py-2 text-sm"
                      >
                        <option
                          value="manual_trading_blocked"
                          disabled={activeRestrictionKinds.has("manual_trading_blocked")}
                        >
                          Block manual buy orders
                        </option>
                        <option
                          value="deployments_blocked"
                          disabled={activeRestrictionKinds.has("deployments_blocked")}
                        >
                          Block new automation deployments
                        </option>
                      </select>
                      <Input
                        value={restrictionReason}
                        onChange={(e) => setRestrictionReason(e.target.value)}
                        placeholder="Reason (shown to the user)"
                        className="max-w-xs"
                      />
                      <Button
                        size="sm"
                        variant="outline"
                        disabled={
                          imposingRestriction ||
                          activeRestrictionKinds.has(restrictionKind) ||
                          !canTradingOps
                        }
                        onClick={imposeRestriction}
                      >
                        Impose
                      </Button>
                    </div>
                  </div>
                </div>

                <div className="rounded-xl border border-destructive/40 bg-destructive/5 p-4">
                  <p className="flex items-center gap-2 text-sm font-medium text-destructive">
                    <Flame className="h-4 w-4" /> Emergency: flatten all real positions
                  </p>
                  <p className="mt-1 text-xs text-muted-foreground">
                    Cancels every resting real-broker order and closes every open real-broker
                    position for this user, across every connected broker. Does not touch paper or
                    live-sim books. This does not pause the user's automations -- halt them first
                    (or as a follow-up) if you don't want a live strategy re-entering on its next
                    tick.
                    {!canTradingOps && " Requires trading-ops or platform-admin access."}
                  </p>
                  <div className="mt-3 flex flex-wrap items-center gap-2">
                    <Input
                      value={flattenConfirm}
                      onChange={(e) => setFlattenConfirm(e.target.value)}
                      placeholder={`Type "${flattenPhrase}" to confirm`}
                      className="max-w-xs"
                    />
                    <Button
                      variant="destructive"
                      disabled={flattenConfirm !== flattenPhrase || flattening || !canTradingOps}
                      onClick={flattenAll}
                    >
                      {flattening ? "Flattening…" : "Flatten all positions"}
                    </Button>
                  </div>
                </div>
              </div>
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
                <p className="text-sm font-medium">SEBI algo-registration status by strategy</p>
                <p className="mt-1 text-xs text-muted-foreground">
                  An operator attestation, not a verified fact -- but a real gate: a strategy can't
                  be deployed in "live" mode (real broker orders) until it's marked "registered"
                  here.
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
          </TabsContent>
        </Tabs>
      </main>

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
