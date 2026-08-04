import { cn } from "@/lib/utils";
import { inr } from "@/lib/format";

/**
 * Buy/sell side, colored consistently everywhere a trade or order's side is
 * shown as text (trade history, open orders, admin trade lists). Green/red
 * is the one gain/loss convention every trading app relies on -- deviating
 * anywhere would break that trust, so this exists to make sure every call
 * site agrees rather than re-deriving the same ternary.
 */
export function Side({ side, className }: { side: "buy" | "sell"; className?: string }) {
  return (
    <span
      className={cn(
        "text-xs font-medium uppercase",
        side === "buy" ? "text-success" : "text-destructive",
        className,
      )}
    >
      {side}
    </span>
  );
}

/**
 * A realized/unrealized P/L figure: colored by sign, with an explicit +/-
 * (via inr's `sign` option) so the reading doesn't depend on color alone.
 * `zeroDash` renders 0 as "—" for places where zero specifically means
 * "no P/L realized yet" (an opening trade) rather than a real breakeven
 * value (an open position sitting at cost) -- callers choose per context.
 */
export function PnL({
  value,
  zeroDash = false,
  suffix,
  className,
}: {
  value: number;
  zeroDash?: boolean;
  /** Extra text (e.g. a % change) colored the same as the value, appended after it. */
  suffix?: string;
  className?: string;
}) {
  return (
    <span className={cn("num", value >= 0 ? "text-success" : "text-destructive", className)}>
      {zeroDash && value === 0 ? "—" : inr(value, { sign: true })}
      {suffix ? ` ${suffix}` : ""}
    </span>
  );
}
