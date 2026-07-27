import { createFileRoute } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { notificationsApi, reportsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section, Empty } from "@/components/rf/primitives";
import { Button } from "@/components/ui/button";
import { relTime } from "@/lib/format";
import { Bell, Check, Download } from "lucide-react";
import { toast } from "sonner";

export const Route = createFileRoute("/_authenticated/app/notifications")({
  component: Notifications,
});

function Notifications() {
  const { user } = useAuthUser();
  const qc = useQueryClient();

  const { data: notifs } = useQuery({
    queryKey: ["all-notifs", user?.id],
    queryFn: () => notificationsApi.list(),
    enabled: !!user,
    // Matches the server-side engine's own tick cadence -- see portal-shell.tsx.
    refetchInterval: 8000,
  });

  async function markAllRead() {
    if (!user) return;
    await notificationsApi.markAllRead();
    qc.invalidateQueries();
  }

  async function downloadReport(reportId: string, cadence: string) {
    try {
      await reportsApi.download(reportId, `ruleforge-${cadence}-report.html`);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to download report");
    }
  }

  return (
    <>
      <PageHeader
        title="Notifications"
        subtitle="Everything the engine reports, in one stream."
        actions={
          <Button size="sm" variant="outline" onClick={markAllRead}>
            <Check className="mr-1 h-3.5 w-3.5" /> Mark all read
          </Button>
        }
      />
      <PageBody>
        <Section title="Recent">
          {notifs && notifs.length > 0 ? (
            <ul className="divide-y divide-border">
              {notifs.map((n) => (
                <li
                  key={n.id}
                  className={`flex items-start gap-4 p-5 ${!n.read_at ? "bg-primary/5" : ""}`}
                >
                  <div className="grid h-9 w-9 place-items-center rounded-md bg-primary/10 text-primary">
                    <Bell className="h-4 w-4" />
                  </div>
                  <div className="min-w-0 flex-1">
                    <p className="text-sm font-medium">{n.title}</p>
                    {n.body && <p className="mt-0.5 text-xs text-muted-foreground">{n.body}</p>}
                    <p className="mt-1 text-[10px] text-muted-foreground">
                      {relTime(n.created_at)} · {n.kind.replace(/_/g, " ")}
                    </p>
                    {n.kind === "trade_report" &&
                      typeof n.meta?.report_id === "string" && (
                        <Button
                          size="sm"
                          variant="outline"
                          className="mt-2"
                          onClick={() =>
                            downloadReport(
                              n.meta!.report_id as string,
                              typeof n.meta?.cadence === "string" ? n.meta.cadence : "trade",
                            )
                          }
                        >
                          <Download className="mr-1 h-3.5 w-3.5" /> Download report
                        </Button>
                      )}
                  </div>
                </li>
              ))}
            </ul>
          ) : (
            <Empty title="No notifications" body="The bell will fill up as your automations act." />
          )}
        </Section>
      </PageBody>
    </>
  );
}
