import { marketFeed } from "@/lib/providers/market/simulated";
import type { IBrokerProvider, OrderResult, PlaceOrderInput } from "./types";

export class SimulatedBroker implements IBrokerProvider {
  constructor(public name: string) {}

  async connect() {
    await delay(600);
    return { token: `sim_${crypto.randomUUID()}`, expiresAt: Date.now() + 86400_000 };
  }
  async disconnect() {
    await delay(200);
  }
  async ping() {
    await delay(50 + Math.random() * 100);
    return { healthy: Math.random() > 0.02, latencyMs: Math.floor(30 + Math.random() * 90) };
  }
  async placeOrder(input: PlaceOrderInput): Promise<OrderResult> {
    await delay(80 + Math.random() * 220);
    const quote = marketFeed.getQuote(input.symbol);
    if (!quote.price) {
      return {
        brokerOrderId: crypto.randomUUID(),
        status: "rejected",
        filledQty: 0,
        avgPrice: 0,
        reason: "Unknown symbol",
      };
    }
    // Simulate rare rejections
    if (Math.random() < 0.02) {
      return {
        brokerOrderId: crypto.randomUUID(),
        status: "rejected",
        filledQty: 0,
        avgPrice: 0,
        reason: "Broker declined (insufficient margin)",
      };
    }
    let fillPrice = quote.price;
    if (input.type === "limit" && input.limitPrice) {
      if (input.side === "buy" && quote.price > input.limitPrice) {
        return {
          brokerOrderId: crypto.randomUUID(),
          status: "pending",
          filledQty: 0,
          avgPrice: 0,
          reason: "Waiting for limit",
        };
      }
      if (input.side === "sell" && quote.price < input.limitPrice) {
        return {
          brokerOrderId: crypto.randomUUID(),
          status: "pending",
          filledQty: 0,
          avgPrice: 0,
          reason: "Waiting for limit",
        };
      }
      fillPrice = input.limitPrice;
    }
    // Slippage
    const slip = (Math.random() - 0.5) * 0.001;
    fillPrice = fillPrice * (1 + slip);
    return {
      brokerOrderId: crypto.randomUUID(),
      status: "filled",
      filledQty: input.qty,
      avgPrice: fillPrice,
    };
  }
}

function delay(ms: number) {
  return new Promise((r) => setTimeout(r, ms));
}

export type BrokerKind = "zerodha" | "groww" | "upstox" | "angelone" | "dhan";

export const SIMULATED_BROKERS: Record<BrokerKind, string> = {
  zerodha: "Zerodha",
  groww: "Groww",
  upstox: "Upstox",
  angelone: "Angel One",
  dhan: "Dhan",
};

export function brokerFor(kind: string): IBrokerProvider {
  return new SimulatedBroker(SIMULATED_BROKERS[kind as BrokerKind] ?? kind);
}
