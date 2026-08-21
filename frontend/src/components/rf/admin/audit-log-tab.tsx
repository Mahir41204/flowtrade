import { useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Input } from "@/components/ui/input";
import { Button } from "@/components/ui/button";
import { relTime } from "@/lib/format";
import { toast } from "sonner";

/**
 * Audit Center -- SPEC.md's own `SVC-AO-11`, never built until now: before
 * this, audit.Record's rows accumulated in Postgres with no way for an
 * admin to read any of them back through the app at all. Filter, page
 * through 200 rows at a time, or (platform_admin only) export a filtered
 * CSV for a regulator request -- see handlers.AdminHandler.ListAuditLog/
 * ExportAuditLog.
 */
export function AuditLogTab({ canPlatformAdmin }: { canPlatformAdmin: boolean }) {
  const [actorUserId, setActorUserId] = useState("");
  const [action, setAction] = useState("");
  const [targetType, setTargetType] = useState("");
  const [targetId, setTargetId] = useState("");
  const [since, setSince] = useState("");
  const [until, setUntil] = useState("");
  const [exporting, setExporting] = useState(false);

  const filters = {
    actor_user_id: actorUserId.trim() || undefined,
    action: action.trim() || undefined,
    target_type: targetType.trim() || undefined,
    target_id: targetId.trim() || undefined,
    since: since ? new Date(since).toISOString() : undefined,
    until: until ? new Date(until).toISOString() : undefined,
  };

  const { data: rows, isLoading } = useQuery({
    queryKey: ["adm-audit-log", filters],
    queryFn: () => adminApi.auditLog(filters),
  });

  async function exportCsv() {
    setExporting(true);
    try {
      await adminApi.exportAuditLog(filters);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to export audit log");
    } finally {
      setExporting(false);
    }
  }

  return (
    <div>
      <div className="grid grid-cols-2 gap-3 p-4 md:grid-cols-3 lg:grid-cols-6">
        <Input
          placeholder="Actor user ID"
          value={actorUserId}
          onChange={(e) => setActorUserId(e.target.value)}
        />
        <Input
          placeholder="Action (e.g. admin.strategy.retire)"
          value={action}
          onChange={(e) => setAction(e.target.value)}
        />
        <Input
          placeholder="Target type"
          value={targetType}
          onChange={(e) => setTargetType(e.target.value)}
        />
        <Input
          placeholder="Target ID"
          value={targetId}
          onChange={(e) => setTargetId(e.target.value)}
        />
        <Input type="datetime-local" value={since} onChange={(e) => setSince(e.target.value)} />
        <Input type="datetime-local" value={until} onChange={(e) => setUntil(e.target.value)} />
      </div>
      {canPlatformAdmin && (
        <div className="flex justify-end px-4 pb-3">
          <Button variant="outline" size="sm" onClick={exportCsv} disabled={exporting}>
            {exporting ? "Exporting…" : "Export CSV"}
          </Button>
        </div>
      )}
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead className="text-xs uppercase text-muted-foreground">
            <tr>
              <th className="p-3 text-left">When</th>
              <th className="p-3 text-left">Actor</th>
              <th className="p-3 text-left">Action</th>
              <th className="p-3 text-left">Target</th>
              <th className="p-3 text-left">Summary</th>
            </tr>
          </thead>
          <tbody className="divide-y divide-border">
            {(rows ?? []).map((r) => (
              <tr key={r.id}>
                <td className="p-3 text-xs text-muted-foreground">{relTime(r.created_at)}</td>
                <td className="p-3 text-xs">
                  {r.actor_user_id ? r.actor_user_id.slice(0, 8) : "system"}
                  {r.actor_role && <span className="ml-1 text-muted-foreground">({r.actor_role})</span>}
                </td>
                <td className="num p-3 text-xs">{r.action}</td>
                <td className="p-3 text-xs text-muted-foreground">
                  {r.target_type ? `${r.target_type}:${r.target_id.slice(0, 8)}` : "—"}
                </td>
                <td className="p-3 text-xs">{r.summary || "—"}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {!isLoading && (rows ?? []).length === 0 && (
          <p className="p-8 text-center text-sm text-muted-foreground">
            No audit records match these filters.
          </p>
        )}
        {(rows ?? []).length >= 200 && (
          <p className="border-t border-border p-4 text-xs text-muted-foreground">
            Showing the most recent 200 matching rows -- narrow the filters (or export a CSV) to
            see further back.
          </p>
        )}
      </div>
    </div>
  );
}
