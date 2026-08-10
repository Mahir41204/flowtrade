import { createFileRoute, Link } from "@tanstack/react-router";
import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { automationsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { Automation, AutomationHeldPosition, AutomationPnL } from "@/lib/api/types";
import { useAuthUser } from "@/lib/use-auth";
import { useMarketOpen } from "@/lib/use-market-status";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import {
  AlertTriangle,
  Bot,
  Coins,
  Pause,
  Play,
  ShieldAlert,
  Square,
  Trash2,
  Wallet,
} from "lucide-react";
import { inr, pct, relTime, dateTime } from "@/lib/format";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/automations")({
  component: Automations,
});

const STATUS_STYLES: Record<string, string> = {
  running: "bg-success/10 text-success",
  suspended: "bg-destructive/10 text-destructive",
  paused: "bg-warning/10 text-warning",
  stopped: "bg-muted text-muted-foreground",
};

function Automations() {
  const { user } = useAuthUser();
  const { isOpen: marketOpen } = useMarketOpen();
  const qc = useQueryClient();
  const [busyId, setBusyId] = useState<string | null>(null);
  const [capitalEdit, setCapitalEdit] = useState<Record<string, number>>({});
  const [confirmStop, setConfirmStop] = useState<Automation | null>(null);
  const [realizeTarget, setRealizeTarget] = useState<{
    automation: Automation;
    position: AutomationHeldPosition;
  } | null>(null);
  const [realizeQty, setRealizeQty] = useState(0);
  const [realizing, setRealizing] = useState(false);

  const { data: automations } = useQuery({
    queryKey: ["all-automations", user?.id],
    queryFn: () => automationsApi.list(),
    enabled: !!user,
  });
  // Realized + unrealized P&L per automation, refreshed on its own interval
  // since it marks open positions to the live price -- see
  // handlers.AutomationHandler.GetPnL.
  const { data: pnlList } = useQuery({
    queryKey: ["automations-pnl", user?.id],
    queryFn: () => automationsApi.pnl(),
    enabled: !!user,
    refetchInterval: marketOpen ? 30_000 : false,
  });
  const pnlByAutomation = new Map<string, AutomationPnL>(
    (pnlList ?? []).map((p) => [p.automation_id, p]),
  );

  function openRealize(a: Automation, position: AutomationHeldPosition) {
    setRealizeTarget({ automation: a, position });
    setRealizeQty(position.qty);
  }

  async function confirmRealize() {
    if (!realizeTarget) return;
    const { automation, position } = realizeTarget;
    setRealizing(true);
    try {
      const result = await automationsApi.realize(automation.id, {
        symbol: position.symbol,
        qty: realizeQty,
      });
      qc.invalidateQueries();
      toast.success(
        `Realized ${inr(result.realized_pnl, { sign: true })} from ${position.symbol} — moved to wallet cash`,
      );
      setRealizeTarget(null);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to realize profit");
    } finally {
      setRealizing(false);
    }
  }

  async function updateStatus(
    a: Automation,
    status: "running" | "paused" | "stopped",
    closePositions = false,
  ) {
    setBusyId(a.id);
    try {
      const result = await automationsApi.updateStatus(a.id, status, closePositions);
      qc.invalidateQueries();
      if (result.close_error) {
        // 207: the status changed but the liquidation didn't. Say so, rather
        // than reporting a clean stop that actually left positions open.
        toast.warning(result.close_error, { duration: 12_000 });
      } else if (result.positions_closed > 0) {
        toast.success(`Automation stopped · ${result.positions_closed} position(s) closed`);
      } else {
        toast.success(`Automation ${status}`);
      }
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update automation");
    } finally {
      setBusyId(null);
      setConfirmStop(null);
    }
  }

  async function saveCapital(a: Automation) {
    const next = capitalEdit[a.id];
    // next === undefined: no edit made yet, nothing to do. But next === 0
    // (e.g. the user cleared the field before retyping) must NOT take the
    // same silent early-return -- `!next` used to treat 0 as "nothing
    // entered" and return with zero feedback, even though the button was
    // enabled and looked clickable. 0 is a real, invalid value; say so.
    if (next === undefined || next === a.capital) return;
    if (next <= 0) {
      toast.error("Capital must be greater than zero.");
      return;
    }
    setBusyId(a.id);
    try {
      await automationsApi.updateCapital(a.id, next);
      setCapitalEdit((prev) => {
        const copy = { ...prev };
        delete copy[a.id];
        return copy;
      });
      qc.invalidateQueries();
      toast.success(`Capital updated to ${inr(next)}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update capital");
    } finally {
      setBusyId(null);
    }
  }

  async function remove(a: Automation) {
    setBusyId(a.id);
    try {
      await automationsApi.remove(a.id);
      qc.invalidateQueries();
      toast.success("Automation deleted — its orders and trades are kept");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to delete automation");
    } finally {
      setBusyId(null);
    }
  }

  return (
    <>
      <PageHeader
        title="Automations"
        subtitle="Everything the engine is running — or has run — for you."
        actions={
          <Link to="/app/marketplace">
            <Button size="sm" className="gradient-primary text-primary-foreground">
              Deploy new
            </Button>
          </Link>
        }
      />
      <PageBody>
        <Section title="All automations">
          {automations && automations.length > 0 ? (
            <div className="divide-y divide-border">
              {automations.map((a) => {
                const busy = busyId === a.id;
                const draftCapital = capitalEdit[a.id] ?? a.capital;
                return (
                  <div key={a.id} className="space-y-3 p-5">
                    <div className="flex flex-col gap-3 md:flex-row md:items-center md:justify-between">
                      <div className="flex items-center gap-3">
                        <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                          <Bot className="h-5 w-5" />
                        </div>
                        <div>
                          <p className="text-sm font-medium">{a.strategies?.name}</p>
                          <p className="text-xs text-muted-foreground">
                            {a.strategies?.category} ·{" "}
                            {a.mode === "paper" ? "Paper" : "Live"}{" "}
                            · {inr(Number(a.capital))} · started {relTime(a.started_at)}
                            {a.timeframe && a.timeframe !== "1day" && (
                              <>
                                {" "}
                                ·{" "}
                                {a.timeframe === "custom"
                                  ? `every ${a.custom_timeframe_days}d chart`
                                  : `${a.timeframe} chart`}
                              </>
                            )}
                          </p>
                          {a.symbols.length > 0 && (
                            <p
                              className="text-xs text-muted-foreground"
                              title={a.symbols.join(", ")}
                            >
                              Own stock list ({a.symbols.length}):{" "}
                              {a.symbols.slice(0, 6).join(", ")}
                              {a.symbols.length > 6 ? ` +${a.symbols.length - 6} more` : ""}
                            </p>
                          )}
                          {a.last_tick_at && (
                            <p className="num text-xs text-muted-foreground">
                              Last evaluated {dateTime(a.last_tick_at)}
                            </p>
                          )}
                        </div>
                      </div>
                      <div className="flex flex-wrap items-center gap-2">
                        <span
                          className={`num rounded-full px-2 py-1 text-[10px] uppercase tracking-widest ${
                            STATUS_STYLES[a.status] ?? STATUS_STYLES.stopped
                          }`}
                        >
                          {a.status}
                        </span>
                        {/* "suspended" is set by the Risk Engine on a drawdown
                            breach. It used to render as an unexplained grey
                            badge with no way back: the only control offered was
                            Stop, so an automation the engine had paused to
                            protect the user could never be resumed from here. */}
                        {(a.status === "running" || a.status === "suspended") && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => updateStatus(a, "paused")}
                          >
                            <Pause className="mr-1 h-3.5 w-3.5" />
                            Pause
                          </Button>
                        )}
                        {(a.status === "paused" || a.status === "suspended") && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => updateStatus(a, "running")}
                          >
                            <Play className="mr-1 h-3.5 w-3.5" />
                            {a.status === "suspended" ? "Review & resume" : "Resume"}
                          </Button>
                        )}
                        {a.status !== "stopped" && (
                          <Button
                            size="sm"
                            variant="outline"
                            disabled={busy}
                            onClick={() => setConfirmStop(a)}
                          >
                            <Square className="mr-1 h-3.5 w-3.5" />
                            Stop
                          </Button>
                        )}
                        {a.status === "stopped" && (
                          <Button
                            size="sm"
                            variant="outline"
                            className="text-destructive hover:text-destructive"
                            disabled={busy}
                            onClick={() => remove(a)}
                          >
                            <Trash2 className="mr-1 h-3.5 w-3.5" />
                            Delete
                          </Button>
                        )}
                      </div>
                    </div>

                    {/* The Risk Engine stopped this on its own. Say why, and
                        say what it can still do. */}
                    {a.status === "suspended" && (
                      <div className="flex items-start gap-2 rounded-md border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
                        <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />
                        <div>
                          <p className="font-medium">Suspended by the Risk Engine</p>
                          <p className="mt-0.5">
                            {a.suspended_reason ||
                              "This automation breached its drawdown limit and stopped opening new positions."}
                          </p>
                          <p className="mt-1 opacity-80">
                            It is still being evaluated and can still exit positions — only new
                            entries are blocked. Review the drawdown before resuming.
                          </p>
                        </div>
                      </div>
                    )}

                    {/* Entries paused while exits keep running -- without this
                        the automation just looks inexplicably idle. */}
                    {a.entries_halted_at && a.status !== "suspended" && (
                      <p className="flex items-start gap-1.5 rounded-md bg-warning/10 px-2 py-1.5 text-xs text-warning">
                        <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                        <span>
                          <span className="font-medium">New trades paused:</span>{" "}
                          {a.entries_halted_reason}
                        </span>
                      </p>
                    )}

                    {/* Realized vs unrealized: what this strategy has already
                        locked in versus what it's still sitting on. Neither
                        figure alone answers "is this working" -- a big
                        unrealized gain can evaporate before it's ever sold. */}
                    {(() => {
                      const p = pnlByAutomation.get(a.id);
                      if (!p) return null;
                      return (
                        <div className="border-t border-border pt-3">
                          <div className="grid grid-cols-3 gap-3 text-center sm:grid-cols-3">
                            <div>
                              <p className="text-[10px] uppercase text-muted-foreground">
                                Realized
                              </p>
                              <p
                                key={p.realized_pnl}
                                className={`value-flash -mx-1 num px-1 text-sm font-medium ${p.realized_pnl >= 0 ? "text-success" : "text-destructive"}`}
                              >
                                {inr(p.realized_pnl, { sign: true })}
                              </p>
                            </div>
                            <div>
                              <p className="text-[10px] uppercase text-muted-foreground">
                                Unrealized
                              </p>
                              <p
                                key={p.unrealized_pnl}
                                className={`value-flash -mx-1 num px-1 text-sm font-medium ${p.unrealized_pnl >= 0 ? "text-success" : "text-destructive"}`}
                              >
                                {inr(p.unrealized_pnl, { sign: true })}
                              </p>
                            </div>
                            <div>
                              <p className="text-[10px] uppercase text-muted-foreground">
                                Total P/L
                              </p>
                              <p
                                key={p.total_pnl}
                                className={`value-flash -mx-1 num px-1 text-sm font-medium ${p.total_pnl >= 0 ? "text-success" : "text-destructive"}`}
                              >
                                {inr(p.total_pnl, { sign: true })}
                              </p>
                            </div>
                          </div>

                          {p.positions.length > 0 && (
                            <div className="mt-3 space-y-1.5">
                              {p.positions.map((pos) => {
                                const gainPct =
                                  pos.avg_buy_price > 0
                                    ? ((pos.current_price - pos.avg_buy_price) /
                                        pos.avg_buy_price) *
                                      100
                                    : 0;
                                return (
                                  <div
                                    key={pos.symbol}
                                    className="flex flex-wrap items-center justify-between gap-2 rounded-md bg-surface-2 px-3 py-2 text-xs"
                                  >
                                    <div>
                                      <span className="font-medium">{pos.symbol}</span>{" "}
                                      <span className="num text-muted-foreground">
                                        {pos.qty} @ {inr(pos.avg_buy_price)}
                                      </span>
                                    </div>
                                    <div className="flex items-center gap-3">
                                      <span
                                        className={`num ${pos.unrealized_pnl >= 0 ? "text-success" : "text-destructive"}`}
                                      >
                                        {inr(pos.unrealized_pnl, { sign: true })} ({pct(gainPct, 1)}
                                        )
                                      </span>
                                      {a.mode !== "live" && (
                                        <Button
                                          size="sm"
                                          variant="outline"
                                          className="h-7 px-2 text-xs"
                                          onClick={() => openRealize(a, pos)}
                                        >
                                          <Coins className="mr-1 h-3 w-3" />
                                          Realize
                                        </Button>
                                      )}
                                    </div>
                                  </div>
                                );
                              })}
                            </div>
                          )}
                        </div>
                      );
                    })()}

                    {a.status !== "stopped" && (
                      <div className="flex flex-wrap items-end gap-2 border-t border-border pt-3">
                        <div>
                          <label className="text-xs text-muted-foreground">Allocated capital</label>
                          <Input
                            type="number"
                            step="1000"
                            min={0}
                            value={draftCapital}
                            onChange={(e) =>
                              setCapitalEdit((prev) => ({
                                ...prev,
                                [a.id]: Number(e.target.value),
                              }))
                            }
                            className="mt-1 w-40"
                          />
                        </div>
                        <Button
                          size="sm"
                          variant="outline"
                          disabled={busy || draftCapital === a.capital}
                          onClick={() => saveCapital(a)}
                        >
                          <Wallet className="mr-1 h-3.5 w-3.5" />
                          Update capital
                        </Button>
                        <p className="text-xs text-muted-foreground">
                          Raise this if the automation has deployed its allocation and you want it
                          to keep building.
                        </p>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          ) : (
            <Empty
              title="No automations yet"
              body="Deploy a strategy from the marketplace to get started."
              cta={
                <Link to="/app/marketplace">
                  <Button size="sm" className="gradient-primary text-primary-foreground">
                    Browse strategies
                  </Button>
                </Link>
              }
            />
          )}
        </Section>
      </PageBody>

      {/* Stopping used to change a status string and nothing else, silently
          orphaning every open position with no strategy left to manage it.
          The choice is now explicit, and both answers are legitimate. */}
      {confirmStop && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-6">
            <h2 className="text-lg font-medium">Stop {confirmStop.strategies?.name}?</h2>
            <p className="mt-2 text-sm text-muted-foreground">
              It will stop evaluating the market. Any positions it currently holds will stay open
              with nothing managing them — no stop-losses, no rebalancing, no exits — unless you
              close them now.
            </p>
            {confirmStop.mode === "live" && (
              <p className="mt-3 rounded-md border border-warning/30 bg-warning/5 p-2 text-xs text-warning">
                This is a live automation. FlowTrade will not market-sell real holdings
                automatically; you'll be told what remains open so you can close it from Manual
                Trade or your broker.
              </p>
            )}
            <div className="mt-5 flex flex-wrap justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setConfirmStop(null)}>
                Cancel
              </Button>
              <Button
                variant="outline"
                size="sm"
                disabled={busyId === confirmStop.id}
                onClick={() => updateStatus(confirmStop, "stopped", false)}
              >
                Stop, keep positions
              </Button>
              <Button
                size="sm"
                className="bg-destructive text-destructive-foreground hover:bg-destructive/90"
                disabled={busyId === confirmStop.id}
                onClick={() => updateStatus(confirmStop, "stopped", true)}
              >
                Stop and close positions
              </Button>
            </div>
          </div>
        </div>
      )}

      {/* Realizing sells some or all of THIS automation's own attributed
          holding at market and moves the proceeds to wallet cash -- it does
          not go back into this strategy's allocation, unlike its own sell
          signals. See AutomationHandler.RealizeProfit's doc comment. */}
      {realizeTarget && (
        <div className="fixed inset-0 z-50 grid place-items-center bg-black/60 p-4">
          <div className="w-full max-w-md rounded-xl border border-border bg-card p-6">
            <h2 className="text-lg font-medium">Realize {realizeTarget.position.symbol} profit</h2>
            <p className="mt-2 text-sm text-muted-foreground">
              Sells at market and moves the proceeds to your wallet cash — not back into{" "}
              {realizeTarget.automation.strategies?.name}'s allocation. The freed capital stops
              counting as deployed for this automation.
            </p>
            <div className="mt-4">
              <label className="text-xs text-muted-foreground">
                Quantity — up to {realizeTarget.position.qty} attributed to this automation
              </label>
              <Input
                type="number"
                min={1}
                max={realizeTarget.position.qty}
                step={1}
                value={realizeQty}
                onChange={(e) => setRealizeQty(Number(e.target.value))}
                className="mt-1"
              />
              <p className="num mt-2 text-sm text-muted-foreground">
                At {inr(realizeTarget.position.current_price)}/share, roughly{" "}
                <span
                  className={
                    (realizeTarget.position.current_price - realizeTarget.position.avg_buy_price) *
                      realizeQty >=
                    0
                      ? "text-success"
                      : "text-destructive"
                  }
                >
                  {inr(
                    (realizeTarget.position.current_price - realizeTarget.position.avg_buy_price) *
                      realizeQty,
                    { sign: true },
                  )}
                </span>{" "}
                moves to your wallet.
              </p>
            </div>
            <div className="mt-5 flex justify-end gap-2">
              <Button variant="ghost" size="sm" onClick={() => setRealizeTarget(null)}>
                Cancel
              </Button>
              <Button
                size="sm"
                className="gradient-primary text-primary-foreground"
                disabled={realizing || realizeQty <= 0 || realizeQty > realizeTarget.position.qty}
                onClick={confirmRealize}
              >
                <Coins className="mr-1 h-3.5 w-3.5" />
                Realize to wallet
              </Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}
