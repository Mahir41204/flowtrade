// The NIFTY 50 INDEX itself (a quote-only reference, never a tradeable
// instrument -- see isNifty50Index) is the one thing left here. The
// constituent list this file used to hardcode (NIFTY50_STOCKS/NIFTY50_ALL)
// is gone: trade.tsx now sources the real tradeable universe from
// GET /api/market/symbols (marketApi.symbols(), backed by
// marketdata.NSESymbols on the backend -- see that var's own doc comment for
// where the underlying NIFTY 500 list comes from), which has sector data
// this static list never did and can't drift out of sync with the backend.
export const NIFTY50_INDEX_SYMBOL = "NIFTY 50";

export function isNifty50Index(ticker: string): boolean {
  return ticker === NIFTY50_INDEX_SYMBOL;
}
