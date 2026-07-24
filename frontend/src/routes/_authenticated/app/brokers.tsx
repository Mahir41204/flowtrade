import { createFileRoute } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { brokersApi, motilalApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { BrokerConnection } from "@/lib/api/types";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import { SIMULATED_BROKERS, brokerFor, type BrokerKind } from "@/lib/providers/broker/simulated";
import { relTime } from "@/lib/format";
import { CheckCircle2, XCircle, Plug, Trash2, LineChart, Search } from "lucide-react";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/brokers")({
  component: Brokers,
});

const MOTILAL_OSWAL_NAME = "Motilal Oswal";

function Brokers() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [connecting, setConnecting] = useState<string | null>(null);
  const [expanded, setExpanded] = useState<string | null>(null);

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

  // Motilal Oswal has a real adapter (see backend/internal/broker/motilaloswal),
  // so unlike the simulated brokers above, this calls the backend directly --
  // no client-side fake handshake. A failure here is a real login failure
  // (bad/missing app key, unset base URL), not a coin flip.
  async function connectMotilalOswal() {
    if (!user) return;
    setConnecting("motilal_oswal");
    try {
      await brokersApi.connect("motilal_oswal", MOTILAL_OSWAL_NAME);
      qc.invalidateQueries();
      toast.success(`${MOTILAL_OSWAL_NAME} connected`);
    } catch (err) {
      qc.invalidateQueries(); // still record the failed attempt's error state
      toast.error(err instanceof ApiError ? err.message : "Connection failed");
    } finally {
      setConnecting(null);
    }
  }

  async function disconnect(id: string) {
    await brokersApi.disconnect(id);
    qc.invalidateQueries();
    toast.success("Disconnected");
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
  const otherConnections = (connections ?? []).filter((c) => c.broker !== "motilal_oswal");

  return (
    <>
      <PageHeader
        title="Broker connections"
        subtitle="Motilal Oswal is a real integration; Zerodha, Groww, Upstox, Angel One and Dhan are simulated connectors."
      />
      <PageBody>
        <Section
          title="Motilal Oswal"
          subtitle="Live market data via MO's OpenAPI. Trading requires Interactive API credentials (see backend/.env)."
        >
          <div className="p-5">
            {motilalConnections.length === 0 ? (
              <div className="flex items-center justify-between rounded-lg border border-border bg-surface p-4">
                <div className="flex items-center gap-3">
                  <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                    <Plug className="h-4 w-4" />
                  </div>
                  <div>
                    <p className="text-sm font-medium">{MOTILAL_OSWAL_NAME}</p>
                    <p className="text-xs text-muted-foreground">Not connected</p>
                  </div>
                </div>
                <Button
                  size="sm"
                  onClick={connectMotilalOswal}
                  disabled={connecting === "motilal_oswal"}
                >
                  {connecting === "motilal_oswal" ? "Connecting…" : "Connect"}
                </Button>
              </div>
            ) : (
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

                    {c.status === "connected" && <MotilalQuoteLookup />}
                    {expanded === c.id && <MotilalAccountPanel connectionId={c.id} />}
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

// MotilalQuoteLookup surfaces MO's own market data (independent of trading
// credentials -- see MOTILAL_APP_KEY/SECRET vs. the Interactive keys) so a
// connected user can pull a real quote for a symbol and analyse it, per the
// "let the user analyse the stocks" ask -- this is the one place in the app
// that reads MO's feed directly rather than the TwelveData/synthetic one
// (see /api/market/* for that).
function MotilalQuoteLookup() {
  const [symbol, setSymbol] = useState("RELIANCE");
  const [submitted, setSubmitted] = useState("");

  const { data, isFetching, error } = useQuery({
    queryKey: ["motilal", "quote", submitted],
    queryFn: () => motilalApi.quotes([submitted]),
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
