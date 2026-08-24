import { useEffect, useMemo, useRef, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  createChart,
  createSeriesMarkers,
  ColorType,
  CandlestickSeries,
  HistogramSeries,
  LineSeries,
  type IChartApi,
  type ISeriesApi,
  type ISeriesMarkersPluginApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import { marketApi } from "@/lib/api/resources";
import { useMarketOpen } from "@/lib/use-market-status";
import type { LiveCandle } from "@/lib/api/types";
import { cn } from "@/lib/utils";
import { cssVarAsRgb, withAlpha } from "@/lib/chart-colors";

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

type CustomUnit = "minutes" | "hours" | "days" | "weeks" | "months";

const CUSTOM_UNIT_LABELS: Record<CustomUnit, string> = {
  minutes: "min",
  hours: "hr",
  days: "day",
  weeks: "wk",
  months: "mo",
};

const MINUTES_PER_UNIT: Record<CustomUnit, number> = {
  minutes: 1,
  hours: 60,
  days: 60 * 24,
  weeks: 60 * 24 * 7,
  months: 60 * 24 * 30,
};

// resolveCustomRange maps an arbitrary "look back N units" request (e.g. 45
// minutes, 2 weeks) onto one of the SAME granularities the preset buttons
// use, picking the finest one that can actually cover the requested span
// without exceeding GetCandles' own per-interval outputsize cap (500
// intraday, 10000 daily-and-up -- see handlers.maxOutputSize). There's no
// bespoke "45-minute candle" bucket on the backend; this is "how far back",
// not "what bucket size", matching how a charting platform's time-range
// picker (as opposed to its timeframe/interval picker) actually works.
function resolveCustomRange(
  amount: number,
  unit: CustomUnit,
): { interval: string; outputsize: number; refetchMs: number } {
  const totalMinutes = Math.max(1, amount * MINUTES_PER_UNIT[unit]);
  const candidates: { interval: string; barMinutes: number; cap: number; refetchMs: number }[] = [
    { interval: "1min", barMinutes: 1, cap: 500, refetchMs: 15_000 },
    { interval: "5min", barMinutes: 5, cap: 500, refetchMs: 20_000 },
    { interval: "30min", barMinutes: 30, cap: 500, refetchMs: 45_000 },
    { interval: "1h", barMinutes: 60, cap: 500, refetchMs: 60_000 },
    { interval: "1day", barMinutes: 60 * 24, cap: 10_000, refetchMs: 60_000 },
    { interval: "1week", barMinutes: 60 * 24 * 7, cap: 10_000, refetchMs: 120_000 },
  ];
  for (const c of candidates) {
    const bars = Math.ceil(totalMinutes / c.barMinutes);
    if (bars <= c.cap) {
      return { interval: c.interval, outputsize: Math.max(2, bars), refetchMs: c.refetchMs };
    }
  }
  // Longer than 1week bars can cover within the cap (~192 years) -- fall
  // back to "all" rather than an interval that would silently truncate.
  return { interval: "all", outputsize: 10_000, refetchMs: 120_000 };
}

function toUTCTimestamp(iso: string): UTCTimestamp {
  return Math.floor(new Date(iso).getTime() / 1000) as UTCTimestamp;
}

/** One entry/exit point to highlight on the chart -- see the admin Strategy
 * Guide's use of this, backed by real backtest.Trade rows, not synthetic
 * examples. */
export interface TradeMarker {
  time: string;
  side: "buy" | "sell";
  price: number;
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
export function TradingChart({
  symbol,
  height = 480,
  markers,
}: {
  symbol: string;
  height?: number;
  /** Buy/sell points to highlight as arrows on the candle series -- omit for
   * the normal chart with no annotations. */
  markers?: TradeMarker[];
}) {
  const [timeframeIdx, setTimeframeIdx] = useState(4); // default 1D
  const [showSMA20, setShowSMA20] = useState(true);
  const [showSMA50, setShowSMA50] = useState(true);
  const [showVolume, setShowVolume] = useState(true);

  // Custom range is a peer of the preset timeframe buttons, not a modifier
  // on top of them -- picking one replaces the other as the active fetch,
  // same as clicking a different preset would. customRange is null until
  // the user actually applies one; customDraft holds the form's in-progress
  // values so opening the popover doesn't immediately change the chart.
  const [customRange, setCustomRange] = useState<{ amount: number; unit: CustomUnit } | null>(null);
  const [customOpen, setCustomOpen] = useState(false);
  // amount is raw text, not a number: a controlled <input> bound directly to
  // a number snaps back to "0" the instant the field is cleared
  // (Number("") === 0), so the box can never sit empty while the user is
  // mid-edit. Converted to a clamped whole number only when Apply is
  // clicked (see below).
  const [customDraft, setCustomDraft] = useState<{ amount: string; unit: CustomUnit }>({
    amount: "45",
    unit: "minutes",
  });

  const timeframe = customRange
    ? resolveCustomRange(customRange.amount, customRange.unit)
    : TIMEFRAMES[timeframeIdx];
  const customLabel = customRange
    ? `${customRange.amount}${CUSTOM_UNIT_LABELS[customRange.unit]}`
    : null;

  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);
  const volumeSeriesRef = useRef<ISeriesApi<"Histogram"> | null>(null);
  const sma20SeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const sma50SeriesRef = useRef<ISeriesApi<"Line"> | null>(null);
  const markersPluginRef = useRef<ISeriesMarkersPluginApi<Time> | null>(null);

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

  const { isOpen: marketOpen } = useMarketOpen();
  const { data, isFetching, error } = useQuery({
    queryKey: ["trading-chart-candles", symbol, timeframe.interval, timeframe.outputsize],
    queryFn: () => marketApi.candles(symbol, timeframe.interval, timeframe.outputsize),
    refetchInterval: marketOpen ? timeframe.refetchMs : false,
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

    // The markers plugin attaches to the candle series (it renders arrows
    // on top of it) -- created empty here alongside the series itself, and
    // populated by the data effect below via setMarkers() whenever the
    // `markers` prop or the loaded candles change.
    const markersPlugin = createSeriesMarkers(candleSeries, []);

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
    markersPluginRef.current = markersPlugin;

    return () => {
      resizeObserver.disconnect();
      chart.remove();
      chartRef.current = null;
      markersPluginRef.current = null;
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

    if (markersPluginRef.current) {
      const sorted = [...(markers ?? [])].sort(
        (a, b) => new Date(a.time).getTime() - new Date(b.time).getTime(),
      );
      const seriesMarkers: SeriesMarker<Time>[] = sorted.map((m) => ({
        time: toUTCTimestamp(m.time),
        position: m.side === "buy" ? "belowBar" : "aboveBar",
        color: m.side === "buy" ? colors.up : colors.down,
        shape: m.side === "buy" ? "arrowUp" : "arrowDown",
        text: m.side === "buy" ? "BUY" : "SELL",
      }));
      markersPluginRef.current.setMarkers(seriesMarkers);
    }

    chartRef.current?.timeScale().fitContent();
  }, [candles, showVolume, showSMA20, showSMA50, colors.up, colors.down, markers]);

  const last = candles[candles.length - 1];
  const displayed = hover ?? (last ? { ...last } : null);

  return (
    <div className="w-full min-w-0 overflow-hidden rounded-xl border border-border bg-card">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border p-3">
        <div className="relative flex flex-wrap items-center gap-1">
          {TIMEFRAMES.map((tf, i) => (
            <button
              key={tf.label}
              onClick={() => {
                setTimeframeIdx(i);
                setCustomRange(null);
              }}
              className={cn(
                "rounded-md px-2.5 py-1 text-xs font-medium",
                !customRange && i === timeframeIdx
                  ? "bg-primary/15 text-primary"
                  : "text-muted-foreground hover:bg-surface-2",
              )}
            >
              {tf.label}
            </button>
          ))}
          <button
            onClick={() => {
              setCustomDraft(
                customRange
                  ? { amount: String(customRange.amount), unit: customRange.unit }
                  : customDraft,
              );
              setCustomOpen((v) => !v);
            }}
            className={cn(
              "rounded-md px-2.5 py-1 text-xs font-medium",
              customRange
                ? "bg-primary/15 text-primary"
                : "text-muted-foreground hover:bg-surface-2",
            )}
          >
            {customLabel ?? "Custom"}
          </button>
          {customOpen && (
            <div className="absolute left-0 top-full z-20 mt-1 flex items-center gap-2 rounded-md border border-border bg-card p-2 shadow-lg">
              <span className="text-xs text-muted-foreground">Last</span>
              <input
                type="number"
                min={1}
                value={customDraft.amount}
                onChange={(e) => setCustomDraft((d) => ({ ...d, amount: e.target.value }))}
                className="w-16 rounded-md border border-border bg-surface px-2 py-1 text-xs"
              />
              <select
                value={customDraft.unit}
                onChange={(e) =>
                  setCustomDraft((d) => ({ ...d, unit: e.target.value as CustomUnit }))
                }
                className="rounded-md border border-border bg-surface px-2 py-1 text-xs"
              >
                <option value="minutes">minutes</option>
                <option value="hours">hours</option>
                <option value="days">days</option>
                <option value="weeks">weeks</option>
                <option value="months">months</option>
              </select>
              <button
                onClick={() => {
                  setCustomRange({
                    amount: Math.max(1, Math.floor(Number(customDraft.amount) || 0)),
                    unit: customDraft.unit,
                  });
                  setCustomOpen(false);
                }}
                className="rounded-md bg-primary/15 px-2.5 py-1 text-xs font-medium text-primary hover:bg-primary/25"
              >
                Apply
              </button>
            </div>
          )}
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
