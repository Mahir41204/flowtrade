export interface PlaceOrderInput {
  symbol: string;
  side: "buy" | "sell";
  qty: number;
  type: "market" | "limit" | "stop";
  limitPrice?: number;
  stopPrice?: number;
}

export interface OrderResult {
  brokerOrderId: string;
  status: "filled" | "rejected" | "pending" | "partial";
  filledQty: number;
  avgPrice: number;
  reason?: string;
}

export interface IBrokerProvider {
  name: string;
  connect(): Promise<{ token: string; expiresAt: number }>;
  disconnect(): Promise<void>;
  ping(): Promise<{ healthy: boolean; latencyMs: number }>;
  placeOrder(input: PlaceOrderInput): Promise<OrderResult>;
}
