// Scope note: this client-side generator used to also back the real-looking
// charts on the Dashboard, Paper Trading, and Analytics pages -- it no
// longer does (see components/rf/charts.tsx's LivePriceChart/LivePriceSpark,
// which hit GET /api/market/* instead). Its only remaining legitimate
// consumer is lib/providers/broker/simulated.ts, for the 5 placeholder
// broker connections (Zerodha/Groww/Upstox/AngelOne/Dhan) that have no real
// backend to fetch a price from. Don't reach for this for anything a real
// user is meant to read as their actual data -- use marketApi instead.
import { NSE_SYMBOLS, getSymbol } from "@/lib/nse";
import type { Candle, IMarketDataProvider, Quote } from "./types";

// Deterministic PRNG for stable-looking charts
function mulberry32(seed: number) {
  return function () {
    seed |= 0;
    seed = (seed + 0x6d2b79f5) | 0;
    let t = seed;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

function hash(s: string): number {
  let h = 2166136261;
  for (let i = 0; i < s.length; i++) h = (h ^ s.charCodeAt(i)) * 16777619;
  return h >>> 0;
}

/**
 * Deterministic GBM price at a given ms timestamp, seeded per ticker.
 * Same (ticker, ts) always returns the same price — believable but stable.
 */
export function priceAt(ticker: string, ts: number): number {
  const sym = getSymbol(ticker);
  if (!sym) return 0;
  // Anchor to a fixed epoch (2024-01-01) so charts start from a known point
  const epoch = new Date("2024-01-01T00:00:00Z").getTime();
  const dt = Math.max(0, (ts - epoch) / (1000 * 60 * 60 * 24)); // days
  const yearFrac = dt / 252;
  // Regime shifts: 90-day sinusoids on drift + short-term mean-reverting noise
  const regime = Math.sin((dt / 90) * Math.PI * 2) * 0.4;
  const drift = sym.drift * (1 + regime);
  // Sum many small increments deterministically
  const rand = mulberry32(hash(ticker) ^ Math.floor(ts / (1000 * 60 * 5)));
  const steps = Math.min(2000, Math.max(1, Math.floor(dt * 4)));
  let logp = Math.log(sym.basePrice);
  const stepDays = dt / steps;
  const stepYear = stepDays / 252;
  const rand2 = mulberry32(hash(ticker));
  for (let i = 0; i < steps; i++) {
    // Box-Muller
    const u1 = Math.max(1e-9, rand2());
    const u2 = rand2();
    const z = Math.sqrt(-2 * Math.log(u1)) * Math.cos(2 * Math.PI * u2);
    logp += (drift - 0.5 * sym.vol * sym.vol) * stepYear + sym.vol * Math.sqrt(stepYear) * z;
  }
  // Micro-jitter based on 5-min bucket for live-feel movement
  const jitter = (rand() - 0.5) * sym.vol * 0.05;
  const price = Math.exp(logp) * (1 + jitter);
  return Math.max(1, price);
  void yearFrac;
}

export class SimulatedMarketFeed implements IMarketDataProvider {
  private listeners = new Set<(q: Quote) => void>();
  private lastPrices = new Map<string, number>();
  private lastPrevPrices = new Map<string, number>();
  private timer?: ReturnType<typeof setInterval>;

  constructor() {
    if (typeof window !== "undefined") {
      // seed prev prices as ~24h ago
      const dayAgo = Date.now() - 86400000;
      for (const s of NSE_SYMBOLS) this.lastPrevPrices.set(s.ticker, priceAt(s.ticker, dayAgo));
      this.timer = setInterval(() => this.tick(), 2000);
    }
  }

  private tick() {
    const now = Date.now();
    for (const s of NSE_SYMBOLS) {
      const p = priceAt(s.ticker, now);
      const prev = this.lastPrevPrices.get(s.ticker) ?? p;
      this.lastPrices.set(s.ticker, p);
      const q: Quote = {
        ticker: s.ticker,
        price: p,
        changePct: ((p - prev) / prev) * 100,
        ts: now,
      };
      this.listeners.forEach((cb) => cb(q));
    }
  }

  getQuote(ticker: string): Quote {
    const now = Date.now();
    const p = this.lastPrices.get(ticker) ?? priceAt(ticker, now);
    const prev = this.lastPrevPrices.get(ticker) ?? priceAt(ticker, now - 86400000);
    return { ticker, price: p, changePct: ((p - prev) / prev) * 100, ts: now };
  }

  getQuotes(tickers: string[]): Quote[] {
    return tickers.map((t) => this.getQuote(t));
  }

  getCandles(ticker: string, count: number, intervalMs: number): Candle[] {
    const now = Date.now();
    const out: Candle[] = [];
    for (let i = count - 1; i >= 0; i--) {
      const ts = now - i * intervalMs;
      const close = priceAt(ticker, ts);
      const open = priceAt(ticker, ts - intervalMs);
      const high = Math.max(open, close) * (1 + Math.random() * 0.003);
      const low = Math.min(open, close) * (1 - Math.random() * 0.003);
      out.push({ ts, open, high, low, close, volume: Math.floor(500000 + Math.random() * 500000) });
    }
    return out;
  }

  subscribe(cb: (q: Quote) => void): () => void {
    this.listeners.add(cb);
    return () => this.listeners.delete(cb);
  }
}

export const marketFeed = new SimulatedMarketFeed();
