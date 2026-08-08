// Reads styles.css's real --success/--destructive/etc. tokens at chart-
// creation time, instead of a second, hand-picked green/red that drifts
// from this app's actual gain/loss convention (used everywhere else:
// badges, P/L figures, the recharts sparklines). The tokens are authored
// as oklch() -- lightweight-charts does NOT accept that directly: it has
// its own internal color parser (not the browser's native canvas color
// handling) that doesn't understand oklch() at all.
//
// Two earlier attempts at converting it both failed the same way, and
// it's worth recording why: both assumed the browser normalizes a
// wide-gamut color down to plain rgb() the moment you read it back --
// via getComputedStyle() on a dummy element, then via <canvas>'s
// fillStyle getter. That assumption used to hold everywhere, but current
// Chrome preserves oklch() notation in BOTH of those reads now (a
// deliberate CSS Color 4 change, so a color that's out of sRGB gamut
// doesn't silently get clamped just by being read) -- so each "fix"
// handed lightweight-charts the exact same oklch() string back and the
// crash reproduced identically.
//
// What can't lie about the actual RGB bytes is the pixel data: draw one
// pixel with the color, then read the rasterized bytes back via
// getImageData. That's just a Uint8ClampedArray of numbers -- there's no
// notation left for the browser to "preserve." Falls back to the old
// TradingView-standard hex if run where `document` isn't available, or
// if parsing fails.
export function cssVarAsRgb(name: string, fallback: string): string {
  if (typeof document === "undefined") return fallback;
  const raw = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
  if (!raw) return fallback;
  try {
    const canvas = document.createElement("canvas");
    canvas.width = 1;
    canvas.height = 1;
    const ctx = canvas.getContext("2d");
    if (!ctx) return fallback;
    ctx.fillStyle = raw;
    ctx.fillRect(0, 0, 1, 1);
    const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
    return a === 255 ? `rgb(${r}, ${g}, ${b})` : `rgba(${r}, ${g}, ${b}, ${(a / 255).toFixed(3)})`;
  } catch {
    return fallback;
  }
}

// cssVarAsRgb always hands back "rgb(...)"/"rgba(...)"; the hex branch is
// just a defensive fallback in case that ever changes.
export function withAlpha(color: string, alpha: number): string {
  const hex = color.match(/^#([0-9a-f]{6})$/i);
  if (hex) {
    const n = parseInt(hex[1], 16);
    return `rgba(${(n >> 16) & 255}, ${(n >> 8) & 255}, ${n & 255}, ${alpha})`;
  }
  const rgb = color.match(/rgba?\(([^)]+)\)/);
  if (!rgb) return color;
  const [r, g, b] = rgb[1].split(",").map((p) => p.trim());
  return `rgba(${r}, ${g}, ${b}, ${alpha})`;
}
