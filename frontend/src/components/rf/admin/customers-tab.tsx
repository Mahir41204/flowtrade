import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { AdminUserSummary } from "@/lib/api/types";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Side } from "@/components/rf/badges";
import { relTime, inr, price } from "@/lib/format";
import { Flame, Pause, Play, Search } from "lucide-react";
import { toast } from "sonner";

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

export function CustomersTab({
  isAdmin,
  canTradingOps,
  canPlatformAdmin,
}: {
  isAdmin: boolean;
  canTradingOps: boolean;
  canPlatformAdmin: boolean;
}) {
  const qc = useQueryClient();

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
  // An empty query is a valid request now (see handlers.AdminHandler.
  // SearchUsers) -- it returns the most recent signups instead of erroring,
  // so this tab has a default view instead of showing nothing until you
  // already know an email to search for.
  const { data: customerResults, isFetching: searchingCustomers } = useQuery({
    queryKey: ["adm-user-search", trimmedQuery],
    queryFn: () => adminApi.searchUsers(trimmedQuery),
    enabled: isAdmin && (trimmedQuery.length === 0 || trimmedQuery.length >= 3),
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

  return (
    <div className="space-y-4">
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
        {trimmedQuery.length === 0 && (
          <p className="mb-2 mt-3 text-xs font-medium text-muted-foreground">Recent signups</p>
        )}
        {(trimmedQuery.length === 0 || trimmedQuery.length >= 3) && (
          <div className="divide-y divide-border rounded-md border border-border">
            {searchingCustomers && <p className="p-3 text-xs text-muted-foreground">Loading…</p>}
            {!searchingCustomers && (customerResults ?? []).length === 0 && (
              <p className="p-3 text-xs text-muted-foreground">
                {trimmedQuery.length === 0 ? "No accounts yet." : "No matching accounts."}
              </p>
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
        {trimmedQuery.length > 0 && trimmedQuery.length < 3 && (
          <p className="mt-3 text-xs text-muted-foreground">
            Type at least 3 characters to search.
          </p>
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

          <div className="rounded-xl border border-destructive/40 bg-destructive/5 p-4">
            <p className="flex items-center gap-2 text-sm font-medium text-destructive">
              <Flame className="h-4 w-4" /> Emergency: flatten all real positions
            </p>
            <p className="mt-1 text-xs text-muted-foreground">
              Cancels every resting real-broker order and closes every open real-broker position for
              this user, across every connected broker. Does not touch the paper book. This does not
              pause the user's automations -- halt them first (or as a follow-up) if you don't want
              a live strategy re-entering on its next tick.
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

          {canPlatformAdmin && selectedUser.role === "admin" && (
            <div className="rounded-xl border border-primary/30 bg-primary/5 p-4">
              <p className="text-sm font-medium">Admin scopes</p>
              <p className="mt-1 text-xs text-muted-foreground">
                Granular permissions within the admin panel. The coarse "admin" role itself stays a
                direct database grant, on purpose -- see the message shown to a signed-in user with
                no admin role at all.
              </p>
              <ul className="mt-3 divide-y divide-border rounded-md border border-border bg-card">
                {ADMIN_SCOPES.map((scope) => {
                  const held = (selectedUser.admin_scopes ?? []).includes(scope);
                  return (
                    <li key={scope} className="flex items-center justify-between gap-3 p-3 text-sm">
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

          <div className="rounded-xl border border-border bg-card">
            <p className="border-b border-border p-4 text-sm font-medium">
              Automations ({(customerAutomations ?? []).length})
            </p>
            {(customerAutomations ?? []).length > 0 ? (
              <ul className="divide-y divide-border">
                {(customerAutomations ?? []).map((a) => (
                  <li key={a.id} className="space-y-2 p-4 text-sm">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="min-w-0">
                        <p className="truncate font-medium">
                          {a.strategies?.name}
                          {a.strategies?.category && (
                            <span className="ml-1.5 text-xs font-normal text-muted-foreground">
                              · {a.strategies.category}
                            </span>
                          )}
                        </p>
                      </div>
                      <div className="flex shrink-0 items-center gap-1.5">
                        <span className="rounded-full border border-border bg-surface px-2 py-0.5 text-[10px] uppercase text-muted-foreground">
                          {a.mode.replace("_", "-")}
                        </span>
                        <span
                          className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                            a.status === "running"
                              ? "bg-success/10 text-success"
                              : a.status === "suspended"
                                ? "bg-warning/15 text-warning"
                                : "bg-muted text-muted-foreground"
                          }`}
                        >
                          {a.status}
                        </span>
                      </div>
                    </div>

                    <div className="grid grid-cols-2 gap-x-4 gap-y-1 text-xs text-muted-foreground sm:grid-cols-4">
                      <span>
                        Capital{" "}
                        <span className="num text-foreground">{inr(Number(a.capital))}</span>
                      </span>
                      <span>
                        Timeframe{" "}
                        <span className="text-foreground">
                          {!a.timeframe || a.timeframe === "1day"
                            ? "Daily"
                            : a.timeframe === "custom"
                              ? `every ${a.custom_timeframe_days}d`
                              : a.timeframe}
                        </span>
                      </span>
                      <span>
                        Pool{" "}
                        <span className="text-foreground">
                          {a.universe_mode === "custom"
                            ? `${a.symbols.length} chosen`
                            : a.universe_mode === "watchlist"
                              ? "Watchlist"
                              : "All tracked"}
                        </span>
                      </span>
                      <span>
                        Started <span className="text-foreground">{relTime(a.started_at)}</span>
                      </span>
                    </div>

                    {a.last_tick_at && (
                      <p className="text-xs text-muted-foreground">
                        Last evaluated {relTime(a.last_tick_at)}
                      </p>
                    )}
                    {a.suspended_reason && (
                      <p className="rounded-md border border-warning/30 bg-warning/5 p-2 text-xs text-warning">
                        {a.suspended_reason}
                      </p>
                    )}
                    {a.entries_halted_at && (
                      <p className="rounded-md border border-border bg-surface p-2 text-xs text-muted-foreground">
                        New entries halted: {a.entries_halted_reason}
                      </p>
                    )}
                  </li>
                ))}
              </ul>
            ) : (
              <p className="p-4 text-xs text-muted-foreground">No automations.</p>
            )}
          </div>

          <div className="grid gap-4 lg:grid-cols-3">
            <div className="rounded-xl border border-border bg-card">
              <p className="border-b border-border p-4 text-sm font-medium">
                Broker connections ({(customerBrokers ?? []).length})
              </p>
              {(customerBrokers ?? []).length > 0 ? (
                <ul className="divide-y divide-border">
                  {(customerBrokers ?? []).map((b) => (
                    <li key={b.id} className="flex items-center justify-between gap-3 p-3 text-sm">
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
                    <li key={t.id} className="flex items-center justify-between gap-3 p-3 text-sm">
                      <span>
                        <Side side={t.side} /> {t.symbol}
                      </span>
                      <span className="text-xs text-muted-foreground">
                        {Number(t.qty)} @ {price(Number(t.price))}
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
                {/* GetRiskEvents caps a scoped (one-user) request at 100 rows
                    -- "Recent" matches the sibling "Recent trades" header
                    above instead of reading as this user's true lifetime
                    count. Found 2026-09-21. */}
                Recent risk events ({(customerRiskEvents ?? []).length})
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
                  Pauses every running/suspended automation for just this account, without stopping
                  the platform for anyone else. Mirrors the platform-wide halt above, scoped to one
                  user.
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
                everything else (existing automations, existing positions) alone. Reducing risk is
                never restricted -- selling out of a position always works.
                {!canTradingOps && " Requires trading-ops or platform-admin access."}
              </p>

              {(customerRestrictions ?? []).length > 0 && (
                <ul className="mt-3 divide-y divide-border rounded-md border border-border bg-card">
                  {(customerRestrictions ?? []).map((r) => (
                    <li key={r.id} className="flex items-center justify-between gap-3 p-3 text-sm">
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
                    !canTradingOps ||
                    !restrictionReason.trim()
                  }
                  onClick={imposeRestriction}
                >
                  Impose
                </Button>
              </div>
              {!restrictionReason.trim() && (
                <p className="mt-1.5 text-xs text-muted-foreground">
                  A reason is required -- it's shown to the user and kept on record.
                </p>
              )}
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
