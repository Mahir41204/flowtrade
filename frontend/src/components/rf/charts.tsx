import { useEffect, useState } from "react";
import { useQuery } from "@tanstack/react-query";
import { AreaChart, Area, ResponsiveContainer, Tooltip, XAxis, YAxis } from "recharts";
import { marketFeed } from "@/lib/providers/market/simulated";
import { marketApi, motilalApi } from "@/lib/api/resources";
import type { Candle } from "@/lib/providers/market/types";

export function PriceSpark({
  symbol,
  height = 40,
  points = 40,
}: {
  symbol: string;
  height?: number;
  points?: number;
}) {
  const [data, setData] = useState<Candle[]>(() =>
    marketFeed.getCandles(symbol, points, 5 * 60_000),
  );
  useEffect(() => {
    const t = setInterval(() => setData(marketFeed.getCandles(symbol, points, 5 * 60_000)), 5000);
    return () => clearInterval(t);
  }, [symbol, points]);
  const first = data[0]?.close ?? 0;
  const last = data[data.length - 1]?.close ?? 0;
  const up = last >= first;
  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart data={data.map((c) => ({ ts: c.ts, v: c.close }))}>
        <defs>
          <linearGradient id={`sp-${symbol}`} x1="0" y1="0" x2="0" y2="1">
            <stop
              offset="0%"
              stopColor={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
              stopOpacity={0.5}
            />
            <stop
              offset="100%"
              stopColor={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
              stopOpacity={0}
            />
          </linearGradient>
        </defs>
        <Area
          type="monotone"
          dataKey="v"
          stroke={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
          strokeWidth={1.5}
          fill={`url(#sp-${symbol})`}
        />
      </AreaChart>
    </ResponsiveContainer>
  );
}

export function PriceChart({ symbol, height = 320 }: { symbol: string; height?: number }) {
  const [data, setData] = useState<Candle[]>(() => marketFeed.getCandles(symbol, 96, 15 * 60_000));
  useEffect(() => {
    const t = setInterval(() => setData(marketFeed.getCandles(symbol, 96, 15 * 60_000)), 4000);
    return () => clearInterval(t);
  }, [symbol]);
  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart
        data={data.map((c) => ({ ts: new Date(c.ts).toLocaleTimeString(), v: c.close }))}
        margin={{ left: 8, right: 8, top: 8, bottom: 0 }}
      >
        <defs>
          <linearGradient id="pc" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0} />
          </linearGradient>
        </defs>
        <XAxis
          dataKey="ts"
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          interval={12}
        />
        <YAxis
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          domain={["auto", "auto"]}
          width={45}
        />
        <Tooltip
          contentStyle={{
            background: "oklch(0.21 0.013 260)",
            border: "1px solid oklch(1 0 0 / 12%)",
            borderRadius: 8,
            fontSize: 12,
          }}
          labelStyle={{ color: "oklch(0.66 0.02 260)" }}
          formatter={(v: number) => [`₹${v.toFixed(2)}`, "Price"]}
        />
        <Area
          type="monotone"
          dataKey="v"
          stroke="oklch(0.78 0.13 170)"
          strokeWidth={2}
          fill="url(#pc)"
        />
      </AreaChart>
    </ResponsiveContainer>
  );
}

/**
 * Real-data variants of the charts above. Backed by GET /api/market/candles
 * (Twelve Data when TWELVE_DATA_API_KEY is configured server-side, honestly
 * labeled synthetic fallback otherwise -- see docs/ARCHITECTURE.md). Used
 * only in the watchlist, deliberately kept separate from PriceSpark/
 * PriceChart above: those track the paper-trading engine's own synthetic
 * prices, and showing two different numbers for the same symbol right next
 * to each other would be confusing, not just redundant.
 */
export function LivePriceSpark({
  symbol,
  height = 40,
  points = 40,
}: {
  symbol: string;
  height?: number;
  points?: number;
}) {
  const { data } = useQuery({
    queryKey: ["live-candles-spark", symbol, points],
    queryFn: () => marketApi.candles(symbol, "5min", points),
    refetchInterval: 20_000,
  });
  const candles = data ?? [];
  const first = candles[0]?.close ?? 0;
  const last = candles[candles.length - 1]?.close ?? 0;
  const up = last >= first;
  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart data={candles.map((c) => ({ ts: c.time, v: c.close }))}>
        <defs>
          <linearGradient id={`live-sp-${symbol}`} x1="0" y1="0" x2="0" y2="1">
            <stop
              offset="0%"
              stopColor={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
              stopOpacity={0.5}
            />
            <stop
              offset="100%"
              stopColor={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
              stopOpacity={0}
            />
          </linearGradient>
        </defs>
        <Area
          type="monotone"
          dataKey="v"
          stroke={up ? "oklch(0.78 0.16 155)" : "oklch(0.65 0.24 25)"}
          strokeWidth={1.5}
          fill={`url(#live-sp-${symbol})`}
        />
      </AreaChart>
    </ResponsiveContainer>
  );
}

export function LivePriceChart({
  symbol,
  height = 320,
  interval = "5min",
}: {
  symbol: string;
  height?: number;
  interval?: string;
}) {
  const { data } = useQuery({
    queryKey: ["live-candles-full", symbol, interval],
    queryFn: () => marketApi.candles(symbol, interval, 60),
    refetchInterval: 15_000,
  });
  const candles = data ?? [];

  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart
        data={candles.map((c) => ({
          ts: new Date(c.time).toLocaleTimeString("en-IN", { hour: "2-digit", minute: "2-digit" }),
          v: c.close,
        }))}
        margin={{ left: 8, right: 8, top: 8, bottom: 0 }}
      >
        <defs>
          <linearGradient id="live-pc" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0} />
          </linearGradient>
        </defs>
        <XAxis
          dataKey="ts"
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          interval={Math.max(1, Math.floor(candles.length / 6))}
        />
        <YAxis
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          domain={["auto", "auto"]}
          width={50}
        />
        <Tooltip
          contentStyle={{
            background: "oklch(0.21 0.013 260)",
            border: "1px solid oklch(1 0 0 / 12%)",
            borderRadius: 8,
            fontSize: 12,
          }}
          labelStyle={{ color: "oklch(0.66 0.02 260)" }}
          formatter={(v: number) => [`₹${v.toFixed(2)}`, "Price"]}
        />
        <Area
          type="monotone"
          dataKey="v"
          stroke="oklch(0.78 0.13 170)"
          strokeWidth={2}
          fill="url(#live-pc)"
        />
      </AreaChart>
    </ResponsiveContainer>
  );
}

/**
 * Motilal Oswal-backed chart for the Manual Trade page's NIFTY 50 universe
 * (see routes/_authenticated/app/trade.tsx). Deliberately separate from
 * LivePriceChart above: that one reads TwelveData/synthetic via
 * GET /api/market/candles, which doesn't carry NSE equities on its free
 * tier -- this reads real data via the connected broker instead
 * (GET /api/brokers/:id/candles), and requires a connectionId because MO
 * needs a completed per-user login for market data, not just an API key.
 */
export function MotilalPriceChart({
  connectionId,
  symbol,
  height = 320,
}: {
  connectionId: string;
  symbol: string;
  height?: number;
}) {
  const { data, isLoading, error } = useQuery({
    queryKey: ["motilal-candles", connectionId, symbol],
    queryFn: () => motilalApi.candles(connectionId, symbol, "1day", 60),
  });
  const candles = data ?? [];

  if (isLoading) {
    return (
      <div
        style={{ height }}
        className="flex items-center justify-center text-xs text-muted-foreground"
      >
        Loading chart…
      </div>
    );
  }
  if (error || candles.length === 0) {
    return (
      <div
        style={{ height }}
        className="flex items-center justify-center text-xs text-muted-foreground"
      >
        No chart data available yet for {symbol}.
      </div>
    );
  }

  return (
    <ResponsiveContainer width="100%" height={height}>
      <AreaChart
        data={candles.map((c) => ({
          ts: new Date(c.time).toLocaleDateString("en-IN"),
          v: c.close,
        }))}
        margin={{ left: 8, right: 8, top: 8, bottom: 0 }}
      >
        <defs>
          <linearGradient id="mo-pc" x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0.35} />
            <stop offset="100%" stopColor="oklch(0.78 0.13 170)" stopOpacity={0} />
          </linearGradient>
        </defs>
        <XAxis
          dataKey="ts"
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          interval={Math.max(1, Math.floor(candles.length / 6))}
        />
        <YAxis
          stroke="oklch(0.5 0.02 260)"
          fontSize={10}
          tickLine={false}
          axisLine={false}
          domain={["auto", "auto"]}
          width={50}
        />
        <Tooltip
          contentStyle={{
            background: "oklch(0.21 0.013 260)",
            border: "1px solid oklch(1 0 0 / 12%)",
            borderRadius: 8,
            fontSize: 12,
          }}
          labelStyle={{ color: "oklch(0.66 0.02 260)" }}
          formatter={(v: number) => [`₹${v.toFixed(2)}`, "Close"]}
        />
        <Area
          type="monotone"
          dataKey="v"
          stroke="oklch(0.78 0.13 170)"
          strokeWidth={2}
          fill="url(#mo-pc)"
        />
      </AreaChart>
    </ResponsiveContainer>
  );
}
