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

export function pct(n: number, digits = 2, sign = true): string {
  if (!isFinite(n)) return "—";
  const s = sign && n > 0 ? "+" : "";
  return `${s}${n.toFixed(digits)}%`;
}

export function num(n: number, digits = 2): string {
  if (!isFinite(n)) return "—";
  return n.toLocaleString("en-IN", { maximumFractionDigits: digits });
}

export function relTime(ts: string | Date): string {
  const d = typeof ts === "string" ? new Date(ts) : ts;
  const diff = (Date.now() - d.getTime()) / 1000;
  if (diff < 60) return `${Math.floor(diff)}s ago`;
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`;
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`;
  return `${Math.floor(diff / 86400)}d ago`;
}
