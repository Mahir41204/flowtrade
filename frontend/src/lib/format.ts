/**
 * Money, always exact by default.
 *
 * `compact` (₹1.8K / ₹2.4L / ₹1.2Cr) is deliberately opt-in and reserved for
 * places where a number is a tick mark rather than a figure -- chart axes,
 * where the alternative is overlapping labels. Anywhere a user reads a P&L,
 * a balance, or a fill, they get the full rupee amount: "₹1.8K" hides
 * whether that was ₹1,750 or ₹1,849, and that difference is the whole point
 * of the number.
 */
export function inr(n: number, opts: { compact?: boolean; sign?: boolean } = {}): string {
  if (!isFinite(n)) return "—";
  const sign = opts.sign && n > 0 ? "+" : "";
  if (opts.compact) {
    const abs = Math.abs(n);
    if (abs >= 1e7) return `${sign}₹${(n / 1e7).toFixed(2)}Cr`;
    if (abs >= 1e5) return `${sign}₹${(n / 1e5).toFixed(2)}L`;
    if (abs >= 1e3) return `${sign}₹${(n / 1e3).toFixed(1)}K`;
    return `${sign}₹${n.toFixed(0)}`;
  }
  return `${sign}₹${n.toLocaleString("en-IN", { maximumFractionDigits: 2 })}`;
}

/**
 * A traded price, always to the paisa.
 *
 * Distinct from `inr` on purpose: `inr` trims trailing zeros (₹1,50,000, not
 * ₹1,50,000.00) which reads better for balances and P&L, but a fill price is
 * quoted to two decimals and "₹1,847.5" looks like a truncation rather than
 * a price.
 */
export function price(n: number): string {
  if (!isFinite(n)) return "—";
  return `₹${n.toLocaleString("en-IN", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;
}

export function pct(n: number, digits = 2, sign = true): string {
  if (!isFinite(n)) return "—";
  const s = sign && n > 0 ? "+" : "";
  return `${s}${n.toFixed(digits)}%`;
}

export function num(n: number, digits = 2): string {
  if (!isFinite(n)) return "—";
  return n.toLocaleString("en-IN", { maximumFractionDigits: digits });
}

// IST is fixed regardless of the viewer's own device/browser timezone --
// this is an India-only product (NSE hours, "today", every report and
// notification are all IST-relative facts, not viewer-relative ones), so
// every absolute-time display below pins timeZone explicitly rather than
// relying on the "en-IN" locale, which controls formatting conventions
// (date order, script) but NOT the timezone -- passing a locale alone still
// renders in whatever zone the viewer's own device is set to.
export const IST_TIME_ZONE = "Asia/Kolkata";

/**
 * Absolute date and time, to the second, always in IST.
 *
 * Timestamps are stored UTC (see CLAUDE.md) and converted here, at the
 * presentation layer. Seconds are included on purpose: several fills can
 * land inside the same minute, and "which came first" is unanswerable
 * without them.
 */
export function dateTime(ts: string | Date): string {
  const d = typeof ts === "string" ? new Date(ts) : ts;
  if (isNaN(d.getTime())) return "—";
  return d.toLocaleString("en-IN", {
    timeZone: IST_TIME_ZONE,
    day: "2-digit",
    month: "short",
    year: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

/** Clock time only, to the second, in IST -- for rows already grouped under a date. */
export function timeOnly(ts: string | Date): string {
  const d = typeof ts === "string" ? new Date(ts) : ts;
  if (isNaN(d.getTime())) return "—";
  return d.toLocaleTimeString("en-IN", {
    timeZone: IST_TIME_ZONE,
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
}

/** Date only, in IST -- for grouping headers and axis labels. */
export function dateOnly(ts: string | Date): string {
  const d = typeof ts === "string" ? new Date(ts) : ts;
  if (isNaN(d.getTime())) return "—";
  return d.toLocaleDateString("en-IN", {
    timeZone: IST_TIME_ZONE,
    day: "2-digit",
    month: "short",
    year: "numeric",
  });
}

export function relTime(ts: string | Date): string {
  const d = typeof ts === "string" ? new Date(ts) : ts;
  const diff = (Date.now() - d.getTime()) / 1000;
  if (diff < 60) return `${Math.floor(diff)}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}
