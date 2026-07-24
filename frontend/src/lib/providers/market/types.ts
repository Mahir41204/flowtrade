export interface Quote {
  ticker: string;
  price: number;
  changePct: number;
  ts: number;
}

export interface Candle {
  ts: number;
  open: number;
  high: number;
  low: number;
  close: number;
  volume: number;
}

export interface IMarketDataProvider {
  getQuote(ticker: string): Quote;
  getQuotes(tickers: string[]): Quote[];
  getCandles(ticker: string, count: number, intervalMs: number): Candle[];
  subscribe(cb: (quote: Quote) => void): () => void;
}
