package marketdata

import (
	"math"
	"time"
)

type Symbol struct {
	Ticker    string
	Name      string
	Sector    string
	BasePrice float64
	Vol       float64 // annualized vol as fraction
	Drift     float64 // annual drift
	// IsETF marks a fund/proxy instrument rather than an individual company
	// -- currently just GOLDBEES below. fundamentals.go's init() reads this
	// to skip generating fake company financials (EBIT, book value, ...)
	// for something that has none; Magic Formula and Piotroski F-Score
	// already abstain on any symbol absent from FundamentalsMap, so this is
	// the one flag that keeps both correctly out of an ETF's candidate set
	// without hardcoding a symbol or sector exclusion in each strategy.
	IsETF bool
}

// NSESymbols is the tradable NSE universe: every real NIFTY 500 constituent
// (expanded 2026-08-01 from the original NIFTY 50 -- see the 450-entry block
// below for provenance), sourced from NSE's own published index sheet, not
// hand-maintained -- re-derive from
// archives.nseindia.com/content/indices/ind_nifty500list.csv if this ever
// looks stale (NSE rebalances roughly every 6 months). There is no frontend
// copy to keep in sync anymore: frontend/src/lib/nifty50.ts used to hardcode
// a duplicate list, but trade.tsx now reads the tradeable universe from
// GET /api/market/symbols, which is this var, live. PLUS GOLDBEES,
// a real NSE-listed Gold ETF that isn't a NIFTY 500 constituent but is added
// here so gold is a first-class, watchlist-able, strategy-tradable
// instrument rather than something only reachable via the two allocation
// strategies (Permanent Portfolio, Dual Momentum GEM) that already touch it
// as a fixed asset-class sleeve (see marketdata.AssetGold in assets.go --
// same underlying ETF, same ticker string, kept as a SEPARATE concept:
// AssetGold's Key exists for those two strategies' fixed-weight sleeve
// logic, this NSESymbols entry is what makes GOLDBEES reachable by every
// OTHER per-stock strategy through the normal watchlist/ResolveUniverse
// path). See engine.buildUniverseCandles for how the candle-loading paths
// for these two concepts are kept from stepping on each other despite
// sharing a ticker, and engine/strategies.go's inUniverse helper for why
// the exit-cleanup logic in the per-stock strategies had to change
// alongside this rather than silently inheriting AssetGold's "never auto-
// exit" treatment.
//
// BasePrice/Vol/Drift only feed the synthetic fallback generator (see
// GetCandles/PriceAt below) for the brief window before the marketfeed
// collector (internal/marketfeed) has real bars for a symbol -- they're
// deliberately approximate, not a claim of current market price.
var NSESymbols = []Symbol{
	{Ticker: "ADANIENT", Name: "Adani Enterprises", Sector: "Conglomerate", BasePrice: 2980, Vol: 0.42, Drift: 0.15},
	{Ticker: "ADANIPORTS", Name: "Adani Ports & SEZ", Sector: "Infrastructure", BasePrice: 1350, Vol: 0.30, Drift: 0.13},
	{Ticker: "APOLLOHOSP", Name: "Apollo Hospitals", Sector: "Healthcare", BasePrice: 7100, Vol: 0.24, Drift: 0.12},
	{Ticker: "ASIANPAINT", Name: "Asian Paints", Sector: "Consumer", BasePrice: 2870, Vol: 0.22, Drift: 0.06},
	{Ticker: "AXISBANK", Name: "Axis Bank", Sector: "Financials", BasePrice: 1160, Vol: 0.26, Drift: 0.10},
	{Ticker: "BAJAJ-AUTO", Name: "Bajaj Auto", Sector: "Auto", BasePrice: 9000, Vol: 0.26, Drift: 0.12},
	{Ticker: "BAJFINANCE", Name: "Bajaj Finance", Sector: "Financials", BasePrice: 7180, Vol: 0.28, Drift: 0.09},
	{Ticker: "BAJAJFINSV", Name: "Bajaj Finserv", Sector: "Financials", BasePrice: 1950, Vol: 0.26, Drift: 0.10},
	{Ticker: "BEL", Name: "Bharat Electronics", Sector: "Industrials", BasePrice: 310, Vol: 0.30, Drift: 0.16},
	{Ticker: "BHARTIARTL", Name: "Bharti Airtel", Sector: "Telecom", BasePrice: 1560, Vol: 0.24, Drift: 0.15},
	{Ticker: "CIPLA", Name: "Cipla", Sector: "Pharma", BasePrice: 1500, Vol: 0.22, Drift: 0.09},
	{Ticker: "COALINDIA", Name: "Coal India", Sector: "Energy", BasePrice: 415, Vol: 0.28, Drift: 0.10},
	{Ticker: "DRREDDY", Name: "Dr. Reddy's Laboratories", Sector: "Pharma", BasePrice: 1250, Vol: 0.24, Drift: 0.09},
	{Ticker: "EICHERMOT", Name: "Eicher Motors", Sector: "Auto", BasePrice: 4900, Vol: 0.26, Drift: 0.12},
	{Ticker: "ETERNAL", Name: "Eternal", Sector: "Consumer Internet", BasePrice: 260, Vol: 0.40, Drift: 0.18},
	{Ticker: "GRASIM", Name: "Grasim Industries", Sector: "Materials", BasePrice: 2600, Vol: 0.24, Drift: 0.11},
	{Ticker: "HCLTECH", Name: "HCL Technologies", Sector: "IT", BasePrice: 1620, Vol: 0.24, Drift: 0.10},
	{Ticker: "HDFCBANK", Name: "HDFC Bank", Sector: "Financials", BasePrice: 1620, Vol: 0.20, Drift: 0.10},
	{Ticker: "HDFCLIFE", Name: "HDFC Life Insurance", Sector: "Financials", BasePrice: 685, Vol: 0.24, Drift: 0.09},
	{Ticker: "HINDALCO", Name: "Hindalco Industries", Sector: "Materials", BasePrice: 650, Vol: 0.30, Drift: 0.12},
	{Ticker: "HINDUNILVR", Name: "Hindustan Unilever", Sector: "FMCG", BasePrice: 2400, Vol: 0.18, Drift: 0.07},
	{Ticker: "ICICIBANK", Name: "ICICI Bank", Sector: "Financials", BasePrice: 1240, Vol: 0.22, Drift: 0.14},
	{Ticker: "INDIGO", Name: "IndiGo", Sector: "Aviation", BasePrice: 4200, Vol: 0.32, Drift: 0.13},
	{Ticker: "INFY", Name: "Infosys", Sector: "IT", BasePrice: 1780, Vol: 0.24, Drift: 0.08},
	{Ticker: "ITC", Name: "ITC Ltd.", Sector: "FMCG", BasePrice: 460, Vol: 0.18, Drift: 0.09},
	{Ticker: "JIOFIN", Name: "Jio Financial Services", Sector: "Financials", BasePrice: 330, Vol: 0.32, Drift: 0.10},
	{Ticker: "JSWSTEEL", Name: "JSW Steel", Sector: "Materials", BasePrice: 940, Vol: 0.32, Drift: 0.10},
	{Ticker: "KOTAKBANK", Name: "Kotak Mahindra Bank", Sector: "Financials", BasePrice: 1780, Vol: 0.22, Drift: 0.08},
	{Ticker: "LT", Name: "Larsen & Toubro", Sector: "Industrials", BasePrice: 3650, Vol: 0.26, Drift: 0.13},
	{Ticker: "M&M", Name: "Mahindra & Mahindra", Sector: "Auto", BasePrice: 2900, Vol: 0.28, Drift: 0.13},
	{Ticker: "MARUTI", Name: "Maruti Suzuki", Sector: "Auto", BasePrice: 12400, Vol: 0.28, Drift: 0.11},
	{Ticker: "MAXHEALTH", Name: "Max Healthcare", Sector: "Healthcare", BasePrice: 1100, Vol: 0.26, Drift: 0.14},
	{Ticker: "NESTLEIND", Name: "Nestle India", Sector: "FMCG", BasePrice: 2380, Vol: 0.18, Drift: 0.08},
	{Ticker: "NTPC", Name: "NTPC", Sector: "Utilities", BasePrice: 360, Vol: 0.24, Drift: 0.11},
	{Ticker: "ONGC", Name: "Oil & Natural Gas Corp", Sector: "Energy", BasePrice: 275, Vol: 0.30, Drift: 0.10},
	{Ticker: "POWERGRID", Name: "Power Grid Corp", Sector: "Utilities", BasePrice: 320, Vol: 0.22, Drift: 0.09},
	{Ticker: "RELIANCE", Name: "Reliance Industries", Sector: "Energy", BasePrice: 2890, Vol: 0.24, Drift: 0.11},
	{Ticker: "SBILIFE", Name: "SBI Life Insurance", Sector: "Financials", BasePrice: 1600, Vol: 0.22, Drift: 0.10},
	{Ticker: "SHRIRAMFIN", Name: "Shriram Finance", Sector: "Financials", BasePrice: 630, Vol: 0.28, Drift: 0.11},
	{Ticker: "SBIN", Name: "State Bank of India", Sector: "Financials", BasePrice: 820, Vol: 0.28, Drift: 0.12},
	{Ticker: "SUNPHARMA", Name: "Sun Pharma", Sector: "Pharma", BasePrice: 1720, Vol: 0.24, Drift: 0.11},
	{Ticker: "TCS", Name: "Tata Consultancy Services", Sector: "IT", BasePrice: 3980, Vol: 0.22, Drift: 0.09},
	{Ticker: "TATACONSUM", Name: "Tata Consumer Products", Sector: "FMCG", BasePrice: 1000, Vol: 0.24, Drift: 0.11},
	{Ticker: "TMPV", Name: "Tata Motors Passenger Vehicles", Sector: "Auto", BasePrice: 600, Vol: 0.34, Drift: 0.14},
	{Ticker: "TATASTEEL", Name: "Tata Steel", Sector: "Materials", BasePrice: 148, Vol: 0.34, Drift: 0.08},
	{Ticker: "TECHM", Name: "Tech Mahindra", Sector: "IT", BasePrice: 1600, Vol: 0.26, Drift: 0.09},
	{Ticker: "TITAN", Name: "Titan Company", Sector: "Consumer", BasePrice: 3420, Vol: 0.28, Drift: 0.14},
	{Ticker: "TRENT", Name: "Trent", Sector: "Consumer", BasePrice: 5500, Vol: 0.36, Drift: 0.20},
	{Ticker: "ULTRACEMCO", Name: "UltraTech Cement", Sector: "Materials", BasePrice: 11200, Vol: 0.24, Drift: 0.12},
	{Ticker: "WIPRO", Name: "Wipro", Sector: "IT", BasePrice: 540, Vol: 0.26, Drift: 0.06},

	// The remaining 450 NIFTY 500 constituents beyond the NIFTY 50 core above --
	// generated from NSE's official archives.nseindia.com/content/indices/ind_nifty500list.csv
	// (fetched 2026-08-01). BasePrice/Vol/Drift are sector-bucketed synthetic-fallback
	// defaults (see this var's doc comment -- real bars from the marketfeed collector
	// supersede these within the first deep-backfill cycle after boot), not researched
	// per-company figures; re-derive from the same CSV if this ever needs regenerating.
	{Ticker: "360ONE", Name: "360 ONE WAM Ltd", Sector: "Financials", BasePrice: 1495.04, Vol: 0.173, Drift: 0.084},
	{Ticker: "3MINDIA", Name: "3M India Ltd", Sector: "Conglomerate", BasePrice: 1270.8, Vol: 0.257, Drift: 0.07},
	{Ticker: "ABB", Name: "ABB India Ltd", Sector: "Industrials", BasePrice: 944.64, Vol: 0.258, Drift: 0.121},
	{Ticker: "ACC", Name: "ACC Ltd", Sector: "Materials", BasePrice: 2105.1, Vol: 0.177, Drift: 0.086},
	{Ticker: "ACMESOLAR", Name: "ACME Solar Holdings Ltd", Sector: "Utilities", BasePrice: 438.96, Vol: 0.263, Drift: 0.091},
	{Ticker: "AIAENG", Name: "AIA Engineering Ltd", Sector: "Industrials", BasePrice: 2046, Vol: 0.233, Drift: 0.101},
	{Ticker: "APLAPOLLO", Name: "APL Apollo Tubes Ltd", Sector: "Industrials", BasePrice: 1454.76, Vol: 0.275, Drift: 0.133},
	{Ticker: "AUBANK", Name: "AU Small Finance Bank Ltd", Sector: "Financials", BasePrice: 1504.4, Vol: 0.196, Drift: 0.06},
	{Ticker: "AWL", Name: "AWL Agri Business Ltd", Sector: "FMCG", BasePrice: 1366.05, Vol: 0.173, Drift: 0.074},
	{Ticker: "AADHARHFC", Name: "Aadhar Housing Finance Ltd", Sector: "Financials", BasePrice: 1419.12, Vol: 0.21, Drift: 0.081},
	{Ticker: "AARTIIND", Name: "Aarti Industries Ltd", Sector: "Materials", BasePrice: 930.32, Vol: 0.308, Drift: 0.11},
	{Ticker: "AAVAS", Name: "Aavas Financiers Ltd", Sector: "Financials", BasePrice: 761.84, Vol: 0.155, Drift: 0.086},
	{Ticker: "ABBOTINDIA", Name: "Abbott India Ltd", Sector: "Healthcare", BasePrice: 1397.04, Vol: 0.233, Drift: 0.094},
	{Ticker: "ACE", Name: "Action Construction Equipment Ltd", Sector: "Industrials", BasePrice: 2130.24, Vol: 0.252, Drift: 0.146},
	{Ticker: "ACUTAAS", Name: "Acutaas Chemicals Ltd", Sector: "Healthcare", BasePrice: 1223.88, Vol: 0.23, Drift: 0.117},
	{Ticker: "ADANIENSOL", Name: "Adani Energy Solutions Ltd", Sector: "Utilities", BasePrice: 356.67, Vol: 0.225, Drift: 0.126},
	{Ticker: "ADANIGREEN", Name: "Adani Green Energy Ltd", Sector: "Utilities", BasePrice: 378.51, Vol: 0.167, Drift: 0.059},
	{Ticker: "ADANIPOWER", Name: "Adani Power Ltd", Sector: "Utilities", BasePrice: 221.73, Vol: 0.251, Drift: 0.102},
	{Ticker: "ATGL", Name: "Adani Total Gas Ltd", Sector: "Energy", BasePrice: 936.35, Vol: 0.223, Drift: 0.074},
	{Ticker: "ABCAPITAL", Name: "Aditya Birla Capital Ltd", Sector: "Financials", BasePrice: 1463.84, Vol: 0.256, Drift: 0.095},
	{Ticker: "ABFRL", Name: "Aditya Birla Fashion and Retail Ltd", Sector: "Consumer", BasePrice: 507.04, Vol: 0.259, Drift: 0.095},
	{Ticker: "ABLBL", Name: "Aditya Birla Lifestyle Brands Ltd", Sector: "Consumer", BasePrice: 941.76, Vol: 0.31, Drift: 0.156},
	{Ticker: "ABREL", Name: "Aditya Birla Real Estate Ltd", Sector: "Real Estate", BasePrice: 654.25, Vol: 0.353, Drift: 0.133},
	{Ticker: "ABSLAMC", Name: "Aditya Birla Sun Life AMC Ltd", Sector: "Financials", BasePrice: 879.36, Vol: 0.233, Drift: 0.126},
	{Ticker: "CPPLUS", Name: "Aditya Infotech Ltd", Sector: "Industrials", BasePrice: 1684.08, Vol: 0.203, Drift: 0.1},
	{Ticker: "AEGISLOG", Name: "Aegis Logistics Ltd", Sector: "Energy", BasePrice: 303.9, Vol: 0.258, Drift: 0.101},
	{Ticker: "AEGISVOPAK", Name: "Aegis Vopak Terminals Ltd", Sector: "Energy", BasePrice: 363.05, Vol: 0.213, Drift: 0.08},
	{Ticker: "AFCONS", Name: "Afcons Infrastructure Ltd", Sector: "Industrials", BasePrice: 905.15, Vol: 0.325, Drift: 0.136},
	{Ticker: "AFFLE", Name: "Affle 3i Ltd", Sector: "IT", BasePrice: 1327.05, Vol: 0.155, Drift: 0.06},
	{Ticker: "AJANTPHARM", Name: "Ajanta Pharmaceuticals Ltd", Sector: "Healthcare", BasePrice: 986.76, Vol: 0.247, Drift: 0.09},
	{Ticker: "ALKEM", Name: "Alkem Laboratories Ltd", Sector: "Healthcare", BasePrice: 2222.28, Vol: 0.177, Drift: 0.076},
	{Ticker: "ABDL", Name: "Allied Blenders and Distillers Ltd", Sector: "FMCG", BasePrice: 1637.1, Vol: 0.137, Drift: 0.048},
	{Ticker: "ARE&M", Name: "Amara Raja Energy & Mobility Ltd", Sector: "Auto", BasePrice: 1251, Vol: 0.212, Drift: 0.062},
	{Ticker: "AMBER", Name: "Amber Enterprises India Ltd", Sector: "Consumer", BasePrice: 2475.6, Vol: 0.28, Drift: 0.138},
	{Ticker: "AMBUJACEM", Name: "Ambuja Cements Ltd", Sector: "Materials", BasePrice: 2393.7, Vol: 0.191, Drift: 0.06},
	{Ticker: "ANANDRATHI", Name: "Anand Rathi Wealth Ltd", Sector: "Financials", BasePrice: 1017.68, Vol: 0.166, Drift: 0.084},
	{Ticker: "ANANTRAJ", Name: "Anant Raj Ltd", Sector: "Real Estate", BasePrice: 497.6, Vol: 0.321, Drift: 0.098},
	{Ticker: "ANGELONE", Name: "Angel One Ltd", Sector: "Financials", BasePrice: 1064.48, Vol: 0.248, Drift: 0.118},
	{Ticker: "ANTHEM", Name: "Anthem Biosciences Ltd", Sector: "Healthcare", BasePrice: 1905.6, Vol: 0.23, Drift: 0.104},
	{Ticker: "ANURAS", Name: "Anupam Rasayan India Ltd", Sector: "Materials", BasePrice: 1055.12, Vol: 0.197, Drift: 0.05},
	{Ticker: "APARINDS", Name: "Apar Industries Ltd", Sector: "Industrials", BasePrice: 1358.04, Vol: 0.293, Drift: 0.122},
	{Ticker: "APOLLOTYRE", Name: "Apollo Tyres Ltd", Sector: "Auto", BasePrice: 2842.2, Vol: 0.204, Drift: 0.086},
	{Ticker: "APTUS", Name: "Aptus Value Housing Finance India Ltd", Sector: "Financials", BasePrice: 1457.6, Vol: 0.163, Drift: 0.056},
	{Ticker: "ASAHIINDIA", Name: "Asahi India Glass Ltd", Sector: "Auto", BasePrice: 2378.1, Vol: 0.223, Drift: 0.091},
	{Ticker: "ASHOKLEY", Name: "Ashok Leyland Ltd", Sector: "Industrials", BasePrice: 1588.92, Vol: 0.254, Drift: 0.112},
	{Ticker: "ASTERDM", Name: "Aster DM Quality Care Ltd", Sector: "Healthcare", BasePrice: 1348.68, Vol: 0.146, Drift: 0.061},
	{Ticker: "ASTRAL", Name: "Astral Ltd", Sector: "Industrials", BasePrice: 1303.44, Vol: 0.246, Drift: 0.08},
	{Ticker: "ATHERENERG", Name: "Ather Energy Ltd", Sector: "Auto", BasePrice: 2132.4, Vol: 0.297, Drift: 0.1},
	{Ticker: "ATUL", Name: "Atul Ltd", Sector: "Materials", BasePrice: 1138.32, Vol: 0.284, Drift: 0.094},
	{Ticker: "AUROPHARMA", Name: "Aurobindo Pharma Ltd", Sector: "Healthcare", BasePrice: 2212.92, Vol: 0.174, Drift: 0.072},
	{Ticker: "AIIL", Name: "Authum Investment & Infrastructure Ltd", Sector: "Financials", BasePrice: 673.44, Vol: 0.207, Drift: 0.066},
	{Ticker: "DMART", Name: "Avenue Supermarts Ltd", Sector: "Consumer", BasePrice: 1452.4, Vol: 0.317, Drift: 0.128},
	{Ticker: "BEML", Name: "BEML Ltd", Sector: "Industrials", BasePrice: 996.12, Vol: 0.221, Drift: 0.079},
	{Ticker: "BLS", Name: "BLS International Services Ltd", Sector: "Consumer", BasePrice: 995.84, Vol: 0.231, Drift: 0.1},
	{Ticker: "BSE", Name: "BSE Ltd", Sector: "Financials", BasePrice: 1491.92, Vol: 0.17, Drift: 0.06},
	{Ticker: "BAJAJHLDNG", Name: "Bajaj Holdings & Investment Ltd", Sector: "Financials", BasePrice: 1237.12, Vol: 0.203, Drift: 0.056},
	{Ticker: "BAJAJHFL", Name: "Bajaj Housing Finance Ltd", Sector: "Financials", BasePrice: 755.6, Vol: 0.16, Drift: 0.087},
	{Ticker: "BALKRISIND", Name: "Balkrishna Industries Ltd", Sector: "Auto", BasePrice: 2339.1, Vol: 0.215, Drift: 0.093},
	{Ticker: "BALRAMCHIN", Name: "Balrampur Chini Mills Ltd", Sector: "FMCG", BasePrice: 1009.2, Vol: 0.136, Drift: 0.021},
	{Ticker: "BANDHANBNK", Name: "Bandhan Bank Ltd", Sector: "Financials", BasePrice: 586.08, Vol: 0.191, Drift: 0.063},
	{Ticker: "BANKBARODA", Name: "Bank of Baroda", Sector: "Financials", BasePrice: 1027.04, Vol: 0.256, Drift: 0.1},
	{Ticker: "BANKINDIA", Name: "Bank of India", Sector: "Financials", BasePrice: 1068.64, Vol: 0.166, Drift: 0.085},
	{Ticker: "MAHABANK", Name: "Bank of Maharashtra", Sector: "Financials", BasePrice: 1318.24, Vol: 0.2, Drift: 0.088},
	{Ticker: "BATAINDIA", Name: "Bata India Ltd", Sector: "Consumer", BasePrice: 1527.9, Vol: 0.192, Drift: 0.095},
	{Ticker: "BAYERCROP", Name: "Bayer Cropscience Ltd", Sector: "Materials", BasePrice: 706.72, Vol: 0.197, Drift: 0.068},
	{Ticker: "BELRISE", Name: "Belrise Industries Ltd", Sector: "Auto", BasePrice: 1229.55, Vol: 0.225, Drift: 0.091},
	{Ticker: "BERGEPAINT", Name: "Berger Paints India Ltd", Sector: "Consumer", BasePrice: 1910.1, Vol: 0.264, Drift: 0.128},
	{Ticker: "BDL", Name: "Bharat Dynamics Ltd", Sector: "Industrials", BasePrice: 1089.72, Vol: 0.246, Drift: 0.104},
	{Ticker: "BHARATFORG", Name: "Bharat Forge Ltd", Sector: "Auto", BasePrice: 1892.55, Vol: 0.238, Drift: 0.097},
	{Ticker: "BHEL", Name: "Bharat Heavy Electricals Ltd", Sector: "Industrials", BasePrice: 1578, Vol: 0.309, Drift: 0.12},
	{Ticker: "BPCL", Name: "Bharat Petroleum Corporation Ltd", Sector: "Energy", BasePrice: 565.2, Vol: 0.309, Drift: 0.088},
	{Ticker: "BHARTIHEXA", Name: "Bharti Hexacom Ltd", Sector: "Telecom", BasePrice: 558, Vol: 0.223, Drift: 0.09},
	{Ticker: "BIKAJI", Name: "Bikaji Foods International Ltd", Sector: "FMCG", BasePrice: 2477.55, Vol: 0.131, Drift: 0.059},
	{Ticker: "GROWW", Name: "Billionbrains Garage Ventures Ltd", Sector: "Financials", BasePrice: 728.56, Vol: 0.205, Drift: 0.067},
	{Ticker: "BIOCON", Name: "Biocon Ltd", Sector: "Healthcare", BasePrice: 2116.2, Vol: 0.191, Drift: 0.091},
	{Ticker: "BSOFT", Name: "Birlasoft Ltd", Sector: "IT", BasePrice: 1518.15, Vol: 0.204, Drift: 0.06},
	{Ticker: "BLUEDART", Name: "Blue Dart Express Ltd", Sector: "Services", BasePrice: 1104, Vol: 0.237, Drift: 0.089},
	{Ticker: "BLUEJET", Name: "Blue Jet Healthcare Ltd", Sector: "Healthcare", BasePrice: 1637.28, Vol: 0.19, Drift: 0.097},
	{Ticker: "BLUESTARCO", Name: "Blue Star Ltd", Sector: "Consumer", BasePrice: 1015.05, Vol: 0.252, Drift: 0.1},
	{Ticker: "BBTC", Name: "Bombay Burmah Trading Corporation Ltd", Sector: "FMCG", BasePrice: 2132.4, Vol: 0.155, Drift: 0.093},
	{Ticker: "BOSCHLTD", Name: "Bosch Ltd", Sector: "Auto", BasePrice: 1851.6, Vol: 0.197, Drift: 0.089},
	{Ticker: "FIRSTCRY", Name: "Brainbees Solutions Ltd", Sector: "Consumer", BasePrice: 845.04, Vol: 0.251, Drift: 0.096},
	{Ticker: "BRIGADE", Name: "Brigade Enterprises Ltd", Sector: "Real Estate", BasePrice: 447.55, Vol: 0.358, Drift: 0.116},
	{Ticker: "BRITANNIA", Name: "Britannia Industries Ltd", Sector: "FMCG", BasePrice: 1003.35, Vol: 0.104, Drift: 0.056},
	{Ticker: "MAPMYINDIA", Name: "C.E. Info Systems Ltd", Sector: "IT", BasePrice: 1223.7, Vol: 0.179, Drift: 0.054},
	{Ticker: "CCL", Name: "CCL Products (I) Ltd", Sector: "FMCG", BasePrice: 1096.95, Vol: 0.159, Drift: 0.07},
	{Ticker: "CESC", Name: "CESC Ltd", Sector: "Utilities", BasePrice: 480.69, Vol: 0.185, Drift: 0.058},
	{Ticker: "CGPOWER", Name: "CG Power and Industrial Solutions Ltd", Sector: "Industrials", BasePrice: 2255.04, Vol: 0.264, Drift: 0.136},
	{Ticker: "CIEINDIA", Name: "CIE Automotive India Ltd", Sector: "Auto", BasePrice: 2442.45, Vol: 0.293, Drift: 0.103},
	{Ticker: "CRISIL", Name: "CRISIL Ltd", Sector: "Financials", BasePrice: 1042.64, Vol: 0.182, Drift: 0.076},
	{Ticker: "CANFINHOME", Name: "Can Fin Homes Ltd", Sector: "Financials", BasePrice: 967.76, Vol: 0.217, Drift: 0.114},
	{Ticker: "CANBK", Name: "Canara Bank", Sector: "Financials", BasePrice: 1505.44, Vol: 0.223, Drift: 0.104},
	{Ticker: "CANHLIFE", Name: "Canara HSBC Life Insurance Company Ltd", Sector: "Financials", BasePrice: 1142.48, Vol: 0.261, Drift: 0.119},
	{Ticker: "CAPLIPOINT", Name: "Caplin Point Laboratories Ltd", Sector: "Healthcare", BasePrice: 2008.56, Vol: 0.131, Drift: 0.061},
	{Ticker: "CGCL", Name: "Capri Global Capital Ltd", Sector: "Financials", BasePrice: 737.92, Vol: 0.257, Drift: 0.12},
	{Ticker: "CARBORUNIV", Name: "Carborundum Universal Ltd", Sector: "Industrials", BasePrice: 1256.64, Vol: 0.226, Drift: 0.103},
	{Ticker: "CARTRADE", Name: "Cartrade Tech Ltd", Sector: "Consumer", BasePrice: 485.2, Vol: 0.328, Drift: 0.125},
	{Ticker: "CASTROLIND", Name: "Castrol India Ltd", Sector: "Energy", BasePrice: 419.6, Vol: 0.268, Drift: 0.102},
	{Ticker: "CEATLTD", Name: "Ceat Ltd", Sector: "Auto", BasePrice: 1875, Vol: 0.253, Drift: 0.116},
	{Ticker: "CEMPRO", Name: "Cemindia Projects Ltd", Sector: "Industrials", BasePrice: 821.95, Vol: 0.295, Drift: 0.102},
	{Ticker: "CENTRALBK", Name: "Central Bank of India", Sector: "Financials", BasePrice: 1338, Vol: 0.255, Drift: 0.099},
	{Ticker: "CDSL", Name: "Central Depository Services (India) Ltd", Sector: "Financials", BasePrice: 1075.92, Vol: 0.188, Drift: 0.056},
	{Ticker: "CHALET", Name: "Chalet Hotels Ltd", Sector: "Consumer", BasePrice: 1022.88, Vol: 0.32, Drift: 0.121},
	{Ticker: "CHAMBLFERT", Name: "Chambal Fertilizers & Chemicals Ltd", Sector: "Materials", BasePrice: 1429.52, Vol: 0.243, Drift: 0.079},
	{Ticker: "CHENNPETRO", Name: "Chennai Petroleum Corporation Ltd", Sector: "Energy", BasePrice: 604.85, Vol: 0.2, Drift: 0.05},
	{Ticker: "CHOICEIN", Name: "Choice International Ltd", Sector: "Financials", BasePrice: 838.8, Vol: 0.25, Drift: 0.1},
	{Ticker: "CHOLAHLDNG", Name: "Cholamandalam Financial Holdings Ltd", Sector: "Financials", BasePrice: 1132.08, Vol: 0.173, Drift: 0.074},
	{Ticker: "CHOLAFIN", Name: "Cholamandalam Investment and Finance Company Ltd", Sector: "Financials", BasePrice: 614.16, Vol: 0.224, Drift: 0.122},
	{Ticker: "CUB", Name: "City Union Bank Ltd", Sector: "Financials", BasePrice: 585.04, Vol: 0.232, Drift: 0.116},
	{Ticker: "CLEAN", Name: "Clean Science and Technology Ltd", Sector: "Materials", BasePrice: 519.52, Vol: 0.202, Drift: 0.058},
	{Ticker: "COCHINSHIP", Name: "Cochin Shipyard Ltd", Sector: "Industrials", BasePrice: 1507.8, Vol: 0.257, Drift: 0.122},
	{Ticker: "COFORGE", Name: "Coforge Ltd", Sector: "IT", BasePrice: 2799.3, Vol: 0.258, Drift: 0.082},
	{Ticker: "COHANCE", Name: "Cohance Lifesciences Ltd", Sector: "Healthcare", BasePrice: 1340.88, Vol: 0.225, Drift: 0.104},
	{Ticker: "COLPAL", Name: "Colgate Palmolive (India) Ltd", Sector: "FMCG", BasePrice: 2331.3, Vol: 0.098, Drift: 0.051},
	{Ticker: "CAMS", Name: "Computer Age Management Services Ltd", Sector: "Financials", BasePrice: 951.12, Vol: 0.183, Drift: 0.07},
	{Ticker: "CONCORDBIO", Name: "Concord Biotech Ltd", Sector: "Healthcare", BasePrice: 999.24, Vol: 0.172, Drift: 0.058},
	{Ticker: "CONCOR", Name: "Container Corporation of India Ltd", Sector: "Services", BasePrice: 926.16, Vol: 0.239, Drift: 0.095},
	{Ticker: "COROMANDEL", Name: "Coromandel International Ltd", Sector: "Materials", BasePrice: 1179.92, Vol: 0.237, Drift: 0.07},
	{Ticker: "CRAFTSMAN", Name: "Craftsman Automation Ltd", Sector: "Auto", BasePrice: 1637.1, Vol: 0.276, Drift: 0.13},
	{Ticker: "CREDITACC", Name: "CreditAccess Grameen Ltd", Sector: "Financials", BasePrice: 1209.04, Vol: 0.237, Drift: 0.118},
	{Ticker: "CROMPTON", Name: "Crompton Greaves Consumer Electricals Ltd", Sector: "Consumer", BasePrice: 1642.95, Vol: 0.258, Drift: 0.124},
	{Ticker: "CUMMINSIND", Name: "Cummins India Ltd", Sector: "Industrials", BasePrice: 1203.6, Vol: 0.261, Drift: 0.127},
	{Ticker: "CYIENT", Name: "Cyient Ltd", Sector: "IT", BasePrice: 1174.95, Vol: 0.248, Drift: 0.096},
	{Ticker: "DCMSHRIRAM", Name: "DCM Shriram Ltd", Sector: "Conglomerate", BasePrice: 1815.5, Vol: 0.236, Drift: 0.073},
	{Ticker: "DLF", Name: "DLF Ltd", Sector: "Real Estate", BasePrice: 727.05, Vol: 0.361, Drift: 0.112},
	{Ticker: "DOMS", Name: "DOMS Industries Ltd", Sector: "FMCG", BasePrice: 2740.8, Vol: 0.092, Drift: 0.053},
	{Ticker: "DABUR", Name: "Dabur India Ltd", Sector: "FMCG", BasePrice: 2450.25, Vol: 0.116, Drift: 0.031},
	{Ticker: "DALBHARAT", Name: "Dalmia Bharat Ltd", Sector: "Materials", BasePrice: 2339.1, Vol: 0.213, Drift: 0.081},
	{Ticker: "DATAPATTNS", Name: "Data Patterns (India) Ltd", Sector: "Industrials", BasePrice: 1913.4, Vol: 0.294, Drift: 0.143},
	{Ticker: "DEEPAKFERT", Name: "Deepak Fertilisers & Petrochemicals Corp. Ltd", Sector: "Materials", BasePrice: 1228.8, Vol: 0.204, Drift: 0.071},
	{Ticker: "DEEPAKNTR", Name: "Deepak Nitrite Ltd", Sector: "Materials", BasePrice: 506, Vol: 0.207, Drift: 0.044},
	{Ticker: "DELHIVERY", Name: "Delhivery Ltd", Sector: "Services", BasePrice: 1421.2, Vol: 0.255, Drift: 0.12},
	{Ticker: "DEVYANI", Name: "Devyani International Ltd", Sector: "Consumer", BasePrice: 686.96, Vol: 0.327, Drift: 0.154},
	{Ticker: "DIVISLAB", Name: "Divi's Laboratories Ltd", Sector: "Healthcare", BasePrice: 743.4, Vol: 0.24, Drift: 0.086},
	{Ticker: "DIXON", Name: "Dixon Technologies (India) Ltd", Sector: "Consumer", BasePrice: 1576.65, Vol: 0.281, Drift: 0.12},
	{Ticker: "LALPATHLAB", Name: "Dr. Lal Path Labs Ltd", Sector: "Healthcare", BasePrice: 2148.96, Vol: 0.195, Drift: 0.116},
	{Ticker: "EIDPARRY", Name: "E.I.D. Parry (India) Ltd", Sector: "FMCG", BasePrice: 2360.55, Vol: 0.149, Drift: 0.032},
	{Ticker: "EIHOTEL", Name: "EIH Ltd", Sector: "Consumer", BasePrice: 1473.2, Vol: 0.254, Drift: 0.105},
	{Ticker: "ELECON", Name: "Elecon Engineering Co. Ltd", Sector: "Industrials", BasePrice: 846.36, Vol: 0.25, Drift: 0.082},
	{Ticker: "ELGIEQUIP", Name: "Elgi Equipments Ltd", Sector: "Industrials", BasePrice: 1762.08, Vol: 0.291, Drift: 0.111},
	{Ticker: "EMAMILTD", Name: "Emami Ltd", Sector: "FMCG", BasePrice: 946.8, Vol: 0.095, Drift: 0.025},
	{Ticker: "EMCURE", Name: "Emcure Pharmaceuticals Ltd", Sector: "Healthcare", BasePrice: 1496.88, Vol: 0.146, Drift: 0.06},
	{Ticker: "EMMVEE", Name: "Emmvee Photovoltaic Power Ltd", Sector: "Industrials", BasePrice: 1640.4, Vol: 0.302, Drift: 0.116},
	{Ticker: "ENDURANCE", Name: "Endurance Technologies Ltd", Sector: "Auto", BasePrice: 958.5, Vol: 0.209, Drift: 0.094},
	{Ticker: "ENGINERSIN", Name: "Engineers India Ltd", Sector: "Industrials", BasePrice: 335.75, Vol: 0.277, Drift: 0.113},
	{Ticker: "ERIS", Name: "Eris Lifesciences Ltd", Sector: "Healthcare", BasePrice: 1534.32, Vol: 0.158, Drift: 0.08},
	{Ticker: "ESCORTS", Name: "Escorts Kubota Ltd", Sector: "Industrials", BasePrice: 760.56, Vol: 0.306, Drift: 0.111},
	{Ticker: "EXIDEIND", Name: "Exide Industries Ltd", Sector: "Auto", BasePrice: 1791.15, Vol: 0.234, Drift: 0.08},
	{Ticker: "NYKAA", Name: "FSN E-Commerce Ventures Ltd", Sector: "Consumer", BasePrice: 616.24, Vol: 0.281, Drift: 0.141},
	{Ticker: "FEDERALBNK", Name: "Federal Bank Ltd", Sector: "Financials", BasePrice: 508.08, Vol: 0.166, Drift: 0.053},
	{Ticker: "FACT", Name: "Fertilisers and Chemicals Travancore Ltd", Sector: "Materials", BasePrice: 1394.16, Vol: 0.252, Drift: 0.11},
	{Ticker: "FINCABLES", Name: "Finolex Cables Ltd", Sector: "Industrials", BasePrice: 900.96, Vol: 0.281, Drift: 0.136},
	{Ticker: "FSL", Name: "Firstsource Solutions Ltd", Sector: "Services", BasePrice: 1418.08, Vol: 0.279, Drift: 0.101},
	{Ticker: "FIVESTAR", Name: "Five-Star Business Finance Ltd", Sector: "Financials", BasePrice: 497.68, Vol: 0.179, Drift: 0.08},
	{Ticker: "FORCEMOT", Name: "Force Motors Ltd", Sector: "Auto", BasePrice: 2506.8, Vol: 0.297, Drift: 0.105},
	{Ticker: "FORTIS", Name: "Fortis Healthcare Ltd", Sector: "Healthcare", BasePrice: 1100.64, Vol: 0.221, Drift: 0.108},
	{Ticker: "GAIL", Name: "GAIL (India) Ltd", Sector: "Energy", BasePrice: 586, Vol: 0.297, Drift: 0.103},
	{Ticker: "GVT&D", Name: "GE Vernova T&D India Ltd", Sector: "Industrials", BasePrice: 991.44, Vol: 0.299, Drift: 0.122},
	{Ticker: "GMRAIRPORT", Name: "GMR Airports Ltd", Sector: "Services", BasePrice: 658.88, Vol: 0.21, Drift: 0.085},
	{Ticker: "GABRIEL", Name: "Gabriel India Ltd", Sector: "Auto", BasePrice: 940.95, Vol: 0.218, Drift: 0.091},
	{Ticker: "GALLANTT", Name: "Gallantt Ispat Ltd", Sector: "Industrials", BasePrice: 1715.28, Vol: 0.274, Drift: 0.144},
	{Ticker: "GRSE", Name: "Garden Reach Shipbuilders & Engineers Ltd", Sector: "Industrials", BasePrice: 744.96, Vol: 0.232, Drift: 0.074},
	{Ticker: "GICRE", Name: "General Insurance Corporation of India", Sector: "Financials", BasePrice: 528.88, Vol: 0.162, Drift: 0.075},
	{Ticker: "GILLETTE", Name: "Gillette India Ltd", Sector: "FMCG", BasePrice: 1693.65, Vol: 0.091, Drift: 0.038},
	{Ticker: "GLAND", Name: "Gland Pharma Ltd", Sector: "Healthcare", BasePrice: 1816.68, Vol: 0.186, Drift: 0.054},
	{Ticker: "GLAXO", Name: "Glaxosmithkline Pharmaceuticals Ltd", Sector: "Healthcare", BasePrice: 969.6, Vol: 0.245, Drift: 0.1},
	{Ticker: "GLENMARK", Name: "Glenmark Pharmaceuticals Ltd", Sector: "Healthcare", BasePrice: 882.24, Vol: 0.247, Drift: 0.112},
	{Ticker: "MEDANTA", Name: "Global Health Ltd", Sector: "Healthcare", BasePrice: 1432.92, Vol: 0.134, Drift: 0.075},
	{Ticker: "GODIGIT", Name: "Go Digit General Insurance Ltd", Sector: "Financials", BasePrice: 625.6, Vol: 0.174, Drift: 0.076},
	{Ticker: "GPIL", Name: "Godawari Power & Ispat Ltd", Sector: "Industrials", BasePrice: 1841.64, Vol: 0.236, Drift: 0.1},
	{Ticker: "GODFRYPHLP", Name: "Godfrey Phillips India Ltd", Sector: "FMCG", BasePrice: 1828.2, Vol: 0.103, Drift: 0.022},
	{Ticker: "GODREJCP", Name: "Godrej Consumer Products Ltd", Sector: "FMCG", BasePrice: 2750.55, Vol: 0.12, Drift: 0.057},
	{Ticker: "GODREJIND", Name: "Godrej Industries Ltd", Sector: "Conglomerate", BasePrice: 1233.1, Vol: 0.229, Drift: 0.083},
	{Ticker: "GODREJPROP", Name: "Godrej Properties Ltd", Sector: "Real Estate", BasePrice: 673.75, Vol: 0.369, Drift: 0.143},
	{Ticker: "GRANULES", Name: "Granules India Ltd", Sector: "Healthcare", BasePrice: 1184.88, Vol: 0.216, Drift: 0.083},
	{Ticker: "GRAPHITE", Name: "Graphite India Ltd", Sector: "Industrials", BasePrice: 1426.68, Vol: 0.296, Drift: 0.115},
	{Ticker: "GRAVITA", Name: "Gravita India Ltd", Sector: "Materials", BasePrice: 740.05, Vol: 0.244, Drift: 0.078},
	{Ticker: "GESHIP", Name: "Great Eastern Shipping Co. Ltd", Sector: "Services", BasePrice: 1165.36, Vol: 0.242, Drift: 0.067},
	{Ticker: "FLUOROCHEM", Name: "Gujarat Fluorochemicals Ltd", Sector: "Materials", BasePrice: 689.04, Vol: 0.201, Drift: 0.058},
	{Ticker: "GMDCLTD", Name: "Gujarat Mineral Development Corporation Ltd", Sector: "Materials", BasePrice: 565.2, Vol: 0.34, Drift: 0.104},
	{Ticker: "HEG", Name: "H.E.G. Ltd", Sector: "Industrials", BasePrice: 1985.16, Vol: 0.234, Drift: 0.11},
	{Ticker: "HBLENGINE", Name: "HBL Engineering Ltd", Sector: "Industrials", BasePrice: 1741.8, Vol: 0.3, Drift: 0.11},
	{Ticker: "HDBFS", Name: "HDB Financial Services Ltd", Sector: "Financials", BasePrice: 631.84, Vol: 0.163, Drift: 0.073},
	{Ticker: "HDFCAMC", Name: "HDFC Asset Management Company Ltd", Sector: "Financials", BasePrice: 1433.68, Vol: 0.187, Drift: 0.071},
	{Ticker: "HFCL", Name: "HFCL Ltd", Sector: "Telecom", BasePrice: 1216.32, Vol: 0.173, Drift: 0.067},
	{Ticker: "HAVELLS", Name: "Havells India Ltd", Sector: "Consumer", BasePrice: 2787.6, Vol: 0.233, Drift: 0.111},
	{Ticker: "HEROMOTOCO", Name: "Hero MotoCorp Ltd", Sector: "Auto", BasePrice: 2822.7, Vol: 0.243, Drift: 0.086},
	{Ticker: "HEXT", Name: "Hexaware Technologies Ltd", Sector: "IT", BasePrice: 1184.7, Vol: 0.211, Drift: 0.091},
	{Ticker: "HSCL", Name: "Himadri Speciality Chemical Ltd", Sector: "Materials", BasePrice: 1231.92, Vol: 0.228, Drift: 0.078},
	{Ticker: "HAL", Name: "Hindustan Aeronautics Ltd", Sector: "Industrials", BasePrice: 1509.36, Vol: 0.263, Drift: 0.139},
	{Ticker: "HINDCOPPER", Name: "Hindustan Copper Ltd", Sector: "Materials", BasePrice: 433.25, Vol: 0.327, Drift: 0.103},
	{Ticker: "HINDPETRO", Name: "Hindustan Petroleum Corporation Ltd", Sector: "Energy", BasePrice: 322.1, Vol: 0.232, Drift: 0.06},
	{Ticker: "HINDZINC", Name: "Hindustan Zinc Ltd", Sector: "Materials", BasePrice: 860.3, Vol: 0.257, Drift: 0.063},
	{Ticker: "POWERINDIA", Name: "Hitachi Energy India Ltd", Sector: "Industrials", BasePrice: 1170.84, Vol: 0.294, Drift: 0.124},
	{Ticker: "HOMEFIRST", Name: "Home First Finance Company India Ltd", Sector: "Financials", BasePrice: 833.6, Vol: 0.202, Drift: 0.089},
	{Ticker: "HONASA", Name: "Honasa Consumer Ltd", Sector: "FMCG", BasePrice: 1954.95, Vol: 0.107, Drift: 0.059},
	{Ticker: "HONAUT", Name: "Honeywell Automation India Ltd", Sector: "Industrials", BasePrice: 1930.56, Vol: 0.217, Drift: 0.103},
	{Ticker: "HUDCO", Name: "Housing & Urban Development Corporation Ltd", Sector: "Financials", BasePrice: 721.28, Vol: 0.242, Drift: 0.103},
	{Ticker: "HYUNDAI", Name: "Hyundai Motor India Ltd", Sector: "Auto", BasePrice: 2040.75, Vol: 0.192, Drift: 0.08},
	{Ticker: "ICICIGI", Name: "ICICI Lombard General Insurance Company Ltd", Sector: "Financials", BasePrice: 1345.28, Vol: 0.233, Drift: 0.124},
	{Ticker: "ICICIAMC", Name: "ICICI Prudential Asset Management Company Ltd", Sector: "Financials", BasePrice: 1119.6, Vol: 0.234, Drift: 0.12},
	{Ticker: "ICICIPRULI", Name: "ICICI Prudential Life Insurance Company Ltd", Sector: "Financials", BasePrice: 727.52, Vol: 0.214, Drift: 0.094},
	{Ticker: "IDBI", Name: "IDBI Bank Ltd", Sector: "Financials", BasePrice: 917.84, Vol: 0.185, Drift: 0.062},
	{Ticker: "IDFCFIRSTB", Name: "IDFC First Bank Ltd", Sector: "Financials", BasePrice: 1177.84, Vol: 0.251, Drift: 0.124},
	{Ticker: "IFCI", Name: "IFCI Ltd", Sector: "Financials", BasePrice: 1438.88, Vol: 0.188, Drift: 0.072},
	{Ticker: "IIFL", Name: "IIFL Finance Ltd", Sector: "Financials", BasePrice: 1458.64, Vol: 0.218, Drift: 0.124},
	{Ticker: "IRB", Name: "IRB Infrastructure Developers Ltd", Sector: "Industrials", BasePrice: 560, Vol: 0.211, Drift: 0.083},
	{Ticker: "IRCON", Name: "IRCON International Ltd", Sector: "Industrials", BasePrice: 506.7, Vol: 0.23, Drift: 0.076},
	{Ticker: "ITCHOTELS", Name: "ITC Hotels Ltd", Sector: "Consumer", BasePrice: 752.48, Vol: 0.263, Drift: 0.106},
	{Ticker: "ITI", Name: "ITI Ltd", Sector: "Telecom", BasePrice: 1315.12, Vol: 0.18, Drift: 0.07},
	{Ticker: "INDGN", Name: "Indegene Ltd", Sector: "Healthcare", BasePrice: 1691.88, Vol: 0.198, Drift: 0.112},
	{Ticker: "INDIACEM", Name: "India Cements Ltd", Sector: "Materials", BasePrice: 1756.05, Vol: 0.199, Drift: 0.055},
	{Ticker: "INDIAMART", Name: "Indiamart Intermesh Ltd", Sector: "Consumer", BasePrice: 904.32, Vol: 0.309, Drift: 0.142},
	{Ticker: "INDIANB", Name: "Indian Bank", Sector: "Financials", BasePrice: 825.28, Vol: 0.167, Drift: 0.082},
	{Ticker: "IEX", Name: "Indian Energy Exchange Ltd", Sector: "Financials", BasePrice: 880.4, Vol: 0.259, Drift: 0.112},
	{Ticker: "INDHOTEL", Name: "Indian Hotels Co. Ltd", Sector: "Consumer", BasePrice: 1461.76, Vol: 0.263, Drift: 0.117},
	{Ticker: "IOC", Name: "Indian Oil Corporation Ltd", Sector: "Energy", BasePrice: 797.9, Vol: 0.262, Drift: 0.105},
	{Ticker: "IOB", Name: "Indian Overseas Bank", Sector: "Financials", BasePrice: 880.4, Vol: 0.245, Drift: 0.097},
	{Ticker: "IRCTC", Name: "Indian Railway Catering And Tourism Corporation Ltd", Sector: "Consumer", BasePrice: 640.16, Vol: 0.305, Drift: 0.146},
	{Ticker: "IRFC", Name: "Indian Railway Finance Corporation Ltd", Sector: "Financials", BasePrice: 1358.8, Vol: 0.25, Drift: 0.126},
	{Ticker: "IREDA", Name: "Indian Renewable Energy Development Agency Ltd", Sector: "Financials", BasePrice: 885.6, Vol: 0.212, Drift: 0.092},
	{Ticker: "IGL", Name: "Indraprastha Gas Ltd", Sector: "Energy", BasePrice: 512.55, Vol: 0.207, Drift: 0.07},
	{Ticker: "INDUSTOWER", Name: "Indus Towers Ltd", Sector: "Telecom", BasePrice: 1431.6, Vol: 0.274, Drift: 0.123},
	{Ticker: "INDUSINDBK", Name: "IndusInd Bank Ltd", Sector: "Financials", BasePrice: 1232.96, Vol: 0.223, Drift: 0.097},
	{Ticker: "NAUKRI", Name: "Info Edge (India) Ltd", Sector: "Consumer", BasePrice: 647.44, Vol: 0.316, Drift: 0.136},
	{Ticker: "INOXWIND", Name: "Inox Wind Ltd", Sector: "Industrials", BasePrice: 1261.32, Vol: 0.218, Drift: 0.102},
	{Ticker: "INTELLECT", Name: "Intellect Design Arena Ltd", Sector: "IT", BasePrice: 1249.05, Vol: 0.266, Drift: 0.107},
	{Ticker: "IGIL", Name: "International Gemological Institute Ltd", Sector: "Services", BasePrice: 1124.8, Vol: 0.278, Drift: 0.137},
	{Ticker: "IKS", Name: "Inventurus Knowledge Solutions Ltd", Sector: "IT", BasePrice: 1091.1, Vol: 0.221, Drift: 0.078},
	{Ticker: "IPCALAB", Name: "Ipca Laboratories Ltd", Sector: "Healthcare", BasePrice: 1960.2, Vol: 0.204, Drift: 0.088},
	{Ticker: "JKCEMENT", Name: "J.K. Cement Ltd", Sector: "Materials", BasePrice: 1824.3, Vol: 0.217, Drift: 0.074},
	{Ticker: "JBMA", Name: "JBM Auto Ltd", Sector: "Auto", BasePrice: 2263.05, Vol: 0.236, Drift: 0.097},
	{Ticker: "JKTYRE", Name: "JK Tyre & Industries Ltd", Sector: "Auto", BasePrice: 1875, Vol: 0.27, Drift: 0.127},
	{Ticker: "JMFINANCIL", Name: "JM Financial Ltd", Sector: "Financials", BasePrice: 1297.44, Vol: 0.202, Drift: 0.054},
	{Ticker: "JSWCEMENT", Name: "JSW Cement Ltd", Sector: "Materials", BasePrice: 1350.45, Vol: 0.262, Drift: 0.096},
	{Ticker: "JSWDULUX", Name: "JSW Dulux Ltd", Sector: "Consumer", BasePrice: 956.55, Vol: 0.213, Drift: 0.1},
	{Ticker: "JSWENERGY", Name: "JSW Energy Ltd", Sector: "Utilities", BasePrice: 355.89, Vol: 0.166, Drift: 0.069},
	{Ticker: "JSWINFRA", Name: "JSW Infrastructure Ltd", Sector: "Services", BasePrice: 1169.52, Vol: 0.254, Drift: 0.118},
	{Ticker: "JAINREC", Name: "Jain Resource Recycling Ltd", Sector: "Materials", BasePrice: 925.95, Vol: 0.244, Drift: 0.046},
	{Ticker: "JPPOWER", Name: "Jaiprakash Power Ventures Ltd", Sector: "Utilities", BasePrice: 211.2, Vol: 0.168, Drift: 0.072},
	{Ticker: "J&KBANK", Name: "Jammu & Kashmir Bank Ltd", Sector: "Financials", BasePrice: 563.2, Vol: 0.203, Drift: 0.072},
	{Ticker: "JINDALSAW", Name: "Jindal Saw Ltd", Sector: "Industrials", BasePrice: 1462.56, Vol: 0.251, Drift: 0.135},
	{Ticker: "JSL", Name: "Jindal Stainless Ltd", Sector: "Materials", BasePrice: 831.7, Vol: 0.348, Drift: 0.11},
	{Ticker: "JINDALSTEL", Name: "Jindal Steel Ltd", Sector: "Materials", BasePrice: 610.05, Vol: 0.329, Drift: 0.094},
	{Ticker: "JUBLFOOD", Name: "Jubilant Foodworks Ltd", Sector: "Consumer", BasePrice: 1027.04, Vol: 0.266, Drift: 0.101},
	{Ticker: "JUBLINGREA", Name: "Jubilant Ingrevia Ltd", Sector: "Materials", BasePrice: 1397.28, Vol: 0.273, Drift: 0.102},
	{Ticker: "JUBLPHARMA", Name: "Jubilant Pharmova Ltd", Sector: "Healthcare", BasePrice: 2209.8, Vol: 0.224, Drift: 0.116},
	{Ticker: "JWL", Name: "Jupiter Wagons Ltd", Sector: "Industrials", BasePrice: 1802.64, Vol: 0.251, Drift: 0.127},
	{Ticker: "JYOTICNC", Name: "Jyoti CNC Automation Ltd", Sector: "Industrials", BasePrice: 2049.12, Vol: 0.251, Drift: 0.128},
	{Ticker: "KPRMILL", Name: "K.P.R. Mill Ltd", Sector: "Textiles", BasePrice: 532.7, Vol: 0.266, Drift: 0.062},
	{Ticker: "KEI", Name: "KEI Industries Ltd", Sector: "Industrials", BasePrice: 2124, Vol: 0.2, Drift: 0.108},
	{Ticker: "KPITTECH", Name: "KPIT Technologies Ltd", Sector: "IT", BasePrice: 2715.45, Vol: 0.226, Drift: 0.101},
	{Ticker: "KAJARIACER", Name: "Kajaria Ceramics Ltd", Sector: "Consumer", BasePrice: 2596.5, Vol: 0.208, Drift: 0.09},
	{Ticker: "KPIL", Name: "Kalpataru Projects International Ltd", Sector: "Industrials", BasePrice: 946.75, Vol: 0.282, Drift: 0.133},
	{Ticker: "KALYANKJIL", Name: "Kalyan Jewellers India Ltd", Sector: "Consumer", BasePrice: 2781.75, Vol: 0.188, Drift: 0.073},
	{Ticker: "KARURVYSYA", Name: "Karur Vysya Bank Ltd", Sector: "Financials", BasePrice: 1422.24, Vol: 0.214, Drift: 0.128},
	{Ticker: "KAYNES", Name: "Kaynes Technology India Ltd", Sector: "Industrials", BasePrice: 773.04, Vol: 0.234, Drift: 0.1},
	{Ticker: "KEC", Name: "Kec International Ltd", Sector: "Industrials", BasePrice: 358.5, Vol: 0.266, Drift: 0.082},
	{Ticker: "KFINTECH", Name: "Kfin Technologies Ltd", Sector: "Financials", BasePrice: 641.2, Vol: 0.251, Drift: 0.115},
	{Ticker: "KIRLOSENG", Name: "Kirloskar Oil Eng Ltd", Sector: "Industrials", BasePrice: 2022.6, Vol: 0.295, Drift: 0.146},
	{Ticker: "KIMS", Name: "Krishna Institute of Medical Sciences Ltd", Sector: "Healthcare", BasePrice: 1913.4, Vol: 0.161, Drift: 0.049},
	{Ticker: "LTF", Name: "L&T Finance Ltd", Sector: "Financials", BasePrice: 830.48, Vol: 0.176, Drift: 0.088},
	{Ticker: "LTTS", Name: "L&T Technology Services Ltd", Sector: "IT", BasePrice: 2413.2, Vol: 0.197, Drift: 0.045},
	{Ticker: "LGEINDIA", Name: "LG Electronics India Ltd", Sector: "Consumer", BasePrice: 2807.1, Vol: 0.277, Drift: 0.13},
	{Ticker: "LICHSGFIN", Name: "LIC Housing Finance Ltd", Sector: "Financials", BasePrice: 854.4, Vol: 0.266, Drift: 0.118},
	{Ticker: "LTFOODS", Name: "LT Foods Ltd", Sector: "FMCG", BasePrice: 2393.7, Vol: 0.122, Drift: 0.044},
	{Ticker: "LTM", Name: "LTM Ltd", Sector: "IT", BasePrice: 1929.6, Vol: 0.169, Drift: 0.061},
	{Ticker: "LATENTVIEW", Name: "Latent View Analytics Ltd", Sector: "IT", BasePrice: 2565.3, Vol: 0.216, Drift: 0.078},
	{Ticker: "LAURUSLABS", Name: "Laurus Labs Ltd", Sector: "Healthcare", BasePrice: 2013.24, Vol: 0.165, Drift: 0.056},
	{Ticker: "THELEELA", Name: "Leela Palaces Hotels & Resorts Ltd", Sector: "Consumer", BasePrice: 1317.2, Vol: 0.278, Drift: 0.148},
	{Ticker: "LEMONTREE", Name: "Lemon Tree Hotels Ltd", Sector: "Consumer", BasePrice: 887.68, Vol: 0.221, Drift: 0.107},
	{Ticker: "LENSKART", Name: "Lenskart Solutions Ltd", Sector: "Consumer", BasePrice: 1460.72, Vol: 0.325, Drift: 0.134},
	{Ticker: "LICI", Name: "Life Insurance Corporation of India", Sector: "Financials", BasePrice: 1330.72, Vol: 0.226, Drift: 0.096},
	{Ticker: "LINDEINDIA", Name: "Linde India Ltd", Sector: "Materials", BasePrice: 881.44, Vol: 0.275, Drift: 0.11},
	{Ticker: "LLOYDSME", Name: "Lloyds Metals And Energy Ltd", Sector: "Materials", BasePrice: 340.3, Vol: 0.304, Drift: 0.101},
	{Ticker: "LODHA", Name: "Lodha Developers Ltd", Sector: "Real Estate", BasePrice: 780.35, Vol: 0.334, Drift: 0.137},
	{Ticker: "LUPIN", Name: "Lupin Ltd", Sector: "Healthcare", BasePrice: 1457.88, Vol: 0.249, Drift: 0.098},
	{Ticker: "MMTC", Name: "MMTC Ltd", Sector: "Services", BasePrice: 1301.6, Vol: 0.201, Drift: 0.095},
	{Ticker: "MRF", Name: "MRF Ltd", Sector: "Auto", BasePrice: 2444.4, Vol: 0.26, Drift: 0.119},
	{Ticker: "MGL", Name: "Mahanagar Gas Ltd", Sector: "Energy", BasePrice: 353.95, Vol: 0.302, Drift: 0.11},
	{Ticker: "M&MFIN", Name: "Mahindra & Mahindra Financial Services Ltd", Sector: "Financials", BasePrice: 656.8, Vol: 0.227, Drift: 0.117},
	{Ticker: "MANAPPURAM", Name: "Manappuram Finance Ltd", Sector: "Financials", BasePrice: 1048.88, Vol: 0.19, Drift: 0.084},
	{Ticker: "MRPL", Name: "Mangalore Refinery & Petrochemicals Ltd", Sector: "Energy", BasePrice: 935.7, Vol: 0.297, Drift: 0.097},
	{Ticker: "MANKIND", Name: "Mankind Pharma Ltd", Sector: "Healthcare", BasePrice: 902.52, Vol: 0.198, Drift: 0.106},
	{Ticker: "MARICO", Name: "Marico Ltd", Sector: "FMCG", BasePrice: 2584.8, Vol: 0.19, Drift: 0.063},
	{Ticker: "MFSL", Name: "Max Financial Services Ltd", Sector: "Financials", BasePrice: 1034.32, Vol: 0.159, Drift: 0.058},
	{Ticker: "MAZDOCK", Name: "Mazagoan Dock Shipbuilders Ltd", Sector: "Industrials", BasePrice: 1812, Vol: 0.27, Drift: 0.112},
	{Ticker: "MEESHO", Name: "Meesho Ltd", Sector: "Consumer", BasePrice: 527.84, Vol: 0.212, Drift: 0.118},
	{Ticker: "MINDACORP", Name: "Minda Corporation Ltd", Sector: "Auto", BasePrice: 2132.4, Vol: 0.224, Drift: 0.076},
	{Ticker: "MSUMI", Name: "Motherson Sumi Wiring India Ltd", Sector: "Auto", BasePrice: 2690.1, Vol: 0.298, Drift: 0.105},
	{Ticker: "MOTILALOFS", Name: "Motilal Oswal Financial Services Ltd", Sector: "Financials", BasePrice: 1360.88, Vol: 0.257, Drift: 0.102},
	{Ticker: "MPHASIS", Name: "MphasiS Ltd", Sector: "IT", BasePrice: 2662.8, Vol: 0.262, Drift: 0.07},
	{Ticker: "MCX", Name: "Multi Commodity Exchange of India Ltd", Sector: "Financials", BasePrice: 1481.52, Vol: 0.232, Drift: 0.105},
	{Ticker: "MUTHOOTFIN", Name: "Muthoot Finance Ltd", Sector: "Financials", BasePrice: 1461.76, Vol: 0.23, Drift: 0.108},
	{Ticker: "NATCOPHARM", Name: "NATCO Pharma Ltd", Sector: "Healthcare", BasePrice: 1119.36, Vol: 0.185, Drift: 0.077},
	{Ticker: "NBCC", Name: "NBCC (India) Ltd", Sector: "Industrials", BasePrice: 777.75, Vol: 0.214, Drift: 0.098},
	{Ticker: "NCC", Name: "NCC Ltd", Sector: "Industrials", BasePrice: 699.75, Vol: 0.307, Drift: 0.127},
	{Ticker: "NHPC", Name: "NHPC Ltd", Sector: "Utilities", BasePrice: 559.86, Vol: 0.216, Drift: 0.094},
	{Ticker: "NLCINDIA", Name: "NLC India Ltd", Sector: "Utilities", BasePrice: 344.97, Vol: 0.178, Drift: 0.059},
	{Ticker: "NMDC", Name: "NMDC Ltd", Sector: "Materials", BasePrice: 357.85, Vol: 0.257, Drift: 0.042},
	{Ticker: "NSLNISP", Name: "NMDC Steel Ltd", Sector: "Materials", BasePrice: 710.8, Vol: 0.321, Drift: 0.098},
	{Ticker: "NTPCGREEN", Name: "NTPC Green Energy Ltd", Sector: "Utilities", BasePrice: 562.59, Vol: 0.237, Drift: 0.104},
	{Ticker: "NH", Name: "Narayana Hrudayalaya Ltd", Sector: "Healthcare", BasePrice: 2272.2, Vol: 0.233, Drift: 0.116},
	{Ticker: "NATIONALUM", Name: "National Aluminium Co. Ltd", Sector: "Materials", BasePrice: 456.65, Vol: 0.232, Drift: 0.075},
	{Ticker: "NAVA", Name: "Nava Ltd", Sector: "Utilities", BasePrice: 342.63, Vol: 0.23, Drift: 0.126},
	{Ticker: "NAVINFLUOR", Name: "Navin Fluorine International Ltd", Sector: "Materials", BasePrice: 1473.2, Vol: 0.22, Drift: 0.073},
	{Ticker: "NETWEB", Name: "Netweb Technologies India Ltd", Sector: "IT", BasePrice: 989.7, Vol: 0.25, Drift: 0.107},
	{Ticker: "NEULANDLAB", Name: "Neuland Laboratories Ltd", Sector: "Healthcare", BasePrice: 915, Vol: 0.235, Drift: 0.112},
	{Ticker: "NEWGEN", Name: "Newgen Software Technologies Ltd", Sector: "IT", BasePrice: 2555.55, Vol: 0.161, Drift: 0.034},
	{Ticker: "NAM-INDIA", Name: "Nippon Life India Asset Management Ltd", Sector: "Financials", BasePrice: 1446.16, Vol: 0.243, Drift: 0.127},
	{Ticker: "NIVABUPA", Name: "Niva Bupa Health Insurance Company Ltd", Sector: "Financials", BasePrice: 1286, Vol: 0.166, Drift: 0.09},
	{Ticker: "NUVAMA", Name: "Nuvama Wealth Management Ltd", Sector: "Financials", BasePrice: 882.48, Vol: 0.171, Drift: 0.074},
	{Ticker: "NUVOCO", Name: "Nuvoco Vistas Corporation Ltd", Sector: "Materials", BasePrice: 2500.95, Vol: 0.193, Drift: 0.083},
	{Ticker: "OBEROIRLTY", Name: "Oberoi Realty Ltd", Sector: "Real Estate", BasePrice: 852.5, Vol: 0.319, Drift: 0.093},
	{Ticker: "OIL", Name: "Oil India Ltd", Sector: "Energy", BasePrice: 853.15, Vol: 0.286, Drift: 0.102},
	{Ticker: "OLAELEC", Name: "Ola Electric Mobility Ltd", Sector: "Auto", BasePrice: 2163.6, Vol: 0.272, Drift: 0.112},
	{Ticker: "OLECTRA", Name: "Olectra Greentech Ltd", Sector: "Auto", BasePrice: 2785.65, Vol: 0.223, Drift: 0.071},
	{Ticker: "PAYTM", Name: "One 97 Communications Ltd", Sector: "Financials", BasePrice: 702.56, Vol: 0.206, Drift: 0.087},
	{Ticker: "ONESOURCE", Name: "Onesource Specialty Pharma Ltd", Sector: "Healthcare", BasePrice: 1134.96, Vol: 0.151, Drift: 0.079},
	{Ticker: "OFSS", Name: "Oracle Financial Services Software Ltd", Sector: "IT", BasePrice: 2440.5, Vol: 0.251, Drift: 0.097},
	{Ticker: "POLICYBZR", Name: "PB Fintech Ltd", Sector: "Financials", BasePrice: 578.8, Vol: 0.26, Drift: 0.109},
	{Ticker: "PCBL", Name: "PCBL Chemical Ltd", Sector: "Materials", BasePrice: 490.4, Vol: 0.294, Drift: 0.103},
	{Ticker: "PGEL", Name: "PG Electroplast Ltd", Sector: "Consumer", BasePrice: 2009.55, Vol: 0.176, Drift: 0.09},
	{Ticker: "PIIND", Name: "PI Industries Ltd", Sector: "Materials", BasePrice: 749.36, Vol: 0.191, Drift: 0.072},
	{Ticker: "PNBHOUSING", Name: "PNB Housing Finance Ltd", Sector: "Financials", BasePrice: 918.88, Vol: 0.191, Drift: 0.051},
	{Ticker: "PTCIL", Name: "PTC Industries Ltd", Sector: "Industrials", BasePrice: 1885.32, Vol: 0.292, Drift: 0.122},
	{Ticker: "PVRINOX", Name: "PVR INOX Ltd", Sector: "Media", BasePrice: 500.97, Vol: 0.305, Drift: 0.083},
	{Ticker: "PAGEIND", Name: "Page Industries Ltd", Sector: "Textiles", BasePrice: 788.15, Vol: 0.3, Drift: 0.083},
	{Ticker: "PARADEEP", Name: "Paradeep Phosphates Ltd", Sector: "Materials", BasePrice: 867.92, Vol: 0.267, Drift: 0.119},
	{Ticker: "PATANJALI", Name: "Patanjali Foods Ltd", Sector: "FMCG", BasePrice: 1529.85, Vol: 0.182, Drift: 0.062},
	{Ticker: "PERSISTENT", Name: "Persistent Systems Ltd", Sector: "IT", BasePrice: 1321.2, Vol: 0.25, Drift: 0.1},
	{Ticker: "PETRONET", Name: "Petronet LNG Ltd", Sector: "Energy", BasePrice: 552.2, Vol: 0.241, Drift: 0.076},
	{Ticker: "PFIZER", Name: "Pfizer Ltd", Sector: "Healthcare", BasePrice: 1173.96, Vol: 0.222, Drift: 0.104},
	{Ticker: "PHOENIXLTD", Name: "Phoenix Mills Ltd", Sector: "Real Estate", BasePrice: 939.6, Vol: 0.352, Drift: 0.14},
	{Ticker: "PWL", Name: "Physicswallah Ltd", Sector: "Consumer", BasePrice: 1316.16, Vol: 0.22, Drift: 0.11},
	{Ticker: "PIDILITIND", Name: "Pidilite Industries Ltd", Sector: "Materials", BasePrice: 1315.12, Vol: 0.271, Drift: 0.089},
	{Ticker: "PINELABS", Name: "Pine Labs Ltd", Sector: "Financials", BasePrice: 1381.68, Vol: 0.197, Drift: 0.06},
	{Ticker: "PIRAMALFIN", Name: "Piramal Finance Ltd", Sector: "Financials", BasePrice: 762.88, Vol: 0.253, Drift: 0.12},
	{Ticker: "PPLPHARMA", Name: "Piramal Pharma Ltd", Sector: "Healthcare", BasePrice: 2027.28, Vol: 0.195, Drift: 0.085},
	{Ticker: "POLYMED", Name: "Poly Medicure Ltd", Sector: "Healthcare", BasePrice: 2241, Vol: 0.236, Drift: 0.094},
	{Ticker: "POLYCAB", Name: "Polycab India Ltd", Sector: "Industrials", BasePrice: 2103.72, Vol: 0.266, Drift: 0.146},
	{Ticker: "POONAWALLA", Name: "Poonawalla Fincorp Ltd", Sector: "Financials", BasePrice: 1094.64, Vol: 0.249, Drift: 0.102},
	{Ticker: "PFC", Name: "Power Finance Corporation Ltd", Sector: "Financials", BasePrice: 1336.96, Vol: 0.183, Drift: 0.056},
	{Ticker: "PREMIERENE", Name: "Premier Energies Ltd", Sector: "Industrials", BasePrice: 2003.88, Vol: 0.207, Drift: 0.099},
	{Ticker: "PRESTIGE", Name: "Prestige Estates Projects Ltd", Sector: "Real Estate", BasePrice: 825.2, Vol: 0.353, Drift: 0.144},
	{Ticker: "PFOCUS", Name: "Prime Focus Ltd", Sector: "Media", BasePrice: 180.39, Vol: 0.341, Drift: 0.099},
	{Ticker: "PNB", Name: "Punjab National Bank", Sector: "Financials", BasePrice: 1315.12, Vol: 0.204, Drift: 0.075},
	{Ticker: "RRKABEL", Name: "R R Kabel Ltd", Sector: "Industrials", BasePrice: 1880.64, Vol: 0.275, Drift: 0.12},
	{Ticker: "RBLBANK", Name: "RBL Bank Ltd", Sector: "Financials", BasePrice: 897.04, Vol: 0.188, Drift: 0.056},
	{Ticker: "RECLTD", Name: "REC Ltd", Sector: "Financials", BasePrice: 944.88, Vol: 0.159, Drift: 0.082},
	{Ticker: "RHIM", Name: "RHI MAGNESITA INDIA LTD", Sector: "Industrials", BasePrice: 1613.88, Vol: 0.293, Drift: 0.145},
	{Ticker: "RITES", Name: "RITES Ltd", Sector: "Industrials", BasePrice: 734.2, Vol: 0.285, Drift: 0.11},
	{Ticker: "RADICO", Name: "Radico Khaitan Ltd", Sector: "FMCG", BasePrice: 1861.35, Vol: 0.119, Drift: 0.043},
	{Ticker: "RVNL", Name: "Rail Vikas Nigam Ltd", Sector: "Industrials", BasePrice: 868.75, Vol: 0.241, Drift: 0.095},
	{Ticker: "RAILTEL", Name: "Railtel Corporation Of India Ltd", Sector: "Telecom", BasePrice: 1501.28, Vol: 0.179, Drift: 0.069},
	{Ticker: "RAINBOW", Name: "Rainbow Childrens Medicare Ltd", Sector: "Healthcare", BasePrice: 2181.72, Vol: 0.188, Drift: 0.08},
	{Ticker: "RKFORGE", Name: "Ramkrishna Forgings Ltd", Sector: "Auto", BasePrice: 2703.75, Vol: 0.218, Drift: 0.096},
	{Ticker: "REDINGTON", Name: "Redington Ltd", Sector: "Services", BasePrice: 1130, Vol: 0.288, Drift: 0.135},
	{Ticker: "RPOWER", Name: "Reliance Power Ltd", Sector: "Utilities", BasePrice: 525.54, Vol: 0.221, Drift: 0.108},
	{Ticker: "SBFC", Name: "SBFC Finance Ltd", Sector: "Financials", BasePrice: 1223.6, Vol: 0.256, Drift: 0.107},
	{Ticker: "SBICARD", Name: "SBI Cards and Payment Services Ltd", Sector: "Financials", BasePrice: 626.64, Vol: 0.154, Drift: 0.074},
	{Ticker: "SJVN", Name: "SJVN Ltd", Sector: "Utilities", BasePrice: 303.24, Vol: 0.258, Drift: 0.129},
	{Ticker: "SRF", Name: "SRF Ltd", Sector: "Materials", BasePrice: 606.88, Vol: 0.301, Drift: 0.089},
	{Ticker: "SAGILITY", Name: "Sagility Ltd", Sector: "IT", BasePrice: 1884.75, Vol: 0.249, Drift: 0.087},
	{Ticker: "SAILIFE", Name: "Sai Life Sciences Ltd", Sector: "Healthcare", BasePrice: 860.4, Vol: 0.201, Drift: 0.106},
	{Ticker: "SAMMAANCAP", Name: "Sammaan Capital Ltd", Sector: "Financials", BasePrice: 986.48, Vol: 0.173, Drift: 0.051},
	{Ticker: "MOTHERSON", Name: "Samvardhana Motherson International Ltd", Sector: "Auto", BasePrice: 1769.7, Vol: 0.212, Drift: 0.1},
	{Ticker: "SAPPHIRE", Name: "Sapphire Foods India Ltd", Sector: "Consumer", BasePrice: 1215.28, Vol: 0.28, Drift: 0.141},
	{Ticker: "SARDAEN", Name: "Sarda Energy and Minerals Ltd", Sector: "Materials", BasePrice: 430.65, Vol: 0.341, Drift: 0.092},
	{Ticker: "SAREGAMA", Name: "Saregama India Ltd", Sector: "Media", BasePrice: 564.54, Vol: 0.276, Drift: 0.038},
	{Ticker: "SCHAEFFLER", Name: "Schaeffler India Ltd", Sector: "Auto", BasePrice: 1980.3, Vol: 0.207, Drift: 0.092},
	{Ticker: "SCHNEIDER", Name: "Schneider Electric Infrastructure Ltd", Sector: "Industrials", BasePrice: 1528.08, Vol: 0.296, Drift: 0.129},
	{Ticker: "SCI", Name: "Shipping Corporation of India Ltd", Sector: "Services", BasePrice: 802.4, Vol: 0.267, Drift: 0.125},
	{Ticker: "SHREECEM", Name: "Shree Cement Ltd", Sector: "Materials", BasePrice: 2469.75, Vol: 0.267, Drift: 0.102},
	{Ticker: "SHYAMMETL", Name: "Shyam Metalics and Energy Ltd", Sector: "Industrials", BasePrice: 2050.68, Vol: 0.204, Drift: 0.076},
	{Ticker: "ENRIN", Name: "Siemens Energy India Ltd", Sector: "Industrials", BasePrice: 2278.44, Vol: 0.25, Drift: 0.09},
	{Ticker: "SIEMENS", Name: "Siemens Ltd", Sector: "Industrials", BasePrice: 2125.56, Vol: 0.24, Drift: 0.073},
	{Ticker: "SIGNATURE", Name: "Signatureglobal (India) Ltd", Sector: "Real Estate", BasePrice: 838.85, Vol: 0.319, Drift: 0.073},
	{Ticker: "SOBHA", Name: "Sobha Ltd", Sector: "Real Estate", BasePrice: 817.4, Vol: 0.353, Drift: 0.111},
	{Ticker: "SOLARINDS", Name: "Solar Industries India Ltd", Sector: "Materials", BasePrice: 1391.04, Vol: 0.257, Drift: 0.11},
	{Ticker: "SONACOMS", Name: "Sona BLW Precision Forgings Ltd", Sector: "Auto", BasePrice: 2202.6, Vol: 0.293, Drift: 0.126},
	{Ticker: "SONATSOFTW", Name: "Sonata Software Ltd", Sector: "IT", BasePrice: 1132.05, Vol: 0.158, Drift: 0.067},
	{Ticker: "STARHEALTH", Name: "Star Health and Allied Insurance Company Ltd", Sector: "Financials", BasePrice: 849.2, Vol: 0.169, Drift: 0.069},
	{Ticker: "SAIL", Name: "Steel Authority of India Ltd", Sector: "Materials", BasePrice: 406.6, Vol: 0.298, Drift: 0.096},
	{Ticker: "SUMICHEM", Name: "Sumitomo Chemical India Ltd", Sector: "Materials", BasePrice: 1343.2, Vol: 0.196, Drift: 0.043},
	{Ticker: "SUNTV", Name: "Sun TV Network Ltd", Sector: "Media", BasePrice: 327.81, Vol: 0.279, Drift: 0.032},
	{Ticker: "SUNDARMFIN", Name: "Sundaram Finance Ltd", Sector: "Financials", BasePrice: 1361.92, Vol: 0.255, Drift: 0.11},
	{Ticker: "SUPREMEIND", Name: "Supreme Industries Ltd", Sector: "Industrials", BasePrice: 1701.24, Vol: 0.203, Drift: 0.101},
	{Ticker: "SPLPETRO", Name: "Supreme Petrochem Ltd", Sector: "Materials", BasePrice: 858.56, Vol: 0.224, Drift: 0.074},
	{Ticker: "SUZLON", Name: "Suzlon Energy Ltd", Sector: "Industrials", BasePrice: 1665.36, Vol: 0.197, Drift: 0.092},
	{Ticker: "SWANCORP", Name: "Swan Corp Ltd", Sector: "Materials", BasePrice: 1000, Vol: 0.234, Drift: 0.069},
	{Ticker: "SWIGGY", Name: "Swiggy Ltd", Sector: "Consumer", BasePrice: 766, Vol: 0.281, Drift: 0.127},
	{Ticker: "SYNGENE", Name: "Syngene International Ltd", Sector: "Healthcare", BasePrice: 2105.28, Vol: 0.143, Drift: 0.073},
	{Ticker: "SYRMA", Name: "Syrma SGS Technology Ltd", Sector: "Industrials", BasePrice: 2003.88, Vol: 0.304, Drift: 0.132},
	{Ticker: "TBOTEK", Name: "TBO Tek Ltd", Sector: "Consumer", BasePrice: 567.36, Vol: 0.225, Drift: 0.083},
	{Ticker: "TVSMOTOR", Name: "TVS Motor Company Ltd", Sector: "Auto", BasePrice: 2703.75, Vol: 0.241, Drift: 0.073},
	{Ticker: "TATACAP", Name: "Tata Capital Ltd", Sector: "Financials", BasePrice: 666.16, Vol: 0.163, Drift: 0.073},
	{Ticker: "TATACHEM", Name: "Tata Chemicals Ltd", Sector: "Materials", BasePrice: 1499.2, Vol: 0.268, Drift: 0.114},
	{Ticker: "TATACOMM", Name: "Tata Communications Ltd", Sector: "Telecom", BasePrice: 614.16, Vol: 0.203, Drift: 0.081},
	{Ticker: "TATAELXSI", Name: "Tata Elxsi Ltd", Sector: "IT", BasePrice: 1282.2, Vol: 0.185, Drift: 0.041},
	{Ticker: "TATAINVEST", Name: "Tata Investment Corporation Ltd", Sector: "Financials", BasePrice: 638.08, Vol: 0.162, Drift: 0.077},
	{Ticker: "TMCV", Name: "Tata Motors Ltd", Sector: "Industrials", BasePrice: 1329.96, Vol: 0.266, Drift: 0.114},
	{Ticker: "TATAPOWER", Name: "Tata Power Co. Ltd", Sector: "Utilities", BasePrice: 244.74, Vol: 0.187, Drift: 0.076},
	{Ticker: "TATATECH", Name: "Tata Technologies Ltd", Sector: "IT", BasePrice: 2103.15, Vol: 0.233, Drift: 0.1},
	{Ticker: "TTML", Name: "Tata Teleservices (Maharashtra) Ltd", Sector: "Telecom", BasePrice: 1299.52, Vol: 0.22, Drift: 0.066},
	{Ticker: "TECHNOE", Name: "Techno Electric & Engineering Company Ltd", Sector: "Industrials", BasePrice: 799.85, Vol: 0.308, Drift: 0.132},
	{Ticker: "TEGA", Name: "Tega Industries Ltd", Sector: "Industrials", BasePrice: 1921.2, Vol: 0.192, Drift: 0.096},
	{Ticker: "TEJASNET", Name: "Tejas Networks Ltd", Sector: "Telecom", BasePrice: 1107.12, Vol: 0.272, Drift: 0.11},
	{Ticker: "TENNIND", Name: "Tenneco Clean Air India Ltd", Sector: "Auto", BasePrice: 1943.25, Vol: 0.218, Drift: 0.066},
	{Ticker: "NIACL", Name: "The New India Assurance Company Ltd", Sector: "Financials", BasePrice: 1191.36, Vol: 0.211, Drift: 0.118},
	{Ticker: "RAMCOCEM", Name: "The Ramco Cements Ltd", Sector: "Materials", BasePrice: 2647.2, Vol: 0.202, Drift: 0.076},
	{Ticker: "THERMAX", Name: "Thermax Ltd", Sector: "Industrials", BasePrice: 1774.56, Vol: 0.285, Drift: 0.132},
	{Ticker: "TIMKEN", Name: "Timken India Ltd", Sector: "Industrials", BasePrice: 2038.2, Vol: 0.25, Drift: 0.145},
	{Ticker: "TITAGARH", Name: "Titagarh Rail Systems Ltd", Sector: "Industrials", BasePrice: 2016.36, Vol: 0.27, Drift: 0.13},
	{Ticker: "TORNTPHARM", Name: "Torrent Pharmaceuticals Ltd", Sector: "Healthcare", BasePrice: 1434.48, Vol: 0.191, Drift: 0.1},
	{Ticker: "TORNTPOWER", Name: "Torrent Power Ltd", Sector: "Utilities", BasePrice: 548.55, Vol: 0.229, Drift: 0.101},
	{Ticker: "TARIL", Name: "Transformers And Rectifiers (India) Ltd", Sector: "Industrials", BasePrice: 746.52, Vol: 0.209, Drift: 0.091},
	{Ticker: "TRAVELFOOD", Name: "Travel Food Services Ltd", Sector: "Consumer", BasePrice: 576.72, Vol: 0.313, Drift: 0.153},
	{Ticker: "TRIDENT", Name: "Trident Ltd", Sector: "Textiles", BasePrice: 348.75, Vol: 0.262, Drift: 0.084},
	{Ticker: "TRITURBINE", Name: "Triveni Turbine Ltd", Sector: "Industrials", BasePrice: 1077.24, Vol: 0.235, Drift: 0.084},
	{Ticker: "TIINDIA", Name: "Tube Investments of India Ltd", Sector: "Auto", BasePrice: 1385.55, Vol: 0.25, Drift: 0.1},
	{Ticker: "UCOBANK", Name: "UCO Bank", Sector: "Financials", BasePrice: 866.88, Vol: 0.241, Drift: 0.1},
	{Ticker: "UNOMINDA", Name: "UNO Minda Ltd", Sector: "Auto", BasePrice: 1434.3, Vol: 0.225, Drift: 0.076},
	{Ticker: "UPL", Name: "UPL Ltd", Sector: "Materials", BasePrice: 1424.32, Vol: 0.238, Drift: 0.071},
	{Ticker: "UTIAMC", Name: "UTI Asset Management Company Ltd", Sector: "Financials", BasePrice: 723.36, Vol: 0.212, Drift: 0.117},
	{Ticker: "UNIONBANK", Name: "Union Bank of India", Sector: "Financials", BasePrice: 581.92, Vol: 0.254, Drift: 0.099},
	{Ticker: "UBL", Name: "United Breweries Ltd", Sector: "FMCG", BasePrice: 1364.1, Vol: 0.139, Drift: 0.035},
	{Ticker: "UNITDSPR", Name: "United Spirits Ltd", Sector: "FMCG", BasePrice: 1555.2, Vol: 0.191, Drift: 0.087},
	{Ticker: "URBANCO", Name: "Urban Company Ltd", Sector: "Consumer", BasePrice: 1042.64, Vol: 0.316, Drift: 0.152},
	{Ticker: "USHAMART", Name: "Usha Martin Ltd", Sector: "Industrials", BasePrice: 1627.92, Vol: 0.218, Drift: 0.107},
	{Ticker: "VTL", Name: "Vardhman Textiles Ltd", Sector: "Textiles", BasePrice: 789.45, Vol: 0.214, Drift: 0.02},
	{Ticker: "VBL", Name: "Varun Beverages Ltd", Sector: "FMCG", BasePrice: 1272.45, Vol: 0.177, Drift: 0.063},
	{Ticker: "VEDL", Name: "Vedanta Ltd", Sector: "Materials", BasePrice: 786.2, Vol: 0.289, Drift: 0.078},
	{Ticker: "VIJAYA", Name: "Vijaya Diagnostic Centre Ltd", Sector: "Healthcare", BasePrice: 1492.2, Vol: 0.183, Drift: 0.062},
	{Ticker: "VMM", Name: "Vishal Mega Mart Ltd", Sector: "Consumer", BasePrice: 716.08, Vol: 0.258, Drift: 0.097},
	{Ticker: "IDEA", Name: "Vodafone Idea Ltd", Sector: "Telecom", BasePrice: 1297.44, Vol: 0.285, Drift: 0.125},
	{Ticker: "VOLTAS", Name: "Voltas Ltd", Sector: "Consumer", BasePrice: 2580.9, Vol: 0.221, Drift: 0.067},
	{Ticker: "WAAREEENER", Name: "Waaree Energies Ltd", Sector: "Industrials", BasePrice: 1805.76, Vol: 0.206, Drift: 0.08},
	{Ticker: "WELCORP", Name: "Welspun Corp Ltd", Sector: "Industrials", BasePrice: 2272.2, Vol: 0.274, Drift: 0.112},
	{Ticker: "WELSPUNLIV", Name: "Welspun Living Ltd", Sector: "Textiles", BasePrice: 394.9, Vol: 0.24, Drift: 0.056},
	{Ticker: "WHIRLPOOL", Name: "Whirlpool of India Ltd", Sector: "Consumer", BasePrice: 2532.15, Vol: 0.289, Drift: 0.102},
	{Ticker: "WOCKPHARMA", Name: "Wockhardt Ltd", Sector: "Healthcare", BasePrice: 1805.76, Vol: 0.201, Drift: 0.093},
	{Ticker: "YESBANK", Name: "Yes Bank Ltd", Sector: "Financials", BasePrice: 486.24, Vol: 0.235, Drift: 0.116},
	{Ticker: "ZFCVINDIA", Name: "ZF Commercial Vehicle Control Systems India Ltd", Sector: "Auto", BasePrice: 1857.45, Vol: 0.234, Drift: 0.076},
	{Ticker: "ZEEL", Name: "Zee Entertainment Enterprises Ltd", Sector: "Media", BasePrice: 227.19, Vol: 0.312, Drift: 0.087},
	{Ticker: "ZENTEC", Name: "Zen Technologies Ltd", Sector: "Industrials", BasePrice: 735.6, Vol: 0.205, Drift: 0.101},
	{Ticker: "ZENSARTECH", Name: "Zensar Technolgies Ltd", Sector: "IT", BasePrice: 2452.2, Vol: 0.209, Drift: 0.065},
	{Ticker: "ZYDUSLIFE", Name: "Zydus Lifesciences Ltd", Sector: "Healthcare", BasePrice: 1827.6, Vol: 0.178, Drift: 0.052},
	{Ticker: "ZYDUSWELL", Name: "Zydus Wellness Ltd", Sector: "FMCG", BasePrice: 2077.8, Vol: 0.209, Drift: 0.074},
	{Ticker: "ECLERX", Name: "eClerx Services Ltd", Sector: "Services", BasePrice: 808.64, Vol: 0.192, Drift: 0.098},

	// Not a NIFTY 50 constituent -- see this var's doc comment above for why
	// it's here anyway. BasePrice/Vol/Drift match AssetGold's entry in
	// assets.go exactly (same real instrument), so the synthetic fallback
	// agrees with itself regardless of which code path asks for it.
	{Ticker: AssetGold, Name: "Nippon India ETF Gold BeES", Sector: "Commodities", BasePrice: 117, Vol: 0.15, Drift: 0.12, IsETF: true},

	// Same reasoning as AssetGold immediately above, for the same reason:
	// this makes SILVERBEES reachable by any per-stock strategy's own
	// watchlist/ResolveUniverse path, not just the fixed asset-class sleeve
	// gold_silver_vol_target.go uses it for. BasePrice/Vol/Drift match
	// AssetSilver's entry in assets.go exactly.
	{Ticker: AssetSilver, Name: "Nippon India ETF Silver BeES", Sector: "Commodities", BasePrice: 207, Vol: 0.28, Drift: 0.10, IsETF: true},
}

var SymbolMap map[string]Symbol

func init() {
	SymbolMap = make(map[string]Symbol)
	for _, s := range NSESymbols {
		SymbolMap[s.Ticker] = s
	}
}

// Tickers returns just the ticker strings, in declaration order -- the
// universe the market data collector keeps current (see internal/marketfeed).
func Tickers() []string {
	out := make([]string, 0, len(NSESymbols))
	for _, s := range NSESymbols {
		out = append(out, s.Ticker)
	}
	return out
}

// CollectorSymbols is the full set of tickers the background feed
// (internal/marketfeed) should poll: every NSESymbols ticker, every
// asset-class FeedSymbol, and every signal-only ReferenceSeries key,
// deduplicated. Kept as one function rather than letting each caller in
// cmd/api/main.go concatenate Tickers() and AssetFeedSymbols() itself,
// because as of GOLDBEES those two lists now overlap (AssetGold's Key and one
// NSESymbols ticker are the same real instrument -- see NSESymbols' doc
// comment) -- an un-deduplicated concatenation would poll it twice every
// cycle for identical data, wasting a call against the collector's fixed
// daily budget for nothing.
//
// The reference keys being in here is what gets them collected AND deep-
// backfilled (cmd/api/main.go feeds this same list to marketfeed.DeepBackfill),
// which matters because GlobalCueGap wants years of US history to be worth
// deploying, not the ~300-bar rolling window the routine poll keeps. Note the
// collector only runs during NSE hours, when the US cash session is shut --
// that's harmless and in fact exactly right: it means the US bar on hand
// during an Indian session is always the previous US session's COMPLETED one.
func CollectorSymbols() []string {
	seen := make(map[string]bool, len(NSESymbols)+len(AssetClasses)+len(ReferenceSeriesList))
	out := make([]string, 0, len(NSESymbols)+len(AssetClasses)+len(ReferenceSeriesList))
	add := func(sym string) {
		if sym == "" || seen[sym] {
			return
		}
		seen[sym] = true
		out = append(out, sym)
	}
	for _, s := range NSESymbols {
		add(s.Ticker)
	}
	for _, sym := range AssetFeedSymbols() {
		add(sym)
	}
	for _, key := range ReferenceSeriesKeys() {
		add(key)
	}
	return out
}

func mulberry32(seed uint32) func() float64 {
	return func() float64 {
		seed = seed + 0x6d2b79f5
		var t uint32 = seed
		t = (t ^ (t >> 15)) * (t | 1)
		t ^= t + (t^(t>>7))*(t|61)
		return float64((t ^ (t >> 14))) / 4294967296.0
	}
}

func hashStr(s string) uint32 {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return h
}

func PriceAt(ticker string, ts int64) float64 {
	sym, ok := SymbolMap[ticker]
	if !ok {
		return 0
	}

	epoch := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano() / int64(time.Millisecond)
	dt := float64(ts-epoch) / (1000 * 60 * 60 * 24)
	if dt < 0 {
		dt = 0
	}

	regime := math.Sin((dt/90)*math.Pi*2) * 0.4
	drift := sym.Drift * (1 + regime)

	rand1 := mulberry32(hashStr(ticker) ^ uint32(ts/(1000*60*5)))
	steps := int(math.Min(2000, math.Max(1, math.Floor(dt*4))))
	logp := math.Log(sym.BasePrice)
	stepDays := dt / float64(steps)
	stepYear := stepDays / 252
	rand2 := mulberry32(hashStr(ticker))

	for i := 0; i < steps; i++ {
		u1 := math.Max(1e-9, rand2())
		u2 := rand2()
		z := math.Sqrt(-2*math.Log(u1)) * math.Cos(2*math.Pi*u2)
		logp += (drift-0.5*sym.Vol*sym.Vol)*stepYear + sym.Vol*math.Sqrt(stepYear)*z
	}

	jitter := (rand1() - 0.5) * sym.Vol * 0.05
	price := math.Exp(logp) * (1 + jitter)

	return math.Max(1, price)
}

type Candle struct {
	Ts     int64   `json:"ts"`
	Open   float64 `json:"open"`
	High   float64 `json:"high"`
	Low    float64 `json:"low"`
	Close  float64 `json:"close"`
	Volume int64   `json:"volume"`
}

func GetCandles(ticker string, count int, intervalMs int64) []Candle {
	now := time.Now().UnixNano() / int64(time.Millisecond)
	out := make([]Candle, 0, count)

	randVol := mulberry32(hashStr(ticker) ^ uint32(now/(1000*60*60*24)))

	for i := count - 1; i >= 0; i-- {
		ts := now - int64(i)*intervalMs
		closePrice := PriceAt(ticker, ts)
		openPrice := PriceAt(ticker, ts-intervalMs)

		highPrice := math.Max(openPrice, closePrice) * (1 + randVol()*0.003)
		lowPrice := math.Min(openPrice, closePrice) * (1 - randVol()*0.003)
		vol := int64(500000 + randVol()*500000)

		out = append(out, Candle{
			Ts:     ts,
			Open:   openPrice,
			High:   highPrice,
			Low:    lowPrice,
			Close:  closePrice,
			Volume: vol,
		})
	}
	return out
}
