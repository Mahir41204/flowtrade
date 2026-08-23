import type { Trade } from "@/lib/api/types";
import { relTime, price } from "@/lib/format";
import { Side, PnL } from "@/components/rf/badges";

export function TradesTab({ trades }: { trades: Trade[] | undefined }) {
  return (
    <div className="overflow-x-auto">
      <table className="w-full text-sm">
        <thead className="text-xs uppercase text-muted-foreground">
          <tr>
            <th className="p-4 text-left">Symbol</th>
            <th className="p-4">Side</th>
            <th className="p-4 text-right">Qty</th>
            <th className="p-4 text-right">Price</th>
            <th className="p-4 text-right">P/L</th>
            <th className="p-4 text-right">When</th>
          </tr>
        </thead>
        <tbody className="divide-y divide-border">
          {(trades ?? []).map((t) => (
            <tr key={t.id}>
              <td className="p-4 font-medium">{t.symbol}</td>
              <td className="p-4">
                <Side side={t.side} />
              </td>
              <td className="num p-4 text-right">{Number(t.qty)}</td>
              <td className="num p-4 text-right">{price(Number(t.price))}</td>
              <td className="p-4 text-right">
                <PnL value={Number(t.pnl)} />
              </td>
              <td className="p-4 text-right text-xs text-muted-foreground">
                {relTime(t.executed_at)}
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
