import type { RiskEvent } from "@/lib/api/types";
import { relTime } from "@/lib/format";

export function RiskEventsTab({ risk }: { risk: RiskEvent[] | undefined }) {
  if ((risk ?? []).length === 0) {
    return <div className="p-6 text-sm text-muted-foreground">No risk events yet.</div>;
  }
  return (
    <ul className="divide-y divide-border">
      {(risk ?? []).map((r) => (
        <li key={r.id} className="p-4 text-sm">
          <p>
            <span className="rounded bg-warning/15 px-2 py-0.5 text-[10px] uppercase text-warning">
              {r.severity}
            </span>{" "}
            · <span className="font-medium">{r.kind}</span>
          </p>
          <p className="mt-1 text-xs text-muted-foreground">{JSON.stringify(r.payload)}</p>
          <p className="mt-1 text-[10px] text-muted-foreground">{relTime(r.created_at)}</p>
        </li>
      ))}
    </ul>
  );
}
