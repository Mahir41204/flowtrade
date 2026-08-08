import { useEffect, useMemo, useRef } from "react";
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
import { cssVarAsRgb, withAlpha } from "@/lib/chart-colors";

// Deliberately NOT lib/api/resources' marketApi -- GET /api/market/candles
// sits behind the authenticated route group (see routes.go), so an
// anonymous visitor on the public landing page would just get a 401. This
// renders the same lightweight-charts (TradingView's own library) as the
// real in-app chart, fed a small deterministic sample series instead of a
// live fetch -- same rendering quality, no auth dependency, no network
// waterfall before first paint. Seeded rather than Math.random() so the
// shape (the pullback the entry marker sits on) is intentional and stable
// across reloads instead of jittering into something awkward.
function mulberry32(seed: number) {
  return function () {
    seed |= 0;
    seed = (seed + 0x6d2b79f5) | 0;
    let t = Math.imul(seed ^ (seed >>> 15), 1 | seed);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

type Candle = { time: UTCTimestamp; open: number; high: number; low: number; close: number; volume: number };

function buildSampleSeries(): Candle[] {
  const rand = mulberry32(20260808);
  const days = 130;
  const out: Candle[] = [];
  let price = 1180;
  const now = new Date();
  now.setUTCHours(9, 15, 0, 0);
  const startDay = new Date(now);
  startDay.setUTCDate(startDay.getUTCDate() - days);

  for (let i = 0; i < days; i++) {
    const d = new Date(startDay);
    d.setUTCDate(d.getUTCDate() + i);
    const dow = d.getUTCDay();
    if (dow === 0 || dow === 6) continue; // NSE doesn't trade weekends

    // Gentle upward drift with two deliberate pullbacks, so the line reads
    // as "a strategy staying disciplined through a dip," not just noise.
    const pullback = (i > 38 && i < 52) || (i > 88 && i < 100);
    const drift = pullback ? -1.05 : 0.62;
    const noise = (rand() - 0.5) * 14;
    const open = price;
    price = Math.max(600, price + drift + noise);
    const close = price;
    const high = Math.max(open, close) + rand() * 6;
    const low = Math.min(open, close) - rand() * 6;
    const volume = 180_000 + rand() * 260_000 + (pullback ? rand() * 180_000 : 0);

    out.push({
      time: Math.floor(d.getTime() / 1000) as UTCTimestamp,
      open,
      high,
      low,
      close,
      volume,
    });
  }
  return out;
}

function sma(candles: Candle[], period: number) {
  const out: { time: UTCTimestamp; value: number }[] = [];
  let sum = 0;
  for (let i = 0; i < candles.length; i++) {
    sum += candles[i].close;
    if (i >= period) sum -= candles[i - period].close;
    if (i >= period - 1) out.push({ time: candles[i].time, value: sum / period });
  }
  return out;
}

/**
 * Chrome-less hero chart -- candlesticks, a volume histogram, and one
 * trend line, no timeframe switcher or OHLC readout (that belongs to the
 * in-app TradingChart, not a marketing panel). Ticks the final candle every
 * few seconds so the hero reads as "alive" rather than a frozen screenshot,
 * skipped entirely under prefers-reduced-motion.
 */
export function LandingHeroChart({ height = 340 }: { height?: number }) {
  const containerRef = useRef<HTMLDivElement>(null);
  const data = useMemo(buildSampleSeries, []);

  useEffect(() => {
    const el = containerRef.current;
    if (!el) return;

    const colors = {
      up: cssVarAsRgb("--success", "#26a69a"),
      down: cssVarAsRgb("--destructive", "#ef5350"),
      trend: cssVarAsRgb("--chart-2", "#5b8def"),
      grid: "transparent",
      axis: cssVarAsRgb("--border", "rgba(255,255,255,0.08)"),
      text: cssVarAsRgb("--muted-foreground", "#9ca3af"),
    };

    const chart: IChartApi = createChart(el, {
      layout: {
        background: { type: ColorType.Solid, color: "transparent" },
        textColor: colors.text,
        fontSize: 11,
        attributionLogo: false,
      },
      grid: { vertLines: { color: colors.grid }, horzLines: { color: colors.grid } },
      rightPriceScale: { borderColor: colors.axis },
      timeScale: { borderColor: colors.axis, timeVisible: false, secondsVisible: false },
      handleScroll: false,
      handleScale: false,
      crosshair: { mode: 0 },
      width: el.clientWidth,
      height,
    });

    const candleSeries: ISeriesApi<"Candlestick"> = chart.addSeries(CandlestickSeries, {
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
    volumeSeries.priceScale().applyOptions({ scaleMargins: { top: 0.85, bottom: 0 } });

    const trendSeries = chart.addSeries(LineSeries, {
      color: colors.trend,
      lineWidth: 2,
      priceLineVisible: false,
      lastValueVisible: false,
      crosshairMarkerVisible: false,
    });

    let live = [...data];
    candleSeries.setData(live);
    volumeSeries.setData(
      live.map((c) => ({ time: c.time, value: c.volume, color: withAlpha(c.close >= c.open ? colors.up : colors.down, 0.45) })),
    );
    trendSeries.setData(sma(live, 20));
    chart.timeScale().fitContent();

    const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    let tickHandle: number | undefined;
    if (!reduceMotion) {
      tickHandle = window.setInterval(() => {
        const rand = mulberry32(Date.now());
        const lastIdx = live.length - 1;
        const prev = live[lastIdx];
        const nudge = (rand() - 0.48) * 3.5;
        const close = Math.max(600, prev.close + nudge);
        const updated: Candle = {
          ...prev,
          close,
          high: Math.max(prev.high, close),
          low: Math.min(prev.low, close),
          volume: prev.volume + rand() * 4000,
        };
        live = [...live.slice(0, lastIdx), updated];
        candleSeries.update(updated);
        volumeSeries.update({
          time: updated.time,
          value: updated.volume,
          color: withAlpha(updated.close >= updated.open ? colors.up : colors.down, 0.45),
        });
      }, 2600);
    }

    const resizeObserver = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width) chart.applyOptions({ width });
    });
    resizeObserver.observe(el);

    return () => {
      if (tickHandle) window.clearInterval(tickHandle);
      resizeObserver.disconnect();
      chart.remove();
    };
  }, [data, height]);

  return <div ref={containerRef} style={{ height }} className="w-full min-w-0" />;
}
