import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { brokersApi, motilalApi, type MotilalOswalLogin } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { BrokerConnection, ReconciliationDiscrepancy } from "@/lib/api/types";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { SIMULATED_BROKERS, brokerFor, type BrokerKind } from "@/lib/providers/broker/simulated";
import { relTime } from "@/lib/format";
import { CheckCircle2, XCircle, Plug, Trash2, LineChart, Search, RefreshCw } from "lucide-react";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/brokers")({
  component: Brokers,
});

const MOTILAL_OSWAL_NAME = "Motilal Oswal";
const UPSTOX_NAME = "Upstox";

function Brokers() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [connecting, setConnecting] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);
  const [showMotilalForm, setShowMotilalForm] = useState(false);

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
      toast.error(err instanceof ApiError ? err.message : "Connection failed");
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
      toast.error(err instanceof ApiError ? err.message : "Couldn't start Motilal Oswal login");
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
      toast.error(err instanceof ApiError ? err.message : "Couldn't start Upstox login");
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
      qc.invalidateQueries(); // still record the failed attempt's error state
      toast.error(err instanceof ApiError ? err.message : "Connection failed");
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

  const connectedKinds = new Set<string>((connections ?? []).map((c) => c.broker));
  const motilalConnections = (connections ?? []).filter((c) => c.broker === "motilal_oswal");
  const upstoxConnections = (connections ?? []).filter((c) => c.broker === "upstox");
  const otherConnections = (connections ?? []).filter(
    (c) => c.broker !== "motilal_oswal" && c.broker !== "upstox",
  );
  // Gate the connect option on a *healthy* connection, not merely on a row
  // existing: a failed attempt is recorded as a status:"error" connection
  // (see handlers.finalizeBrokerConnect), and keying off length alone would
  // leave a failed connect with no way to retry short of deleting the row
  // first. Hosted-login sessions also lapse daily (Upstox: unconfirmed exact
  // time -- see upstox.next330AMIST's doc comment; Motilal Oswal: 6 AM),
  // which surfaces here as the same "reconnect" affordance for both.
  const hasHealthyMotilal = motilalConnections.some((c) => c.status === "connected");
  const hasHealthyUpstox = upstoxConnections.some((c) => c.status === "connected");

  return (
    <>
      <PageHeader
        title="Broker connections"
        subtitle="Motilal Oswal and Upstox are real integrations; Zerodha, Groww, Angel One and Dhan are simulated connectors."
      />
      <PageBody>
        <Section
          title="Motilal Oswal"
          subtitle="Real market data and trading via MO's OpenAPI -- connect with your own MO login below."
        >
          <div className="space-y-3 p-5">
            {!hasHealthyMotilal &&
              (!showMotilalForm ? (
                <div className="space-y-2">
                  <div className="flex items-center justify-between rounded-lg border border-border bg-surface p-4">
                    <div className="flex items-center gap-3">
                      <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                        <Plug className="h-4 w-4" />
                      </div>
                      <div>
                        <p className="text-sm font-medium">{MOTILAL_OSWAL_NAME}</p>
                        <p className="text-xs text-muted-foreground">
                          Not connected -- you'll log in on Motilal Oswal's own page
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
                        : motilalConnections.length > 0
                          ? "Try again"
                          : "Connect"}
                    </Button>
                  </div>
                  <button
                    type="button"
                    onClick={() => setShowMotilalForm(true)}
                    className="px-1 text-xs text-muted-foreground underline underline-offset-2 hover:text-foreground"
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
            {motilalConnections.length > 0 && (
              <div className="space-y-3">
                {motilalConnections.map((c) => (
                  <div key={c.id} className="rounded-lg border border-border bg-surface p-4">
                    <div className="flex items-center justify-between gap-4">
                      <div className="flex items-center gap-3">
                        {c.status === "connected" ? (
                          <CheckCircle2 className="h-5 w-5 text-success" />
                        ) : (
                          <XCircle className="h-5 w-5 text-destructive" />
                        )}
                        <div>
                          <p className="text-sm font-medium">
                            {c.account_label || MOTILAL_OSWAL_NAME}
                          </p>
                          <p className="text-xs text-muted-foreground">
                            {c.status === "connected"
                              ? `Connected ${relTime(c.connected_at)}`
                              : c.last_error || "Connection failed"}
                            {c.status === "connected" &&
                              (c.auth_mode === "hosted"
                                ? " · reconnect each morning after 6 AM"
                                : c.auth_mode === "direct"
                                  ? " · auto-refreshes daily"
                                  : "")}
                          </p>
                        </div>
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => setExpanded(expanded === c.id ? null : c.id)}
                        >
                          <LineChart className="mr-1.5 h-3.5 w-3.5" />
                          {expanded === c.id ? "Hide account" : "View account"}
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => disconnect(c.id)}>
                          <Trash2 className="h-4 w-4 text-destructive" />
                        </Button>
                      </div>
                    </div>

                    <div className="mt-3 flex items-center justify-between border-t border-border pt-3">
                      <div>
                        <p className="text-xs font-medium">Automated trading</p>
                        <p className="text-xs text-muted-foreground">
                          Off by default. Automations never place real orders through this
                          connection until you turn this on.
                        </p>
                      </div>
                      <Switch
                        checked={c.auto_trading_enabled}
                        onCheckedChange={() => toggleAutoTrading(c)}
                      />
                    </div>

                    {c.status === "connected" && <MotilalQuoteLookup connectionId={c.id} />}
                    {expanded === c.id && <MotilalAccountPanel connectionId={c.id} />}
                    {expanded === c.id && <ReconciliationPanel connectionId={c.id} />}
                  </div>
                ))}
              </div>
            )}
          </div>
        </Section>

        <Section
          title="Upstox"
          subtitle="Real market data and trading via Upstox's API -- hosted login only, connect with your own Upstox account below."
        >
          <div className="space-y-3 p-5">
            {!hasHealthyUpstox && (
              <div className="flex items-center justify-between rounded-lg border border-border bg-surface p-4">
                <div className="flex items-center gap-3">
                  <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                    <Plug className="h-4 w-4" />
                  </div>
                  <div>
                    <p className="text-sm font-medium">{UPSTOX_NAME}</p>
                    <p className="text-xs text-muted-foreground">
                      Not connected -- you'll log in on Upstox's own page
                    </p>
                  </div>
                </div>
                <Button size="sm" onClick={connectUpstoxHosted} disabled={connecting === "upstox"}>
                  {connecting === "upstox"
                    ? "Redirecting…"
                    : upstoxConnections.length > 0
                      ? "Try again"
                      : "Connect"}
                </Button>
              </div>
            )}
            {upstoxConnections.length > 0 && (
              <div className="space-y-3">
                {upstoxConnections.map((c) => (
                  <div key={c.id} className="rounded-lg border border-border bg-surface p-4">
                    <div className="flex items-center justify-between gap-4">
                      <div className="flex items-center gap-3">
                        {c.status === "connected" ? (
                          <CheckCircle2 className="h-5 w-5 text-success" />
                        ) : (
                          <XCircle className="h-5 w-5 text-destructive" />
                        )}
                        <div>
                          <p className="text-sm font-medium">{c.account_label || UPSTOX_NAME}</p>
                          <p className="text-xs text-muted-foreground">
                            {c.status === "connected"
                              ? `Connected ${relTime(c.connected_at)}`
                              : c.last_error || "Connection failed"}
                            {c.status === "connected" && " · reconnect daily once the session lapses"}
                          </p>
                        </div>
                      </div>
                      <div className="flex items-center gap-2">
                        <Button
                          size="sm"
                          variant="outline"
                          onClick={() => setExpanded(expanded === c.id ? null : c.id)}
                        >
                          <LineChart className="mr-1.5 h-3.5 w-3.5" />
                          {expanded === c.id ? "Hide account" : "View account"}
                        </Button>
                        <Button size="sm" variant="ghost" onClick={() => disconnect(c.id)}>
                          <Trash2 className="h-4 w-4 text-destructive" />
                        </Button>
                      </div>
                    </div>

                    <div className="mt-3 flex items-center justify-between border-t border-border pt-3">
                      <div>
                        <p className="text-xs font-medium">Automated trading</p>
                        <p className="text-xs text-muted-foreground">
                          Off by default. Automations never place real orders through this
                          connection until you turn this on.
                        </p>
                      </div>
                      <Switch
                        checked={c.auto_trading_enabled}
                        onCheckedChange={() => toggleAutoTrading(c)}
                      />
                    </div>

                    {/* Both broker-agnostic despite the "Motilal" name --
                        see backend/internal/api/handlers/broker.go's
                        GetAccount and internal/reconcile, both keyed off
                        this connection's own Broker field. */}
                    {expanded === c.id && <MotilalAccountPanel connectionId={c.id} />}
                    {expanded === c.id && <ReconciliationPanel connectionId={c.id} />}
                  </div>
                ))}
              </div>
            )}
          </div>
        </Section>

        <Section title="Simulated brokers">
          <div className="grid gap-3 p-5 md:grid-cols-2 lg:grid-cols-3">
            {Object.entries(SIMULATED_BROKERS).map(([kind, name]) => {
              const connected = connectedKinds.has(kind);
              return (
                <div
                  key={kind}
                  className="flex items-center justify-between rounded-lg border border-border bg-surface p-4"
                >
                  <div className="flex items-center gap-3">
                    <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                      <Plug className="h-4 w-4" />
                    </div>
                    <div>
                      <p className="text-sm font-medium">{name}</p>
                      <p className="text-xs text-muted-foreground">
                        {connected ? "Connected" : "Not connected"}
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

        <Section title="Your connections">
          {otherConnections.length > 0 ? (
            <div className="divide-y divide-border">
              {otherConnections.map((c) => (
                <div key={c.id} className="flex items-center justify-between p-5">
                  <div className="flex items-center gap-3">
                    <CheckCircle2 className="h-5 w-5 text-success" />
                    <div>
                      <p className="text-sm font-medium">
                        {c.account_label || SIMULATED_BROKERS[c.broker as BrokerKind]}
                      </p>
                      <p className="text-xs text-muted-foreground">
                        {SIMULATED_BROKERS[c.broker as BrokerKind]} · {c.permissions.join(", ")} ·
                        connected {relTime(c.connected_at)}
                      </p>
                    </div>
                  </div>
                  <Button size="sm" variant="ghost" onClick={() => disconnect(c.id)}>
                    <Trash2 className="h-4 w-4 text-destructive" />
                  </Button>
                </div>
              ))}
            </div>
          ) : (
            <Empty
              title="No simulated connections yet"
              body="Connect a broker above to enable live-sim automations."
            />
          )}
        </Section>
      </PageBody>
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

// MotilalQuoteLookup surfaces MO's own market data (independent of trading
// credentials -- see MOTILAL_APP_KEY/SECRET vs. the Interactive keys) so a
// connected user can pull a real quote for a symbol and analyse it, per the
// "let the user analyse the stocks" ask -- this is the one place in the app
// that reads MO's feed directly rather than the TwelveData/synthetic one
// (see /api/market/* for that).
function MotilalQuoteLookup({ connectionId }: { connectionId: string }) {
  const [symbol, setSymbol] = useState("RELIANCE");
  const [submitted, setSubmitted] = useState("");

  const { data, isFetching, error } = useQuery({
    queryKey: ["motilal", "quote", connectionId, submitted],
    queryFn: () => motilalApi.quotes(connectionId, [submitted]),
    enabled: submitted.length > 0,
  });
  const quote = data?.[submitted.toUpperCase()];

  return (
    <div className="mt-3 border-t border-border pt-3">
      <p className="mb-2 text-xs font-medium text-muted-foreground">
        Look up a live quote (Motilal Oswal market data)
      </p>
      <div className="flex gap-2">
        <div className="relative flex-1">
          <Search className="absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-muted-foreground" />
          <Input
            value={symbol}
            onChange={(e) => setSymbol(e.target.value.toUpperCase())}
            placeholder="RELIANCE, TCS…"
            className="h-8 pl-8 text-xs"
          />
        </div>
        <Button size="sm" variant="outline" onClick={() => setSubmitted(symbol)}>
          Fetch
        </Button>
      </div>
      {isFetching && <p className="mt-2 text-xs text-muted-foreground">Fetching…</p>}
      {error && (
        <p className="mt-2 text-xs text-destructive">
          {error instanceof ApiError ? error.message : "Failed to fetch quote"}
        </p>
      )}
      {!isFetching && submitted && !error && !quote && (
        <p className="mt-2 text-xs text-muted-foreground">No quote returned for {submitted}.</p>
      )}
      {quote && (
        <div className="mt-2 grid grid-cols-4 gap-2 text-xs">
          <div>
            <p className="text-muted-foreground">LTP</p>
            <p className="num font-medium">₹{quote.price.toFixed(2)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">Open</p>
            <p className="num font-medium">₹{quote.open.toFixed(2)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">High / Low</p>
            <p className="num font-medium">
              ₹{quote.high.toFixed(2)} / ₹{quote.low.toFixed(2)}
            </p>
          </div>
          <div>
            <p className="text-muted-foreground">Prev close</p>
            <p className="num font-medium">₹{quote.previous_close.toFixed(2)}</p>
          </div>
        </div>
      )}
    </div>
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
            <p className="num font-medium">₹{data.balance.available_cash.toFixed(2)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">Margin used</p>
            <p className="num font-medium">₹{data.balance.margin_used.toFixed(2)}</p>
          </div>
          <div>
            <p className="text-muted-foreground">Total</p>
            <p className="num font-medium">₹{data.balance.total.toFixed(2)}</p>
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
                  {p.qty} @ ₹{p.avg_price.toFixed(2)} (LTP ₹{p.ltp.toFixed(2)})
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
                  {h.qty} @ ₹{h.avg_price.toFixed(2)} (LTP ₹{h.ltp.toFixed(2)})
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
          <span className="ml-1 font-normal">
            -- automatic every 30 min, or run it now
          </span>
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
