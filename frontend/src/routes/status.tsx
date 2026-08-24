import { useQuery } from "@tanstack/react-query";
import { createFileRoute, Link } from "@tanstack/react-router";
import { Layers, CheckCircle2, XCircle, Loader2 } from "lucide-react";
import { statusApi } from "@/lib/api/resources";

export const Route = createFileRoute("/status")({
  component: StatusPage,
});

// Polls GET /health -- the same check Render's own healthCheckPath (see
// render.yaml) and scripts/smoke-test.sh use. This page exists so an
// incident is something customers can check for themselves and something
// the team announces, rather than something customers discover one at a
// time by a request failing (see RUNBOOK.md's own "Incident checklist").
//
// Deliberately shallow: /health itself has no database check (see
// backend/internal/api/routes.go's own handler), so this page reports
// "the API process is reachable," not "every subsystem is healthy" --
// honest about what it actually verifies rather than implying more.
const POLL_MS = 30_000;

function StatusPage() {
  const { data, isError, isFetching, dataUpdatedAt } = useQuery({
    queryKey: ["public-status-health"],
    queryFn: () => statusApi.health(),
    refetchInterval: POLL_MS,
    retry: false,
  });

  const healthy = !isError && data?.status === "ok";

  return (
    <div className="min-h-screen bg-background text-foreground">
      <header className="sticky top-0 z-50 border-b border-border/50 bg-background/70 backdrop-blur">
        <div className="mx-auto flex max-w-3xl items-center justify-between px-6 py-4">
          <Link to="/" className="flex items-center gap-2">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold tracking-tight">FlowTrade</span>
          </Link>
          <nav className="flex items-center gap-4 text-sm text-muted-foreground">
            <Link to="/faq" className="hover:text-foreground">
              FAQ
            </Link>
            <Link to="/auth" className="hover:text-foreground">
              Sign in
            </Link>
          </nav>
        </div>
      </header>

      <main className="mx-auto max-w-3xl px-6 py-16">
        <p className="text-xs uppercase tracking-widest text-primary">Status</p>
        <h1 className="mt-3 text-4xl font-semibold tracking-tight">System status</h1>
        <p className="mt-4 text-muted-foreground">
          A live check against the FlowTrade API, refreshed every {POLL_MS / 1000} seconds. This
          confirms the API itself is reachable -- it doesn't cover every subsystem (market data,
          broker connectivity) individually.
        </p>

        <div
          className={`mt-10 flex items-center gap-4 rounded-2xl border p-8 ${
            healthy
              ? "border-success/30 bg-success/5"
              : isFetching && data === undefined
                ? "border-border-strong bg-surface/40"
                : "border-destructive/30 bg-destructive/5"
          }`}
        >
          {healthy ? (
            <CheckCircle2 className="h-10 w-10 shrink-0 text-success" />
          ) : isFetching && data === undefined ? (
            <Loader2 className="h-10 w-10 shrink-0 animate-spin text-muted-foreground" />
          ) : (
            <XCircle className="h-10 w-10 shrink-0 text-destructive" />
          )}
          <div>
            <p className="text-lg font-medium">
              {healthy
                ? "All systems operational"
                : isFetching && data === undefined
                  ? "Checking…"
                  : "The API is currently unreachable"}
            </p>
            <p className="mt-1 text-sm text-muted-foreground">
              {dataUpdatedAt
                ? `Last checked ${new Date(dataUpdatedAt).toLocaleTimeString("en-IN", { hour: "2-digit", minute: "2-digit", second: "2-digit" })} IST`
                : "Checking now…"}
            </p>
          </div>
        </div>

        <p className="mt-8 text-sm text-muted-foreground">
          Experiencing an issue not reflected here? Reach out from the Settings page once signed
          in, or check back shortly -- this page itself depends on the same API it's reporting on,
          so a full outage may briefly affect it too.
        </p>
      </main>

      <footer className="border-t border-border py-10">
        <div className="mx-auto flex max-w-3xl items-center justify-between px-6 text-xs text-muted-foreground">
          <span>© 2026 FlowTrade · Simulated MVP</span>
          <p>Not investment advice. For demonstration only.</p>
        </div>
      </footer>
    </div>
  );
}
