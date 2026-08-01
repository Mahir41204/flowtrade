import type { IBrokerProvider } from "./types";

// Backs the placeholder "Connect a broker" flow for the four disclosed-
// simulated connections (Zerodha/Groww/AngelOne/Dhan) on the Brokers page --
// Upstox moved out of this list 2026-08-01 once it got a real adapter (see
// internal/broker/upstox and brokers.tsx's own Upstox section). There's no
// real backend for any of the four remaining ones, so connect/disconnect/
// ping are simulated outright. Placing orders through one of these was never
// wired up anywhere in the app (Manual Trade only ever routes through a real
// broker.Broker adapter or FlowTrade's own paper ledger -- see
// api/handlers/manual_trade.go), so this used to also carry a placeOrder
// simulation and its own client-side price generator
// (lib/providers/market/simulated.ts) purely to have something to call from
// a method nothing ever called.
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
}

function delay(ms: number) {
  return new Promise((r) => setTimeout(r, ms));
}

export type BrokerKind = "zerodha" | "groww" | "angelone" | "dhan";

export const SIMULATED_BROKERS: Record<BrokerKind, string> = {
  zerodha: "Zerodha",
  groww: "Groww",
  angelone: "Angel One",
  dhan: "Dhan",
};

export function brokerFor(kind: string): IBrokerProvider {
  return new SimulatedBroker(SIMULATED_BROKERS[kind as BrokerKind] ?? kind);
}
