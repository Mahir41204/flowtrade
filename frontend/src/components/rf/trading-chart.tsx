import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  createChart,
  ColorType,
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  type IChartApi,
  type ISeriesApi,
  type UTCTimestamp,
} from "lightweight-charts";
import { marketApi } from "@/lib/api/resources";
import type { LiveCandle } from "@/lib/api/types";
import { cn } from "@/lib/utils";

// Every interval GET /api/market/candles accepts (see
// handlers.GetCandles). The first four are genuine bar granularities Yahoo
// serves directly, inherently bounded by how much intraday history Yahoo
// itself retains (1m ~ trailing week, 5m/30m ~ trailing 60 days, 1h ~
// trailing 2 years -- a vendor limit, not something this app can widen).
// 1D and coarser read from this app's OWN stored history (see
// marketfeed.DeepBackfill), which goes back to each stock's listing date --
// 1W/1M/3M/6M/1Y are that same daily history resampled into coarser
// candles server-side, and "All" is the full thing, uncapped.
const TIMEFRAMES: { label: string; interval: string; outputsize: number; refetchMs: number }[] = [
  { label: "1m", interval: "1min", outputsize: 300, refetchMs: 15_000 },
  { label: "5m", interval: "5min", outputsize: 500, refetchMs: 20_000 },
  { label: "30m", interval: "30min", outputsize: 500, refetchMs: 45_000 },
  { label: "1H", interval: "1h", outputsize: 500, refetchMs: 60_000 },
  { label: "1D", interval: "1day", outputsize: 10_000, refetchMs: 60_000 },
  { label: "1W", interval: "1week", outputsize: 10_000, refetchMs: 120_000 },
  { label: "1M", interval: "1month", outputsize: 10_000, refetchMs: 120_000 },
  { label: "3M", interval: "3month", outputsize: 10_000, refetchMs: 120_000 },
  { label: "6M", interval: "6month", outputsize: 10_000, refetchMs: 120_000 },
  { label: "1Y", interval: "1year", outputsize: 10_000, refetchMs: 120_000 },
  { label: "All", interval: "all", outputsize: 10_000, refetchMs: 120_000 },
];

const SMA20_COLOR = "#f0b90b";
const SMA50_COLOR = "#7e57c2";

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
function cssVarAsRgb(name: string, fallback: string): string {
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
function withAlpha(color: string, alpha: number): string {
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

function toUTCTimestamp(iso: string): UTCTimestamp {
  return Math.floor(new Date(iso).getTime() / 1000) as UTCTimestamp;
}

function sma(candles: LiveCandle[], period: number): { time: UTCTimestamp; value: number }[] {
  if (candles.length < period) return [];
  const out: { time: UTCTimestamp; value: number }[] = [];
  let sum = 0;
  for (let i = 0; i < candles.length; i++) {
    sum += candles[i].close;
    if (i >= period) sum -= candles[i - period].close;
    if (i >= period - 1) {
      out.push({ time: toUTCTimestamp(candles[i].time), value: sum / period });
    }
  }
  return out;
}

/**
 * A TradingView-style chart panel: candlesticks + volume histogram +
 * moving-average overlays + a timeframe switcher + a crosshair OHLC
 * readout -- built on lightweight-charts (TradingView's own open-source
 * charting library), not a hand-rolled canvas. Reads the same
 * GET /api/market/candles this app's other charts use (real NSE data when
 * collected, honestly-labeled synthetic fallback otherwise -- see
 * LiveQuote.source elsewhere in this codebase).
 */
export function TradingChart({ symbol, height = 480 }: { symbol: string; height?: number }) {
  const [timeframeIdx, setTimeframeIdx] = useState(4); // default 1D
  const [showSMA20, setShowSMA20] = useState(true);
  const [showSMA50, setShowSMA50] = useState(true);
  const [showVolume, setShowVolume] = useState(true);
  const timeframe = TIMEFRAMES[timeframeIdx];

  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const sma20SeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const sma50SeriesRef = useRef<ISeriesApi<"Line"> | null>(null);

  const [hover, setHover] = useState<{
    open: number;
    high: number;
    low: number;
    close: number;
    volume: number;
  } | null>(null);

  // Read once rather than as module constants -- these come from the DOM
  // (see cssVarAsRgb's doc comment), which doesn't exist yet at import time
  // during SSR.
  const colors = useMemo(
    () => ({
      up: cssVarAsRgb("--success", "#26a69a"),
      down: cssVarAsRgb("--destructive", "#ef5350"),
      grid: cssVarAsRgb("--border", "rgba(255,255,255,0.06)"),
      axis: cssVarAsRgb("--border-strong", "rgba(255,255,255,0.1)"),
      text: cssVarAsRgb("--muted-foreground", "#9ca3af"),
    }),
    [],
  );

  const { data, isFetching, error } = useQuery({
    queryKey: ["trading-chart-candles", symbol, timeframe.interval],
    queryFn: () => marketApi.candles(symbol, timeframe.interval, timeframe.outputsize),
    refetchInterval: timeframe.refetchMs,
  });
  const candles = useMemo(() => data ?? [], [data]);

  // Create the chart once per mount (and on a symbol change, since a fresh
  // instance is simpler and cheaper than reconciling axes/series across an
  // entirely different instrument).
  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const chart = createChart(el, {
      layout: {
        background: { type: ColorType.Solid, color: "transparent" },
        textColor: colors.text,
        fontSize: 11,
        attributionLogo: false,
      },
      grid: {
        vertLines: { color: colors.grid },
        horzLines: { color: colors.grid },
      },
      rightPriceScale: { borderColor: colors.axis },
      timeScale: { borderColor: colors.axis, timeVisible: true, secondsVisible: false },
      crosshair: { mode: 0 },
      width: el.clientWidth,
      height,
    });

    const candleSeries = chart.addSeries(CandlestickSeries, {
      upColor: colors.up,
      downColor: colors.down,
      borderVisible: false,
      wickUpColor: colors.up,
      wickDownColor: colors.down,
    });

    const volumeSeries = chart.addSeries(HistogramSeries, {
      priceFormat: { type: "volume" },
      priceScaleId: "volume",
    });
    volumeSeries.priceScale().applyOptions({ scaleMargins: { top: 0.82, bottom: 0 } });

    const sma20Series = chart.addSeries(LineSeries, {
      color: SMA20_COLOR,
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
    });
    const sma50Series = chart.addSeries(LineSeries, {
      color: SMA50_COLOR,
      lineWidth: 1,
      priceLineVisible: false,
      lastValueVisible: false,
    });

    chart.subscribeCrosshairMove((param) => {
      if (!param.time) {
        setHover(null);
        return;
      }
      const bar = param.seriesData.get(candleSeries) as
        { open: number; high: number; low: number; close: number } | undefined;
      const vol = param.seriesData.get(volumeSeries) as { value: number } | undefined;
      if (!bar) {
        setHover(null);
        return;
      }
      setHover({
        open: bar.open,
        high: bar.high,
        low: bar.low,
        close: bar.close,
        volume: vol?.value ?? 0,
      });
    });

    const resizeObserver = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width) chart.applyOptions({ width });
    });
    resizeObserver.observe(el);

    chartRef.current = chart;
    candleSeriesRef.current = candleSeries;
    volumeSeriesRef.current = volumeSeries;
    sma20SeriesRef.current = sma20Series;
    sma50SeriesRef.current = sma50Series;

    return () => {
      resizeObserver.disconnect();
      chart.remove();
      chartRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [symbol, height]);

  // Push data into the existing series whenever candles/toggles change --
  // cheap, and avoids tearing down the whole chart (which would reset zoom/
  // pan) on every 15-60s refetch.
  useEffect(() => {
    if (!candleSeriesRef.current || candles.length === 0) return;

    candleSeriesRef.current.setData(
      candles.map((c) => ({
        time: toUTCTimestamp(c.time),
        open: c.open,
        high: c.high,
        low: c.low,
        close: c.close,
      })),
    );

    volumeSeriesRef.current?.setData(
      showVolume
        ? candles.map((c) => ({
            time: toUTCTimestamp(c.time),
            value: c.volume,
            color: withAlpha(c.close >= c.open ? colors.up : colors.down, 0.5),
          }))
        : [],
    );

    sma20SeriesRef.current?.setData(showSMA20 ? sma(candles, 20) : []);
    sma50SeriesRef.current?.setData(showSMA50 ? sma(candles, 50) : []);

    chartRef.current?.timeScale().fitContent();
  }, [candles, showVolume, showSMA20, showSMA50, colors.up, colors.down]);

  const last = candles[candles.length - 1];
  const displayed = hover ?? (last ? { ...last } : null);

  return (
    <div className="w-full min-w-0 overflow-hidden rounded-xl border border-border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3">
        <div className="flex items-center gap-1">
          {TIMEFRAMES.map((tf, i) => (
            <button
              key={tf.label}
              onClick={() => setTimeframeIdx(i)}
              className={cn(
                "rounded-md px-2.5 py-1 text-xs font-medium",
                i === timeframeIdx
                  ? "bg-primary/15 text-primary"
                  : "text-muted-foreground hover:bg-surface-2",
              )}
            >
              {tf.label}
            </button>
          ))}
        </div>
        <div className="flex items-center gap-3 text-xs">
          <button
            onClick={() => setShowSMA20((v) => !v)}
            className={cn(
              "flex items-center gap-1.5 rounded-md px-2 py-1",
              showSMA20 ? "bg-surface-2" : "text-muted-foreground opacity-50",
            )}
          >
            <span className="h-2 w-2 rounded-full" style={{ background: SMA20_COLOR }} />
            SMA 20
          </button>
          <button
            onClick={() => setShowSMA50((v) => !v)}
            className={cn(
              "flex items-center gap-1.5 rounded-md px-2 py-1",
              showSMA50 ? "bg-surface-2" : "text-muted-foreground opacity-50",
            )}
          >
            <span className="h-2 w-2 rounded-full" style={{ background: SMA50_COLOR }} />
            SMA 50
          </button>
          <button
            onClick={() => setShowVolume((v) => !v)}
            className={cn(
              "rounded-md px-2 py-1",
              showVolume ? "bg-surface-2" : "text-muted-foreground opacity-50",
            )}
          >
            Volume
          </button>
        </div>
      </div>

      <div className="relative px-3 py-2 text-xs">
        {displayed ? (
          <div className="flex flex-wrap gap-x-4 gap-y-1 font-mono">
            <span className="text-muted-foreground">
              O <span className="text-foreground">{displayed.open.toFixed(2)}</span>
            </span>
            <span className="text-muted-foreground">
              H <span className="text-foreground">{displayed.high.toFixed(2)}</span>
            </span>
            <span className="text-muted-foreground">
              L <span className="text-foreground">{displayed.low.toFixed(2)}</span>
            </span>
            <span className="text-muted-foreground">
              C{" "}
              <span
                className={displayed.close >= displayed.open ? "text-success" : "text-destructive"}
              >
                {displayed.close.toFixed(2)}
              </span>
            </span>
            <span className="text-muted-foreground">
              Vol{" "}
              <span className="text-foreground">{displayed.volume.toLocaleString("en-IN")}</span>
            </span>
          </div>
        ) : (
          <span className="text-muted-foreground">
            {isFetching ? "Loading…" : error ? "Failed to load chart data" : "No data"}
          </span>
        )}
      </div>

      <div
        ref={containerRef}
        style={{ height }}
        className="relative w-full min-w-0 overflow-hidden"
      />
    </div>
  );
}
