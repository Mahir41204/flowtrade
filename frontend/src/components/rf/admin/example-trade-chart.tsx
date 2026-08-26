import { useEffect, useMemo, useRef } from "react";
import { useQuery } from "@tanstack/react-query";
import {
  createChart,
  createSeriesMarkers,
  ColorType,
  CandlestickSeries,
  type IChartApi,
  type ISeriesApi,
  type SeriesMarker,
  type Time,
  type UTCTimestamp,
} from "lightweight-charts";
import { marketApi } from "@/lib/api/resources";
import { cssVarAsRgb } from "@/lib/chart-colors";

function toUTCTimestamp(iso: string): UTCTimestamp {
  return Math.floor(new Date(iso).getTime() / 1000) as UTCTimestamp;
}

/**
 * A small, fixed-range candlestick chart for one admin Strategy Guide
 * example trade -- entry and exit marked as arrows, the visible window
 * padded around the trade's own hold period rather than showing the
 * strategy's entire multi-year backtest history. Deliberately a separate,
 * minimal component rather than a mode bolted onto TradingChart: no
 * timeframe picker, no SMA/volume toggles, nothing the admin needs to
 * configure -- the trade's own dates already decide what's shown.
 */
export function ExampleTradeChart({
  symbol,
  entryDate,
  entryPrice,
  exitDate,
  exitPrice,
  kind,
  height = 260,
}: {
  symbol: string;
  entryDate: string;
  entryPrice: number;
  exitDate: string;
  exitPrice: number;
  kind: "win" | "loss";
  height?: number;
}) {
  const containerRef = useRef<HTMLDivElement>(null);
  const chartRef = useRef<IChartApi | null>(null);
  const candleSeriesRef = useRef<ISeriesApi<"Candlestick"> | null>(null);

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

  // Daily bars, uncapped -- the same "All" fetch TradingChart's own 1D-and-
  // coarser timeframes use. The trade could be years back in a long
  // backtest, so there's no fixed lookback that's safe to assume covers it.
  const { data, isFetching } = useQuery({
    queryKey: ["admin-example-trade-candles", symbol],
    queryFn: () => marketApi.candles(symbol, "1day", 10000),
    staleTime: 5 * 60 * 1000,
  });
  const candles = useMemo(() => data ?? [], [data]);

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
      grid: { vertLines: { color: colors.grid }, horzLines: { color: colors.grid } },
      rightPriceScale: { borderColor: colors.axis },
      timeScale: { borderColor: colors.axis, timeVisible: true, secondsVisible: false },
      crosshair: { mode: 0 },
      handleScroll: false,
      handleScale: false,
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

    const resizeObserver = new ResizeObserver((entries) => {
      const width = entries[0]?.contentRect.width;
      if (width) chart.applyOptions({ width });
    });
    resizeObserver.observe(el);

    chartRef.current = chart;
    candleSeriesRef.current = candleSeries;

    return () => {
      resizeObserver.disconnect();
      chart.remove();
      chartRef.current = null;
      candleSeriesRef.current = null;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [symbol, height]);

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

    const markers: SeriesMarker<Time>[] = [
      {
        time: toUTCTimestamp(entryDate),
        position: "belowBar",
        color: colors.up,
        shape: "arrowUp",
        text: `BUY ₹${entryPrice.toFixed(2)}`,
      },
      {
        time: toUTCTimestamp(exitDate),
        position: "aboveBar",
        color: kind === "win" ? colors.up : colors.down,
        shape: "arrowDown",
        text: `SELL ₹${exitPrice.toFixed(2)}`,
      },
    ];
    createSeriesMarkers(candleSeriesRef.current, markers);

    // Pad the visible window by one calendar month on each side of the
    // trade's own entry/exit -- a fixed amount of "how did price behave
    // approaching and following this trade" context, rather than scaling
    // with the hold length (a 2-day trade and a 2-year trade both get the
    // same runway).
    const rangeStartDate = new Date(entryDate);
    rangeStartDate.setMonth(rangeStartDate.getMonth() - 1);
    const rangeEndDate = new Date(exitDate);
    rangeEndDate.setMonth(rangeEndDate.getMonth() + 1);
    const rangeStart = Math.floor(rangeStartDate.getTime() / 1000) as UTCTimestamp;
    const rangeEnd = Math.floor(rangeEndDate.getTime() / 1000) as UTCTimestamp;
    chartRef.current?.timeScale().setVisibleRange({ from: rangeStart, to: rangeEnd });
  }, [candles, entryDate, entryPrice, exitDate, exitPrice, kind, colors.up, colors.down]);

  return (
    <div className="w-full min-w-0 overflow-hidden rounded-lg border border-border bg-card">
      <div
        ref={containerRef}
        style={{ height }}
        className="relative w-full min-w-0 overflow-hidden"
      />
      {isFetching && candles.length === 0 && (
        <p className="p-2 text-center text-xs text-muted-foreground">Loading chart…</p>
      )}
    </div>
  );
}
