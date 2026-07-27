import { createFileRoute, Link } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { automationsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { AlertTriangle, Bot, Pause, Play, Square } from "lucide-react";
import { inr, relTime, dateTime } from "@/lib/format";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/automations")({
  component: Automations,
});

function Automations() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const { data: automations } = useQuery({
    queryKey: ["all-automations", user?.id],
    queryFn: () => automationsApi.list(),
    enabled: !!user,
  });

  async function updateStatus(id: string, status: "running" | "paused" | "stopped") {
    try {
      await automationsApi.updateStatus(id, status);
      qc.invalidateQueries();
      toast.success(`Automation ${status}`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update automation");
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
              {automations.map((a) => (
                <div
                  key={a.id}
                  className="flex flex-col gap-3 p-5 md:flex-row md:items-center md:justify-between"
                >
                  <div className="flex items-center gap-3">
                    <div className="grid h-10 w-10 place-items-center rounded-md bg-primary/10 text-primary">
                      <Bot className="h-5 w-5" />
                    </div>
                    <div>
                      <p className="text-sm font-medium">{a.strategies?.name}</p>
                      <p className="text-xs text-muted-foreground">
                        {a.strategies?.category} ·{" "}
                        {a.mode === "paper" ? "Paper" : a.mode === "live" ? "Live" : "Live-sim"} ·{" "}
                        {inr(Number(a.capital))} · started{" "}
                        {relTime(a.started_at)}
                      </p>
                      {a.last_tick_at && (
                        <p className="num text-xs text-muted-foreground">
                          Last evaluated {dateTime(a.last_tick_at)}
                        </p>
                      )}
                      {/* The engine can stop opening positions while still
                          running and still exiting -- without this the
                          automation just looks inexplicably idle. */}
                      {a.entries_halted_at && (
                        <p className="mt-1 flex items-start gap-1.5 rounded-md bg-warning/10 px-2 py-1 text-xs text-warning">
                          <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                          <span>
                            <span className="font-medium">New trades paused:</span>{" "}
                            {a.entries_halted_reason}
                          </span>
                        </p>
                      )}
                    </div>
                  </div>
                  <div className="flex items-center gap-2">
                    <span
                      className={`num rounded-full px-2 py-1 text-[10px] uppercase tracking-widest ${a.status === "running" ? "bg-success/10 text-success" : a.status === "paused" ? "bg-warning/10 text-warning" : "bg-muted text-muted-foreground"}`}
                    >
                      {a.status}
                    </span>
                    {a.status === "running" && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => updateStatus(a.id, "paused")}
                      >
                        <Pause className="mr-1 h-3.5 w-3.5" />
                        Pause
                      </Button>
                    )}
                    {a.status === "paused" && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => updateStatus(a.id, "running")}
                      >
                        <Play className="mr-1 h-3.5 w-3.5" />
                        Resume
                      </Button>
                    )}
                    {a.status !== "stopped" && (
                      <Button
                        size="sm"
                        variant="outline"
                        onClick={() => updateStatus(a.id, "stopped")}
                      >
                        <Square className="mr-1 h-3.5 w-3.5" />
                        Stop
                      </Button>
                    )}
                  </div>
                </div>
              ))}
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
    </>
  );
}
