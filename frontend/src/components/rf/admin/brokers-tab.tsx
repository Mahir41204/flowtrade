import type { BrokerConnection } from "@/lib/api/types";
import { relTime } from "@/lib/format";

export function BrokerHealthTab({ brokers }: { brokers: BrokerConnection[] | undefined }) {
  return (
    <table className="w-full text-sm">
      <thead className="text-xs uppercase text-muted-foreground">
        <tr>
          <th className="p-4 text-left">Broker</th>
          <th className="p-4">Status</th>
          <th className="p-4 text-right">Connected</th>
        </tr>
      </thead>
      <tbody className="divide-y divide-border">
        {(brokers ?? []).map((b) => (
          <tr key={b.id}>
            <td className="p-4 font-medium">{b.broker}</td>
            <td className="p-4">
              <span
                className={`rounded-full px-2 py-1 text-[10px] uppercase ${b.status === "connected" ? "bg-success/10 text-success" : "bg-destructive/10 text-destructive"}`}
              >
                {b.status}
              </span>
            </td>
            <td className="p-4 text-right text-xs text-muted-foreground">
              {relTime(b.connected_at)}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}
