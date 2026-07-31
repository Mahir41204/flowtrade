export interface IBrokerProvider {
  name: string;
  connect(): Promise<{ token: string; expiresAt: number }>;
  disconnect(): Promise<void>;
  ping(): Promise<{ healthy: boolean; latencyMs: number }>;
}
