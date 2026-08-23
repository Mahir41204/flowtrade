import type { Automation } from "@/lib/api/types";
import { inr, relTime } from "@/lib/format";

export function AutomationsTab({ automations }: { automations: Automation[] | undefined }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead className="text-xs uppercase text-muted-foreground">
          <tr>
            <th className="p-4 text-left">Strategy</th>
            <th className="p-4">Mode</th>
            <th className="p-4 text-right">Capital</th>
            <th className="p-4">Status</th>
            <th className="p-4 text-right">Started</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border">
          {(automations ?? []).map((a) => (
            <tr key={a.id}>
              <td className="p-4 font-medium">{a.strategies?.name}</td>
              <td className="p-4 text-xs uppercase">{a.mode}</td>
              <td className="num p-4 text-right">{inr(Number(a.capital))}</td>
              <td className="p-4">
                <span className="rounded-full bg-surface-2 px-2 py-1 text-[10px] uppercase">
                  {a.status}
                </span>
              </td>
              <td className="p-4 text-right text-xs text-muted-foreground">
                {relTime(a.started_at)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
