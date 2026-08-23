import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { brokersApi, type MotilalOswalLogin } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { BrokerConnection, ReconciliationDiscrepancy } from "@/lib/api/types";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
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
import { SIMULATED_BROKERS, brokerFor, type BrokerKind } from "@/lib/providers/broker/simulated";
import { relTime, price } from "@/lib/format";
import {
  CheckCircle2,
  XCircle,
  Plug,
  Trash2,
  LineChart,
  RefreshCw,
  FlaskConical,
} from "lucide-react";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/brokers")({
  component: Brokers,
});

const MOTILAL_OSWAL_NAME = "Motilal Oswal";
const UPSTOX_NAME = "Upstox";

function displayNameFor(c: BrokerConnection): string {
  if (c.broker === "motilal_oswal") return c.account_label || MOTILAL_OSWAL_NAME;
  if (c.broker === "upstox") return c.account_label || UPSTOX_NAME;
  return c.account_label || SIMULATED_BROKERS[c.broker as BrokerKind] || c.broker;
}

// What to say about session freshness once connected -- each broker's
// hosted-login session lapses on its own daily schedule (see
// brokersession.Resolve), so "connected" alone isn't the whole story.
function statusSubtitle(c: BrokerConnection): string {
  if (c.status !== "connected") return c.last_error || "Connection failed";
  if (c.broker === "motilal_oswal") {
    return c.auth_mode === "hosted"
      ? `Connected ${relTime(c.connected_at)} · reconnect each morning after 6 AM`
      : c.auth_mode === "direct"
        ? `Connected ${relTime(c.connected_at)} · auto-refreshes daily`
        : `Connected ${relTime(c.connected_at)}`;
  }
  if (c.broker === "upstox") {
    return `Connected ${relTime(c.connected_at)} · reconnect daily once the session lapses`;
  }
  return `Connected ${relTime(c.connected_at)}`;
}

function Brokers() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [connecting, setConnecting] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [showMotilalForm, setShowMotilalForm] = useState(false);
  const [betaDialogOpen, setBetaDialogOpen] = useState(false);
  const [confirmDisconnect, setConfirmDisconnect] = useState<BrokerConnection | null>(null);

  // Shared by every connect attempt below (real brokers and simulated
  // alike -- see handlers/broker.go's betaModeBlocked, which now refuses
  // all six uniformly rather than just Motilal Oswal/Upstox): the backend
  // tags the response `code: "beta_mode"` specifically so this can be shown
  // as a dedicated popup card instead of a generic error toast. Any other
  // failure still falls through to the caller's own toast.
  function handleConnectError(err: unknown): boolean {
    if (err instanceof ApiError && err.code === "beta_mode") {
      setBetaDialogOpen(true);
      return true;
    }
    return false;
  }

  const { data: connections } = useQuery({
    queryKey: ["brokers", user?.id],
    queryFn: () => brokersApi.list(),
    enabled: !!user,
  });

  async function connect(kind: BrokerKind) {
    if (!user) return;
    setConnecting(kind);
    try {
      const broker = brokerFor(kind);
      const { token } = await broker.connect();
      await brokersApi.connect(kind, `${SIMULATED_BROKERS[kind]} · ${token.slice(4, 10)}`);
      qc.invalidateQueries();
      toast.success(`${SIMULATED_BROKERS[kind]} connected`);
    } catch (err) {
      if (!handleConnectError(err)) {
        toast.error(err instanceof ApiError ? err.message : "Connection failed");
      }
    } finally {
      setConnecting(null);
    }
  }

  // Model A (default): send the browser to Motilal Oswal's own login page --
  // this app never sees the password. MO redirects back to
  // /app/brokers/callback/motilal_oswal, which exchanges the callback for a
  // connection (see that route). Navigates away, so there's no success/error
  // handling here beyond "couldn't even get a login URL."
  async function connectMotilalHosted() {
    if (!user) return;
    setConnecting("motilal_oswal");
    try {
      const { login_url } = await brokersApi.hostedLoginUrl("motilal_oswal");
      window.location.href = login_url;
    } catch (err) {
      if (!handleConnectError(err)) {
        toast.error(err instanceof ApiError ? err.message : "Couldn't start Motilal Oswal login");
      }
      setConnecting(null);
    }
  }

  // Upstox is OAuth2/hosted-login only -- see backend/internal/broker/upstox's
  // doc comment for why there's no Model B/password-form equivalent to build
  // for it. Inert until UPSTOX_CLIENT_ID/SECRET are configured server-side
  // (see config.Config.UpstoxClientID) -- until then this fails with
  // "not configured" rather than redirecting anywhere, same as a disconnected
  // Motilal Oswal would.
  async function connectUpstoxHosted() {
    if (!user) return;
    setConnecting("upstox");
    try {
      const { login_url } = await brokersApi.hostedLoginUrl("upstox");
      window.location.href = login_url;
    } catch (err) {
      if (!handleConnectError(err)) {
        toast.error(err instanceof ApiError ? err.message : "Couldn't start Upstox login");
      }
      setConnecting(null);
    }
  }

  // Model B (opt-in, "advanced"): Motilal Oswal has a real adapter (see
  // backend/internal/broker/motilaloswal), so this actually logs into MO
  // with the credentials below -- captured here in the browser and sent
  // once to the backend, never stored in an env var (see
  // models.BrokerCredential, encrypted at rest). A failure here is a real
  // login failure (bad password/2FA/TOTP), not a coin flip.
  async function connectMotilalOswal(login: MotilalOswalLogin) {
    if (!user) return;
    setConnecting("motilal_oswal");
    try {
      await brokersApi.connect("motilal_oswal", MOTILAL_OSWAL_NAME, login);
      qc.invalidateQueries();
      toast.success(`${MOTILAL_OSWAL_NAME} connected`);
      setShowMotilalForm(false);
    } catch (err) {
      // Beta mode is refused before a connection row is ever written, so
      // there's no failed attempt to reconcile here the way a real login
      // failure has -- skip the invalidate for that one case.
      if (!handleConnectError(err)) {
        qc.invalidateQueries(); // still record the failed attempt's error state
        toast.error(err instanceof ApiError ? err.message : "Connection failed");
      }
    } finally {
      setConnecting(null);
    }
  }

  async function disconnect(id: string) {
    try {
      await brokersApi.disconnect(id);
      qc.invalidateQueries();
      toast.success("Disconnected");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Couldn't disconnect");
    } finally {
      setConfirmDisconnect(null);
    }
  }

  async function toggleAutoTrading(conn: BrokerConnection) {
    try {
      await brokersApi.toggleAutoTrading(conn.id, !conn.auto_trading_enabled);
      qc.invalidateQueries();
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update");
    }
  }

  const allConnections = connections ?? [];
  const connectedKinds = new Set<string>(allConnections.map((c) => c.broker));
  // Gate the hosted-connect option on a *healthy* connection, not merely on
  // one existing: a failed attempt is recorded as a status:"error"
  // connection (see handlers.finalizeBrokerConnect), and keying off length
  // alone would leave a failed connect with no way to retry short of
  // deleting the row first.
  const hasHealthyMotilal = allConnections.some(
    (c) => c.broker === "motilal_oswal" && c.status === "connected",
  );
  const hasHealthyUpstox = allConnections.some(
    (c) => c.broker === "upstox" && c.status === "connected",
  );

  return (
    <>
      <PageHeader
        title="Broker connections"
        subtitle="Motilal Oswal and Upstox are real integrations; Zerodha, Groww, Angel One and Dhan are simulated connectors."
      />
      <PageBody>
        <Section
          title="Connect a broker"
          subtitle="Every broker this app supports, in one place -- connect one below, or add another of the same kind."
        >
          <div className="divide-y divide-border">
            <div className="p-5">
              {!hasHealthyMotilal &&
                (!showMotilalForm ? (
                  <div className="space-y-2">
                    <div className="flex items-center justify-between gap-4">
                      <div className="flex items-center gap-3">
                        <div className="grid h-10 w-10 shrink-0 place-items-center rounded-md bg-primary/10 text-primary">
                          <Plug className="h-4 w-4" />
                        </div>
                        <div>
                          <p className="text-sm font-medium">{MOTILAL_OSWAL_NAME}</p>
                          <p className="text-xs text-muted-foreground">
                            Real market data and trading -- you'll log in on Motilal Oswal's own
                            page
                          </p>
                        </div>
                      </div>
                      <Button
                        size="sm"
                        onClick={connectMotilalHosted}
                        disabled={connecting === "motilal_oswal"}
                      >
                        {connecting === "motilal_oswal"
                          ? "Redirecting…"
                          : allConnections.some((c) => c.broker === "motilal_oswal")
                            ? "Try again"
                            : "Connect"}
                      </Button>
                    </div>
                    <button
                      type="button"
                      onClick={() => setShowMotilalForm(true)}
                      className="pl-13 text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
                    >
                      Use password login instead (advanced)
                    </button>
                  </div>
                ) : (
                  <MotilalConnectForm
                    connecting={connecting === "motilal_oswal"}
                    onSubmit={connectMotilalOswal}
                    onCancel={() => setShowMotilalForm(false)}
                  />
                ))}
              {hasHealthyMotilal && (
                <div className="flex items-center gap-3">
                  <div className="grid h-10 w-10 shrink-0 place-items-center rounded-md bg-success/10 text-success">
                    <CheckCircle2 className="h-4 w-4" />
                  </div>
                  <div>
                    <p className="text-sm font-medium">{MOTILAL_OSWAL_NAME}</p>
                    <p className="text-xs text-muted-foreground">
                      Connected -- see your connection below to manage it, or connect a different MO
                      account
                    </p>
                  </div>
                  <Button
                    size="sm"
                    variant="outline"
                    className="ml-auto shrink-0"
                    onClick={connectMotilalHosted}
                    disabled={connecting === "motilal_oswal"}
                  >
                    {connecting === "motilal_oswal" ? "Redirecting…" : "Add another"}
                  </Button>
                </div>
              )}
            </div>

            <div className="flex items-center justify-between gap-4 p-5">
              <div className="flex items-center gap-3">
                <div
                  className={`grid h-10 w-10 shrink-0 place-items-center rounded-md ${hasHealthyUpstox ? "bg-success/10 text-success" : "bg-primary/10 text-primary"}`}
                >
                  {hasHealthyUpstox ? (
                    <CheckCircle2 className="h-4 w-4" />
                  ) : (
                    <Plug className="h-4 w-4" />
                  )}
                </div>
                <div>
                  <p className="text-sm font-medium">{UPSTOX_NAME}</p>
                  <p className="text-xs text-muted-foreground">
                    {hasHealthyUpstox
                      ? "Connected -- see your connection below to manage it, or connect a different Upstox account"
                      : "Real market data and trading -- you'll log in on Upstox's own page"}
                  </p>
                </div>
              </div>
              <Button
                size="sm"
                variant={hasHealthyUpstox ? "outline" : "default"}
                onClick={connectUpstoxHosted}
                disabled={connecting === "upstox"}
              >
                {connecting === "upstox"
                  ? "Redirecting…"
                  : hasHealthyUpstox
                    ? "Add another"
                    : allConnections.some((c) => c.broker === "upstox")
                      ? "Try again"
                      : "Connect"}
              </Button>
            </div>

            {Object.entries(SIMULATED_BROKERS).map(([kind, name]) => {
              const connected = connectedKinds.has(kind);
              return (
                <div key={kind} className="flex items-center justify-between gap-4 p-5">
                  <div className="flex items-center gap-3">
                    <div
                      className={`grid h-10 w-10 shrink-0 place-items-center rounded-md ${connected ? "bg-success/10 text-success" : "bg-primary/10 text-primary"}`}
                    >
                      {connected ? (
                        <CheckCircle2 className="h-4 w-4" />
                      ) : (
                        <Plug className="h-4 w-4" />
                      )}
                    </div>
                    <div>
                      <p className="text-sm font-medium">{name}</p>
                      <p className="text-xs text-muted-foreground">
                        Simulated connector -- {connected ? "connected" : "not connected"}
                      </p>
                    </div>
                  </div>
                  <Button
                    size="sm"
                    variant={connected ? "outline" : "default"}
                    onClick={() => connect(kind as BrokerKind)}
                    disabled={connecting === kind}
                  >
                    {connecting === kind ? "Connecting…" : connected ? "Add another" : "Connect"}
                  </Button>
                </div>
              );
            })}
          </div>
        </Section>

        {allConnections.length > 0 ? (
          <div className="grid gap-6 lg:grid-cols-2">
            {allConnections.map((c) => (
              <Section key={c.id} title={displayNameFor(c)}>
                <div className="p-5">
                  <div className="flex items-center justify-between gap-4">
                    <div className="flex items-center gap-3">
                      {c.status === "connected" ? (
                        <CheckCircle2 className="h-5 w-5 shrink-0 text-success" />
                      ) : (
                        <XCircle className="h-5 w-5 shrink-0 text-destructive" />
                      )}
                      <p className="text-xs text-muted-foreground">{statusSubtitle(c)}</p>
                    </div>
                    <div className="flex shrink-0 items-center gap-2">
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => setExpanded(expanded === c.id ? null : c.id)}
                      >
                        <LineChart className="mr-1.5 h-3.5 w-3.5" />
                        {expanded === c.id ? "Hide account" : "View account"}
                      </Button>
                      <Button
                        size="sm"
                        variant="ghost"
                        onClick={() => setConfirmDisconnect(c)}
                        aria-label={`Disconnect ${displayNameFor(c)}`}
                      >
                        <Trash2 className="h-4 w-4 text-destructive" />
                      </Button>
                    </div>
                  </div>

                  <div className="mt-3 flex items-center justify-between border-t border-border pt-3">
                    <div>
                      <p className="text-xs font-medium">Automated trading</p>
                      <p className="text-xs text-muted-foreground">
                        Off by default. Automations never place real orders through this connection
                        until you turn this on.
                      </p>
                    </div>
                    <Switch
                      checked={c.auto_trading_enabled}
                      onCheckedChange={() => toggleAutoTrading(c)}
                    />
                  </div>

                  {expanded === c.id && <MotilalAccountPanel connectionId={c.id} />}
                  {expanded === c.id && <ReconciliationPanel connectionId={c.id} />}
                </div>
              </Section>
            ))}
          </div>
        ) : (
          <Section title="Your connections">
            <Empty
              title="No connections yet"
              body="Connect a broker above to enable live automations."
            />
          </Section>
        )}
      </PageBody>

      <Dialog open={betaDialogOpen} onOpenChange={setBetaDialogOpen}>
        <DialogContent className="sm:max-w-sm">
          <DialogHeader>
            <div className="mb-1 grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
              <FlaskConical className="h-5 w-5" />
            </div>
            <DialogTitle>FlowTrade is in beta testing</DialogTitle>
            <DialogDescription>
              Broker connections and live trading aren't open yet while beta testing is underway --
              both are coming soon. Paper trading is fully available in the meantime, on the same
              engine live trading will use.
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button onClick={() => setBetaDialogOpen(false)}>Got it</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {confirmDisconnect && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-6">
            <h2 className="text-lg font-medium">Disconnect {displayNameFor(confirmDisconnect)}?</h2>
            <p className="mt-2 text-sm text-muted-foreground">
              Any automation with automated trading enabled through this connection stops being able
              to place real orders. Existing positions at the broker are untouched -- this only
              removes FlowTrade's access.
            </p>
            <div className="mt-5 flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setConfirmDisconnect(null)}>
                Cancel
              </Button>
              <Button
                size="sm"
                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                onClick={() => disconnect(confirmDisconnect.id)}
              >
                Disconnect
              </Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

// MotilalConnectForm is Model B (opt-in, advanced): it collects Motilal
// Oswal's per-user login in-app -- userid, password, 2FA (DOB), and a TOTP
// secret for unattended daily re-auth (MO's token expires every day at
// 6 AM). None of this goes into an env var; it's sent once to POST
// /api/brokers and stored encrypted
// server-side (see models.BrokerCredential).
function MotilalConnectForm({
  connecting,
  onSubmit,
  onCancel,
}: {
  connecting: boolean;
  onSubmit: (login: MotilalOswalLogin) => void;
  onCancel: () => void;
}) {
  const [externalUserId, setExternalUserId] = useState("");
  const [password, setPassword] = useState("");
  const [dob, setDob] = useState("");
  const [totpSecret, setTotpSecret] = useState("");

  const canSubmit = externalUserId && password && dob && totpSecret && !connecting;

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        if (!canSubmit) return;
        onSubmit({ externalUserId, password, dob, totpSecret });
      }}
      className="space-y-3 rounded-lg border border-border bg-surface p-4"
    >
      <p className="text-sm font-medium">Connect with your password (advanced)</p>
      <p className="text-xs text-muted-foreground">
        Sent once to log in, then stored encrypted so re-auth after the daily 6 AM token expiry
        happens automatically -- no reconnect prompt. Most people should use the default hosted
        login instead: it never sends your password to FlowTrade.
      </p>
      <div className="grid gap-3 sm:grid-cols-2">
        <div>
          <label className="text-xs text-muted-foreground">User ID / client code</label>
          <Input
            value={externalUserId}
            onChange={(e) => setExternalUserId(e.target.value)}
            className="mt-1"
            autoComplete="off"
          />
        </div>
        <div>
          <label className="text-xs text-muted-foreground">Password</label>
          <Input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            className="mt-1"
            autoComplete="off"
          />
        </div>
        <div>
          <label className="text-xs text-muted-foreground">Date of birth (2FA, dd/mm/yyyy)</label>
          <Input
            value={dob}
            onChange={(e) => setDob(e.target.value)}
            placeholder="01/01/1990"
            className="mt-1"
            autoComplete="off"
          />
        </div>
        <div>
          <label className="text-xs text-muted-foreground">TOTP secret (authenticator app)</label>
          <Input
            value={totpSecret}
            onChange={(e) => setTotpSecret(e.target.value)}
            className="mt-1 font-mono"
            autoComplete="off"
          />
        </div>
      </div>
      <div className="flex gap-2 pt-1">
        <Button type="submit" size="sm" disabled={!canSubmit}>
          {connecting ? "Connecting…" : "Connect"}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onCancel} disabled={connecting}>
          Cancel
        </Button>
      </div>
    </form>
  );
}

function MotilalAccountPanel({ connectionId }: { connectionId: string }) {
  const { data, isLoading } = useQuery({
    queryKey: ["brokers", "account", connectionId],
    queryFn: () => brokersApi.account(connectionId),
  });

  if (isLoading) {
    return (
      <p className="mt-3 border-t border-border pt-3 text-xs text-muted-foreground">Loading…</p>
    );
  }
  if (!data) return null;

  if (!data.trading_configured) {
    return (
      <div className="mt-3 rounded-md border border-dashed border-border p-3 text-xs text-muted-foreground">
        {data.message ??
          "Trading credentials aren't configured for this broker yet -- positions, holdings, and balance will appear here once they are."}
      </div>
    );
  }

  return (
    <div className="mt-3 space-y-3 border-t border-border pt-3">
      {data.balance && (
        <div className="grid grid-cols-3 gap-2 text-xs">
          <div>
            <p className="text-muted-foreground">Available cash</p>
            <p className="num font-medium">{price(data.balance.available_cash)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">Margin used</p>
            <p className="num font-medium">{price(data.balance.margin_used)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">Total</p>
            <p className="num font-medium">{price(data.balance.total)}</p>
          </div>
        </div>
      )}

      <div>
        <p className="mb-1 text-xs font-medium text-muted-foreground">Positions</p>
        {data.positions.length === 0 ? (
          <p className="text-xs text-muted-foreground">No open positions.</p>
        ) : (
          <ul className="space-y-1 text-xs">
            {data.positions.map((p) => (
              <li key={p.symbol} className="flex justify-between">
                <span>
                  {p.symbol} · {p.product}
                </span>
                <span className="num">
                  {p.qty} @ {price(p.avg_price)} (LTP {price(p.ltp)})
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>

      <div>
        <p className="mb-1 text-xs font-medium text-muted-foreground">Holdings</p>
        {data.holdings.length === 0 ? (
          <p className="text-xs text-muted-foreground">No holdings.</p>
        ) : (
          <ul className="space-y-1 text-xs">
            {data.holdings.map((h) => (
              <li key={h.symbol} className="flex justify-between">
                <span>{h.symbol}</span>
                <span className="num">
                  {h.qty} @ {price(h.avg_price)} (LTP {price(h.ltp)})
                </span>
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  );
}

// ReconciliationPanel cross-checks this app's local record of this
// connection's real orders against what the broker itself reports (see
// backend internal/reconcile) -- catches an order whose status went stale
// after placement, or a position the broker shows that this app never
// placed an order for.
function ReconciliationPanel({ connectionId }: { connectionId: string }) {
  const qc = useQueryClient();
  const [running, setRunning] = useState(false);

  const { data: history } = useQuery({
    queryKey: ["reconciliation", connectionId],
    queryFn: () => brokersApi.reconciliationHistory(connectionId),
  });

  async function runNow() {
    setRunning(true);
    try {
      await brokersApi.reconcileNow(connectionId);
      qc.invalidateQueries({ queryKey: ["reconciliation", connectionId] });
      toast.success("Reconciliation run complete");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Reconciliation failed");
    } finally {
      setRunning(false);
    }
  }

  const latest = history?.[0];

  return (
    <div className="mt-3 border-t border-border pt-3">
      <div className="flex items-center justify-between">
        <p className="text-xs font-medium text-muted-foreground">
          Reconciliation
          <span className="ml-1 font-normal">-- automatic every 30 min, or run it now</span>
        </p>
        <Button size="sm" variant="outline" onClick={runNow} disabled={running}>
          <RefreshCw className={`mr-1.5 h-3.5 w-3.5 ${running ? "animate-spin" : ""}`} />
          {running ? "Running…" : "Run now"}
        </Button>
      </div>

      {!history || history.length === 0 ? (
        <p className="mt-2 text-xs text-muted-foreground">No reconciliation runs yet.</p>
      ) : (
        <div className="mt-2 space-y-2">
          <p className="text-xs">
            Last run {relTime(latest!.ran_at)} ·{" "}
            <span
              className={
                latest!.status === "ok"
                  ? "text-success"
                  : latest!.status === "error"
                    ? "text-destructive"
                    : "text-warning"
              }
            >
              {latest!.status === "ok"
                ? "no discrepancies"
                : latest!.status === "error"
                  ? `error -- ${latest!.error_message}`
                  : `${(latest!.discrepancies as ReconciliationDiscrepancy[]).length} discrepancy(ies)`}
            </span>{" "}
            · {latest!.orders_checked} order(s) checked, {latest!.orders_updated} updated
          </p>
          {Array.isArray(latest!.discrepancies) && latest!.discrepancies.length > 0 && (
            <ul className="space-y-1 rounded-md border border-warning/30 bg-warning/5 p-2 text-xs">
              {latest!.discrepancies.map((d, i) => (
                <li key={i}>
                  <span className="font-medium">{d.symbol}</span> · {d.type.replace(/_/g, " ")} --{" "}
                  {d.detail}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}
