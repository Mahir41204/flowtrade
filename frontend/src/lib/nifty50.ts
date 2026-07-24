// NIFTY 50 constituents, confirmed with the user as of Dec 2025 (NSE
// rebalances the index roughly every 6 months -- re-verify against
// nseindia.com/niftyindices.com if this ever looks stale).
export interface Nifty50Stock {
  ticker: string;
  name: string;
}

export const NIFTY50_INDEX_SYMBOL = "NIFTY 50";

export const NIFTY50_STOCKS: Nifty50Stock[] = [
  { ticker: "ADANIENT", name: "Adani Enterprises" },
  { ticker: "ADANIPORTS", name: "Adani Ports & SEZ" },
  { ticker: "APOLLOHOSP", name: "Apollo Hospitals" },
  { ticker: "ASIANPAINT", name: "Asian Paints" },
  { ticker: "AXISBANK", name: "Axis Bank" },
  { ticker: "BAJAJ-AUTO", name: "Bajaj Auto" },
  { ticker: "BAJFINANCE", name: "Bajaj Finance" },
  { ticker: "BAJAJFINSV", name: "Bajaj Finserv" },
  { ticker: "BEL", name: "Bharat Electronics" },
  { ticker: "BHARTIARTL", name: "Bharti Airtel" },
  { ticker: "CIPLA", name: "Cipla" },
  { ticker: "COALINDIA", name: "Coal India" },
  { ticker: "DRREDDY", name: "Dr. Reddy's Laboratories" },
  { ticker: "EICHERMOT", name: "Eicher Motors" },
  { ticker: "ETERNAL", name: "Eternal" },
  { ticker: "GRASIM", name: "Grasim Industries" },
  { ticker: "HCLTECH", name: "HCLTech" },
  { ticker: "HDFCBANK", name: "HDFC Bank" },
  { ticker: "HDFCLIFE", name: "HDFC Life" },
  { ticker: "HINDALCO", name: "Hindalco Industries" },
  { ticker: "HINDUNILVR", name: "Hindustan Unilever" },
  { ticker: "ICICIBANK", name: "ICICI Bank" },
  { ticker: "INDIGO", name: "IndiGo" },
  { ticker: "INFY", name: "Infosys" },
  { ticker: "ITC", name: "ITC" },
  { ticker: "JIOFIN", name: "Jio Financial Services" },
  { ticker: "JSWSTEEL", name: "JSW Steel" },
  { ticker: "KOTAKBANK", name: "Kotak Mahindra Bank" },
  { ticker: "LT", name: "Larsen & Toubro" },
  { ticker: "M&M", name: "Mahindra & Mahindra" },
  { ticker: "MARUTI", name: "Maruti Suzuki" },
  { ticker: "MAXHEALTH", name: "Max Healthcare" },
  { ticker: "NESTLEIND", name: "Nestle India" },
  { ticker: "NTPC", name: "NTPC" },
  { ticker: "ONGC", name: "Oil & Natural Gas Corp" },
  { ticker: "POWERGRID", name: "Power Grid Corp" },
  { ticker: "RELIANCE", name: "Reliance Industries" },
  { ticker: "SBILIFE", name: "SBI Life Insurance" },
  { ticker: "SHRIRAMFIN", name: "Shriram Finance" },
  { ticker: "SBIN", name: "State Bank of India" },
  { ticker: "SUNPHARMA", name: "Sun Pharma" },
  { ticker: "TCS", name: "Tata Consultancy Services" },
  { ticker: "TATACONSUM", name: "Tata Consumer Products" },
  { ticker: "TMPV", name: "Tata Motors Passenger Vehicles" },
  { ticker: "TATASTEEL", name: "Tata Steel" },
  { ticker: "TECHM", name: "Tech Mahindra" },
  { ticker: "TITAN", name: "Titan Company" },
  { ticker: "TRENT", name: "Trent" },
  { ticker: "ULTRACEMCO", name: "UltraTech Cement" },
  { ticker: "WIPRO", name: "Wipro" },
];

/** The full 51-option tradeable/quotable universe for the Manual Trade page:
 * the index itself (reference/quote only, no order panel) plus all 50
 * constituent stocks (fully tradeable). */
export const NIFTY50_ALL: Nifty50Stock[] = [
  { ticker: NIFTY50_INDEX_SYMBOL, name: "Nifty 50 Index" },
  ...NIFTY50_STOCKS,
];

export function isNifty50Index(ticker: string): boolean {
  return ticker === NIFTY50_INDEX_SYMBOL;
}
