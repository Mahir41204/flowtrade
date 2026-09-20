package marketdata

import (
	"sort"
	"strings"
	"time"
)

// -----------------------------------------------------------------------------
// NSE SINGLE-STOCK FUTURES CATALOG
// -----------------------------------------------------------------------------
// This is the third kind of price series in this package, after NSESymbols (the
// tradeable cash-equity universe) and AssetClasses (the fixed ETF sleeves).
// A FUTContract is a *continuous* single-stock futures series: one internal
// ticker per underlying (e.g. "RELIANCE-FUT"), backed by a back-adjusted
// near-month price history that internal/marketfeed reconstructs from NSE's
// end-of-day F&O bhavcopy (see marketfeed.SyncFuturesDay / BuildContinuous).
//
// DELIBERATELY SEPARATE from NSESymbols/SymbolMap/CollectorSymbols():
//
//   - The Yahoo collector, DeepBackfill, engine.buildUniverseCandles's equity
//     loop, engine.checkDataGate's half-of-universe math, backtest.loadUniverse,
//     and the MarketFeedDailyCallBudget all size themselves off len(NSESymbols).
//     Appending ~190 futures tickers there would silently break every one of
//     those. Futures ride their own list, their own data-gate, and their own
//     (keyless, EOD) data source.
//   - A "-FUT" ticker is a distinct string from its underlying, so a blended
//     portfolio holds "RELIANCE" and "RELIANCE-FUT" as two independent rows
//     with no unique-index collision (models.Position idx_portfolio_symbol).
//
// LOT SIZES. NSE revises stock-futures lot sizes roughly quarterly. The LotSize
// on each seed entry below is a *bootstrap hint* only -- used for cold-start
// sizing before any bhavcopy sync has run. The authoritative, point-in-time lot
// size comes from the bhavcopy's own board-lot column, stored on
// models.FutureContractBar.LotSize and accumulated into LotHistory; LotSizeAsOf
// walks that history. The daily sync raises an OpsAlert (AlertSourceDataFeed)
// whenever a live bhavcopy row's lot size disagrees with FUTContractMap, and
// `cmd/futsync -regen-catalog` prints a refreshed FUTUnderlyings block from the
// latest bhavcopy for a human to paste here -- the same "re-derive, don't
// hand-maintain" convention NSESymbols already follows.
//
// The list below is the full current F&O single-stock-futures universe (210
// names as of the 2026-09-20 regen) rather than a hand-picked subset -- NSE
// revises this list too, so re-run `cmd/futsync -regen-catalog` against a
// fresh bhavcopy periodically rather than assuming it stays complete forever.
// -----------------------------------------------------------------------------

// futuresTickerSuffix is appended to an equity ticker to form the internal
// continuous futures ticker. Kept as a constant so IsFuturesSymbol / UnderlyingOf
// and the marketfeed loader agree on exactly one spelling.
const futuresTickerSuffix = "-FUT"

// LotRevision is one point-in-time lot-size fact, newest-last. Populated by the
// bhavcopy sync from the exchange's own board-lot column, so a 10-year backtest
// sizes each period with the lot size that was actually in force then (lot
// sizes have moved materially -- e.g. RELIANCE has been 250, 500 and back).
type LotRevision struct {
	// EffectiveFrom is an IST calendar date, "2006-01-02".
	EffectiveFrom string
	LotSize       int
}

// FUTContract is one catalogued single-stock future, keyed by its continuous
// internal ticker.
type FUTContract struct {
	// Ticker is the internal continuous ticker, e.g. "RELIANCE-FUT". This is
	// what gets written into orders/trades/positions and looked up in
	// engine.StrategyContext.Candles.
	Ticker string
	// Underlying is the cash-equity ticker, e.g. "RELIANCE". Matches an
	// NSESymbols entry when one exists (it does for every F&O-eligible name).
	Underlying string
	// NSESymbol is the symbol as it appears in the NSE F&O bhavcopy's
	// TckrSymb / SYMBOL column, on the rare occasion it differs from
	// Underlying. Empty means "same as Underlying".
	NSESymbol string
	Name      string
	Sector    string
	// LotSize is the current board lot (units per lot) -- a bootstrap hint;
	// see this file's header. Runtime truth comes from LotHistory / the
	// stored FutureContractBar rows.
	LotSize    int
	LotHistory []LotRevision
}

// nseSymbol returns the symbol to match against a bhavcopy row.
func (c FUTContract) nseSymbol() string {
	if c.NSESymbol != "" {
		return c.NSESymbol
	}
	return c.Underlying
}

// FUTUnderlyings is the checked-in catalog -- regenerated 2026-09-20 via
// `cmd/futsync -regen-catalog` from the NSE F&O bhavcopy dated 2026-09-18,
// 210 underlyings (up from the original 48-name hand-picked liquid-core
// seed). LotSize values are current as of that bhavcopy and are bootstrap
// hints only; see this file's header for the authoritative runtime source.
var FUTUnderlyings = []FUTContract{
	{Underlying: "360ONE", Name: "360 ONE WAM Ltd", Sector: "Financials", LotSize: 500},
	{Underlying: "ABB", Name: "ABB India Ltd", Sector: "Industrials", LotSize: 125},
	{Underlying: "ABCAPITAL", Name: "Aditya Birla Capital Ltd", Sector: "Financials", LotSize: 3100},
	{Underlying: "ADANIENSOL", Name: "Adani Energy Solutions Ltd", Sector: "Utilities", LotSize: 675},
	{Underlying: "ADANIENT", Name: "Adani Enterprises", Sector: "Conglomerate", LotSize: 309},
	{Underlying: "ADANIGREEN", Name: "Adani Green Energy Ltd", Sector: "Utilities", LotSize: 600},
	{Underlying: "ADANIPORTS", Name: "Adani Ports & SEZ", Sector: "Infrastructure", LotSize: 475},
	{Underlying: "ADANIPOWER", Name: "Adani Power Ltd", Sector: "Utilities", LotSize: 3550},
	{Underlying: "ALKEM", Name: "Alkem Laboratories Ltd", Sector: "Healthcare", LotSize: 125},
	{Underlying: "AMBER", Name: "Amber Enterprises India Ltd", Sector: "Consumer", LotSize: 100},
	{Underlying: "AMBUJACEM", Name: "Ambuja Cements Ltd", Sector: "Materials", LotSize: 1200},
	{Underlying: "ANGELONE", Name: "Angel One Ltd", Sector: "Financials", LotSize: 2500},
	{Underlying: "APLAPOLLO", Name: "APL Apollo Tubes Ltd", Sector: "Industrials", LotSize: 350},
	{Underlying: "APOLLOHOSP", Name: "Apollo Hospitals", Sector: "Healthcare", LotSize: 125},
	{Underlying: "ASHOKLEY", Name: "Ashok Leyland Ltd", Sector: "Industrials", LotSize: 5000},
	{Underlying: "ASIANPAINT", Name: "Asian Paints", Sector: "Consumer", LotSize: 250},
	{Underlying: "ASTRAL", Name: "Astral Ltd", Sector: "Industrials", LotSize: 425},
	{Underlying: "ATHERENERG", Name: "Ather Energy Ltd", Sector: "Auto", LotSize: 375},
	{Underlying: "AUBANK", Name: "AU Small Finance Bank Ltd", Sector: "Financials", LotSize: 1000},
	{Underlying: "AUROPHARMA", Name: "Aurobindo Pharma Ltd", Sector: "Healthcare", LotSize: 550},
	{Underlying: "AXISBANK", Name: "Axis Bank", Sector: "Financials", LotSize: 625},
	{Underlying: "BAJAJ-AUTO", Name: "Bajaj Auto", Sector: "Auto", LotSize: 75},
	{Underlying: "BAJAJFINSV", Name: "Bajaj Finserv", Sector: "Financials", LotSize: 300},
	{Underlying: "BAJAJHLDNG", Name: "Bajaj Holdings & Investment Ltd", Sector: "Financials", LotSize: 75},
	{Underlying: "BAJFINANCE", Name: "Bajaj Finance", Sector: "Financials", LotSize: 750},
	{Underlying: "BANDHANBNK", Name: "Bandhan Bank Ltd", Sector: "Financials", LotSize: 3600},
	{Underlying: "BANKBARODA", Name: "Bank of Baroda", Sector: "Financials", LotSize: 2925},
	{Underlying: "BANKINDIA", Name: "Bank of India", Sector: "Financials", LotSize: 5200},
	{Underlying: "BDL", Name: "Bharat Dynamics Ltd", Sector: "Industrials", LotSize: 425},
	{Underlying: "BEL", Name: "Bharat Electronics", Sector: "Industrials", LotSize: 1425},
	{Underlying: "BHARATFORG", Name: "Bharat Forge Ltd", Sector: "Auto", LotSize: 500},
	{Underlying: "BHARTIARTL", Name: "Bharti Airtel", Sector: "Telecom", LotSize: 475},
	{Underlying: "BHEL", Name: "Bharat Heavy Electricals Ltd", Sector: "Industrials", LotSize: 2625},
	{Underlying: "BIOCON", Name: "Biocon Ltd", Sector: "Healthcare", LotSize: 2500},
	{Underlying: "BLUESTARCO", Name: "Blue Star Ltd", Sector: "Consumer", LotSize: 325},
	{Underlying: "BOSCHLTD", Name: "Bosch Ltd", Sector: "Auto", LotSize: 25},
	{Underlying: "BPCL", Name: "Bharat Petroleum Corporation Ltd", Sector: "Energy", LotSize: 1975},
	{Underlying: "BRITANNIA", Name: "Britannia Industries Ltd", Sector: "FMCG", LotSize: 125},
	{Underlying: "BSE", Name: "BSE Ltd", Sector: "Financials", LotSize: 200},
	{Underlying: "CAMS", Name: "Computer Age Management Services Ltd", Sector: "Financials", LotSize: 825},
	{Underlying: "CANBK", Name: "Canara Bank", Sector: "Financials", LotSize: 6750},
	{Underlying: "CDSL", Name: "Central Depository Services (India) Ltd", Sector: "Financials", LotSize: 475},
	{Underlying: "CGPOWER", Name: "CG Power and Industrial Solutions Ltd", Sector: "Industrials", LotSize: 850},
	{Underlying: "CHOLAFIN", Name: "Cholamandalam Investment and Finance Company Ltd", Sector: "Financials", LotSize: 625},
	{Underlying: "CIPLA", Name: "Cipla", Sector: "Pharma", LotSize: 425},
	{Underlying: "COALINDIA", Name: "Coal India", Sector: "Energy", LotSize: 1350},
	{Underlying: "COCHINSHIP", Name: "Cochin Shipyard Ltd", Sector: "Industrials", LotSize: 400},
	{Underlying: "COFORGE", Name: "Coforge Ltd", Sector: "IT", LotSize: 475},
	{Underlying: "COLPAL", Name: "Colgate Palmolive (India) Ltd", Sector: "FMCG", LotSize: 275},
	{Underlying: "CONCOR", Name: "Container Corporation of India Ltd", Sector: "Services", LotSize: 1250},
	{Underlying: "CROMPTON", Name: "Crompton Greaves Consumer Electricals Ltd", Sector: "Consumer", LotSize: 2150},
	{Underlying: "CUMMINSIND", Name: "Cummins India Ltd", Sector: "Industrials", LotSize: 200},
	{Underlying: "DABUR", Name: "Dabur India Ltd", Sector: "FMCG", LotSize: 1250},
	{Underlying: "DELHIVERY", Name: "Delhivery Ltd", Sector: "Services", LotSize: 2075},
	{Underlying: "DIVISLAB", Name: "Divi's Laboratories Ltd", Sector: "Healthcare", LotSize: 100},
	{Underlying: "DIXON", Name: "Dixon Technologies (India) Ltd", Sector: "Consumer", LotSize: 50},
	{Underlying: "DLF", Name: "DLF Ltd", Sector: "Real Estate", LotSize: 950},
	{Underlying: "DMART", Name: "Avenue Supermarts Ltd", Sector: "Consumer", LotSize: 150},
	{Underlying: "DRREDDY", Name: "Dr. Reddy's Laboratories", Sector: "Pharma", LotSize: 625},
	{Underlying: "EICHERMOT", Name: "Eicher Motors", Sector: "Auto", LotSize: 100},
	{Underlying: "ETERNAL", Name: "Eternal", Sector: "Consumer Internet", LotSize: 2425},
	{Underlying: "FEDERALBNK", Name: "Federal Bank Ltd", Sector: "Financials", LotSize: 2500},
	{Underlying: "FORCEMOT", Name: "Force Motors Ltd", Sector: "Auto", LotSize: 25},
	{Underlying: "FORTIS", Name: "Fortis Healthcare Ltd", Sector: "Healthcare", LotSize: 775},
	{Underlying: "GAIL", Name: "GAIL (India) Ltd", Sector: "Energy", LotSize: 3550},
	{Underlying: "GLENMARK", Name: "Glenmark Pharmaceuticals Ltd", Sector: "Healthcare", LotSize: 375},
	{Underlying: "GMRAIRPORT", Name: "GMR Airports Ltd", Sector: "Services", LotSize: 6975},
	{Underlying: "GODFRYPHLP", Name: "Godfrey Phillips India Ltd", Sector: "FMCG", LotSize: 275},
	{Underlying: "GODREJCP", Name: "Godrej Consumer Products Ltd", Sector: "FMCG", LotSize: 500},
	{Underlying: "GODREJPROP", Name: "Godrej Properties Ltd", Sector: "Real Estate", LotSize: 325},
	{Underlying: "GRASIM", Name: "Grasim Industries", Sector: "Materials", LotSize: 250},
	{Underlying: "GVT&D", Name: "GE Vernova T&D India Ltd", Sector: "Industrials", LotSize: 125},
	{Underlying: "HAL", Name: "Hindustan Aeronautics Ltd", Sector: "Industrials", LotSize: 150},
	{Underlying: "HAVELLS", Name: "Havells India Ltd", Sector: "Consumer", LotSize: 500},
	{Underlying: "HCLTECH", Name: "HCL Technologies", Sector: "IT", LotSize: 400},
	{Underlying: "HDFCAMC", Name: "HDFC Asset Management Company Ltd", Sector: "Financials", LotSize: 300},
	{Underlying: "HDFCBANK", Name: "HDFC Bank", Sector: "Financials", LotSize: 650},
	{Underlying: "HDFCLIFE", Name: "HDFC Life Insurance", Sector: "Financials", LotSize: 1100},
	{Underlying: "HEROMOTOCO", Name: "Hero MotoCorp Ltd", Sector: "Auto", LotSize: 150},
	{Underlying: "HINDALCO", Name: "Hindalco Industries", Sector: "Materials", LotSize: 700},
	{Underlying: "HINDPETRO", Name: "Hindustan Petroleum Corporation Ltd", Sector: "Energy", LotSize: 2025},
	{Underlying: "HINDUNILVR", Name: "Hindustan Unilever", Sector: "FMCG", LotSize: 300},
	{Underlying: "HINDZINC", Name: "Hindustan Zinc Ltd", Sector: "Materials", LotSize: 1225},
	{Underlying: "HYUNDAI", Name: "Hyundai Motor India Ltd", Sector: "Auto", LotSize: 275},
	{Underlying: "ICICIBANK", Name: "ICICI Bank", Sector: "Financials", LotSize: 700},
	{Underlying: "ICICIGI", Name: "ICICI Lombard General Insurance Company Ltd", Sector: "Financials", LotSize: 325},
	{Underlying: "ICICIPRULI", Name: "ICICI Prudential Life Insurance Company Ltd", Sector: "Financials", LotSize: 925},
	{Underlying: "IDEA", Name: "Vodafone Idea Ltd", Sector: "Telecom", LotSize: 71475},
	{Underlying: "IDFCFIRSTB", Name: "IDFC First Bank Ltd", Sector: "Financials", LotSize: 9275},
	{Underlying: "IEX", Name: "Indian Energy Exchange Ltd", Sector: "Financials", LotSize: 4350},
	{Underlying: "INDHOTEL", Name: "Indian Hotels Co. Ltd", Sector: "Consumer", LotSize: 1000},
	{Underlying: "INDIANB", Name: "Indian Bank", Sector: "Financials", LotSize: 1000},
	{Underlying: "INDIGO", Name: "IndiGo", Sector: "Aviation", LotSize: 150},
	{Underlying: "INDUSINDBK", Name: "IndusInd Bank Ltd", Sector: "Financials", LotSize: 700},
	{Underlying: "INDUSTOWER", Name: "Indus Towers Ltd", Sector: "Telecom", LotSize: 1700},
	{Underlying: "INFY", Name: "Infosys", Sector: "IT", LotSize: 400},
	{Underlying: "INOXWIND", Name: "Inox Wind Ltd", Sector: "Industrials", LotSize: 6400},
	{Underlying: "IOC", Name: "Indian Oil Corporation Ltd", Sector: "Energy", LotSize: 4875},
	{Underlying: "IREDA", Name: "Indian Renewable Energy Development Agency Ltd", Sector: "Financials", LotSize: 4525},
	{Underlying: "IRFC", Name: "Indian Railway Finance Corporation Ltd", Sector: "Financials", LotSize: 5425},
	{Underlying: "ITC", Name: "ITC Ltd.", Sector: "FMCG", LotSize: 1725},
	{Underlying: "JINDALSTEL", Name: "Jindal Steel Ltd", Sector: "Materials", LotSize: 625},
	{Underlying: "JIOFIN", Name: "Jio Financial Services", Sector: "Financials", LotSize: 2350},
	{Underlying: "JSWENERGY", Name: "JSW Energy Ltd", Sector: "Utilities", LotSize: 1075},
	{Underlying: "JSWSTEEL", Name: "JSW Steel", Sector: "Materials", LotSize: 675},
	{Underlying: "JUBLFOOD", Name: "Jubilant Foodworks Ltd", Sector: "Consumer", LotSize: 1250},
	{Underlying: "KALYANKJIL", Name: "Kalyan Jewellers India Ltd", Sector: "Consumer", LotSize: 1350},
	{Underlying: "KAYNES", Name: "Kaynes Technology India Ltd", Sector: "Industrials", LotSize: 150},
	{Underlying: "KEI", Name: "KEI Industries Ltd", Sector: "Industrials", LotSize: 175},
	{Underlying: "KFINTECH", Name: "Kfin Technologies Ltd", Sector: "Financials", LotSize: 575},
	{Underlying: "KOTAKBANK", Name: "Kotak Mahindra Bank", Sector: "Financials", LotSize: 2000},
	{Underlying: "KPITTECH", Name: "KPIT Technologies Ltd", Sector: "IT", LotSize: 775},
	{Underlying: "LAURUSLABS", Name: "Laurus Labs Ltd", Sector: "Healthcare", LotSize: 850},
	{Underlying: "LICHSGFIN", Name: "LIC Housing Finance Ltd", Sector: "Financials", LotSize: 1000},
	{Underlying: "LICI", Name: "Life Insurance Corporation of India", Sector: "Financials", LotSize: 1400},
	{Underlying: "LODHA", Name: "Lodha Developers Ltd", Sector: "Real Estate", LotSize: 625},
	{Underlying: "LT", Name: "Larsen & Toubro", Sector: "Industrials", LotSize: 175},
	{Underlying: "LTF", Name: "L&T Finance Ltd", Sector: "Financials", LotSize: 2250},
	{Underlying: "LTM", Name: "LTM Ltd", Sector: "IT", LotSize: 150},
	{Underlying: "LUPIN", Name: "Lupin Ltd", Sector: "Healthcare", LotSize: 425},
	{Underlying: "M&M", Name: "Mahindra & Mahindra", Sector: "Auto", LotSize: 200},
	{Underlying: "MAHABANK", Name: "Bank of Maharashtra", Sector: "Financials", LotSize: 6500},
	{Underlying: "MANAPPURAM", Name: "Manappuram Finance Ltd", Sector: "Financials", LotSize: 3000},
	{Underlying: "MANKIND", Name: "Mankind Pharma Ltd", Sector: "Healthcare", LotSize: 250},
	{Underlying: "MARICO", Name: "Marico Ltd", Sector: "FMCG", LotSize: 1200},
	{Underlying: "MARUTI", Name: "Maruti Suzuki", Sector: "Auto", LotSize: 50},
	{Underlying: "MAXHEALTH", Name: "Max Healthcare", Sector: "Healthcare", LotSize: 525},
	{Underlying: "MAZDOCK", Name: "Mazagoan Dock Shipbuilders Ltd", Sector: "Industrials", LotSize: 225},
	{Underlying: "MCX", Name: "Multi Commodity Exchange of India Ltd", Sector: "Financials", LotSize: 225},
	{Underlying: "MFSL", Name: "Max Financial Services Ltd", Sector: "Financials", LotSize: 400},
	{Underlying: "MOTHERSON", Name: "Samvardhana Motherson International Ltd", Sector: "Auto", LotSize: 6150},
	{Underlying: "MOTILALOFS", Name: "Motilal Oswal Financial Services Ltd", Sector: "Financials", LotSize: 775},
	{Underlying: "MPHASIS", Name: "MphasiS Ltd", Sector: "IT", LotSize: 275},
	{Underlying: "MUTHOOTFIN", Name: "Muthoot Finance Ltd", Sector: "Financials", LotSize: 275},
	{Underlying: "NAM-INDIA", Name: "Nippon Life India Asset Management Ltd", Sector: "Financials", LotSize: 625},
	{Underlying: "NATIONALUM", Name: "National Aluminium Co. Ltd", Sector: "Materials", LotSize: 1875},
	{Underlying: "NAUKRI", Name: "Info Edge (India) Ltd", Sector: "Consumer", LotSize: 550},
	{Underlying: "NBCC", Name: "NBCC (India) Ltd", Sector: "Industrials", LotSize: 6500},
	{Underlying: "NESTLEIND", Name: "Nestle India", Sector: "FMCG", LotSize: 500},
	{Underlying: "NHPC", Name: "NHPC Ltd", Sector: "Utilities", LotSize: 6950},
	{Underlying: "NMDC", Name: "NMDC Ltd", Sector: "Materials", LotSize: 6750},
	{Underlying: "NTPC", Name: "NTPC", Sector: "Utilities", LotSize: 1500},
	{Underlying: "NYKAA", Name: "FSN E-Commerce Ventures Ltd", Sector: "Consumer", LotSize: 3125},
	{Underlying: "OBEROIRLTY", Name: "Oberoi Realty Ltd", Sector: "Real Estate", LotSize: 350},
	{Underlying: "OFSS", Name: "Oracle Financial Services Software Ltd", Sector: "IT", LotSize: 100},
	{Underlying: "OIL", Name: "Oil India Ltd", Sector: "Energy", LotSize: 1400},
	{Underlying: "ONGC", Name: "Oil & Natural Gas Corp", Sector: "Energy", LotSize: 2250},
	{Underlying: "PAGEIND", Name: "Page Industries Ltd", Sector: "Textiles", LotSize: 20},
	{Underlying: "PATANJALI", Name: "Patanjali Foods Ltd", Sector: "FMCG", LotSize: 1075},
	{Underlying: "PAYTM", Name: "One 97 Communications Ltd", Sector: "Financials", LotSize: 725},
	{Underlying: "PERSISTENT", Name: "Persistent Systems Ltd", Sector: "IT", LotSize: 125},
	{Underlying: "PETRONET", Name: "Petronet LNG Ltd", Sector: "Energy", LotSize: 1900},
	{Underlying: "PFC", Name: "Power Finance Corporation Ltd", Sector: "Financials", LotSize: 1300},
	{Underlying: "PGEL", Name: "PG Electroplast Ltd", Sector: "Consumer", LotSize: 950},
	{Underlying: "PHOENIXLTD", Name: "Phoenix Mills Ltd", Sector: "Real Estate", LotSize: 350},
	{Underlying: "PIDILITIND", Name: "Pidilite Industries Ltd", Sector: "Materials", LotSize: 500},
	{Underlying: "PIIND", Name: "PI Industries Ltd", Sector: "Materials", LotSize: 175},
	{Underlying: "PNB", Name: "Punjab National Bank", Sector: "Financials", LotSize: 8000},
	{Underlying: "PNBHOUSING", Name: "PNB Housing Finance Ltd", Sector: "Financials", LotSize: 650},
	{Underlying: "POLICYBZR", Name: "PB Fintech Ltd", Sector: "Financials", LotSize: 350},
	{Underlying: "POLYCAB", Name: "Polycab India Ltd", Sector: "Industrials", LotSize: 125},
	{Underlying: "POWERGRID", Name: "Power Grid Corp", Sector: "Utilities", LotSize: 1900},
	{Underlying: "POWERINDIA", Name: "Hitachi Energy India Ltd", Sector: "Industrials", LotSize: 25},
	{Underlying: "PREMIERENE", Name: "Premier Energies Ltd", Sector: "Industrials", LotSize: 650},
	{Underlying: "PRESTIGE", Name: "Prestige Estates Projects Ltd", Sector: "Real Estate", LotSize: 450},
	{Underlying: "RADICO", Name: "Radico Khaitan Ltd", Sector: "FMCG", LotSize: 150},
	{Underlying: "RBLBANK", Name: "RBL Bank Ltd", Sector: "Financials", LotSize: 3175},
	{Underlying: "RECLTD", Name: "REC Ltd", Sector: "Financials", LotSize: 1575},
	{Underlying: "RELIANCE", Name: "Reliance Industries", Sector: "Energy", LotSize: 500},
	{Underlying: "RVNL", Name: "Rail Vikas Nigam Ltd", Sector: "Industrials", LotSize: 1925},
	{Underlying: "SAGILITY", Name: "Sagility Ltd", Sector: "IT", LotSize: 12000},
	{Underlying: "SAIL", Name: "Steel Authority of India Ltd", Sector: "Materials", LotSize: 4700},
	{Underlying: "SBICARD", Name: "SBI Cards and Payment Services Ltd", Sector: "Financials", LotSize: 800},
	{Underlying: "SBILIFE", Name: "SBI Life Insurance", Sector: "Financials", LotSize: 375},
	{Underlying: "SBIN", Name: "State Bank of India", Sector: "Financials", LotSize: 750},
	{Underlying: "SHREECEM", Name: "Shree Cement Ltd", Sector: "Materials", LotSize: 25},
	{Underlying: "SHRIRAMFIN", Name: "Shriram Finance", Sector: "Financials", LotSize: 825},
	{Underlying: "SIEMENS", Name: "Siemens Ltd", Sector: "Industrials", LotSize: 175},
	{Underlying: "SOLARINDS", Name: "Solar Industries India Ltd", Sector: "Materials", LotSize: 50},
	{Underlying: "SONACOMS", Name: "Sona BLW Precision Forgings Ltd", Sector: "Auto", LotSize: 1225},
	{Underlying: "SRF", Name: "SRF Ltd", Sector: "Materials", LotSize: 200},
	{Underlying: "SUNPHARMA", Name: "Sun Pharma", Sector: "Pharma", LotSize: 350},
	{Underlying: "SUPREMEIND", Name: "Supreme Industries Ltd", Sector: "Industrials", LotSize: 175},
	{Underlying: "SUZLON", Name: "Suzlon Energy Ltd", Sector: "Industrials", LotSize: 12700},
	{Underlying: "SWIGGY", Name: "Swiggy Ltd", Sector: "Consumer", LotSize: 1825},
	{Underlying: "TATACONSUM", Name: "Tata Consumer Products", Sector: "FMCG", LotSize: 550},
	{Underlying: "TATAELXSI", Name: "Tata Elxsi Ltd", Sector: "IT", LotSize: 125},
	{Underlying: "TATAPOWER", Name: "Tata Power Co. Ltd", Sector: "Utilities", LotSize: 1450},
	{Underlying: "TATASTEEL", Name: "Tata Steel", Sector: "Materials", LotSize: 2750},
	{Underlying: "TCS", Name: "Tata Consultancy Services", Sector: "IT", LotSize: 225},
	{Underlying: "TECHM", Name: "Tech Mahindra", Sector: "IT", LotSize: 600},
	{Underlying: "TIINDIA", Name: "Tube Investments of India Ltd", Sector: "Auto", LotSize: 200},
	{Underlying: "TITAN", Name: "Titan Company", Sector: "Consumer", LotSize: 175},
	{Underlying: "TMPV", Name: "Tata Motors Passenger Vehicles", Sector: "Auto", LotSize: 1600},
	{Underlying: "TORNTPHARM", Name: "Torrent Pharmaceuticals Ltd", Sector: "Healthcare", LotSize: 125},
	{Underlying: "TRENT", Name: "Trent", Sector: "Consumer", LotSize: 225},
	{Underlying: "TVSMOTOR", Name: "TVS Motor Company Ltd", Sector: "Auto", LotSize: 175},
	{Underlying: "ULTRACEMCO", Name: "UltraTech Cement", Sector: "Materials", LotSize: 50},
	{Underlying: "UNIONBANK", Name: "Union Bank of India", Sector: "Financials", LotSize: 4425},
	{Underlying: "UNITDSPR", Name: "United Spirits Ltd", Sector: "FMCG", LotSize: 400},
	{Underlying: "UNOMINDA", Name: "UNO Minda Ltd", Sector: "Auto", LotSize: 550},
	{Underlying: "UPL", Name: "UPL Ltd", Sector: "Materials", LotSize: 1355},
	{Underlying: "VBL", Name: "Varun Beverages Ltd", Sector: "FMCG", LotSize: 1275},
	{Underlying: "VEDL", Name: "Vedanta Ltd", Sector: "Materials", LotSize: 1150},
	{Underlying: "VMM", Name: "Vishal Mega Mart Ltd", Sector: "Consumer", LotSize: 4850},
	{Underlying: "VOLTAS", Name: "Voltas Ltd", Sector: "Consumer", LotSize: 375},
	{Underlying: "WAAREEENER", Name: "Waaree Energies Ltd", Sector: "Industrials", LotSize: 175},
	{Underlying: "WIPRO", Name: "Wipro", Sector: "IT", LotSize: 3000},
	{Underlying: "YESBANK", Name: "Yes Bank Ltd", Sector: "Financials", LotSize: 31100},
	{Underlying: "ZYDUSLIFE", Name: "Zydus Lifesciences Ltd", Sector: "Healthcare", LotSize: 900},
}

var (
	// FUTSymbols is the futures universe expressed as []Symbol so the risk
	// engine's findSymbol / sectorNotionalHeld and engine's
	// filterKnownSymbols work over it unchanged. Ticker is the "-FUT" string;
	// Sector/BasePrice/Vol/Drift are copied from the underlying equity (they
	// only ever feed the synthetic generator, which futures never reach).
	FUTSymbols []Symbol
	// FUTSymbolMap indexes FUTSymbols by "-FUT" ticker.
	FUTSymbolMap map[string]Symbol
	// FUTContractMap indexes the catalog by "-FUT" ticker.
	FUTContractMap map[string]FUTContract
)

func init() {
	FUTSymbols = make([]Symbol, 0, len(FUTUnderlyings))
	FUTSymbolMap = make(map[string]Symbol, len(FUTUnderlyings))
	FUTContractMap = make(map[string]FUTContract, len(FUTUnderlyings))

	seen := make(map[string]bool, len(FUTUnderlyings))
	for _, c := range FUTUnderlyings {
		if c.Underlying == "" {
			continue
		}
		c.Ticker = c.Underlying + futuresTickerSuffix
		if seen[c.Ticker] {
			continue // dedupe -- the seed list has a couple of accidental repeats
		}
		seen[c.Ticker] = true

		sector := c.Sector
		base, vol, drift := 0.0, 0.0, 0.0
		if u, ok := SymbolMap[c.Underlying]; ok {
			if sector == "" {
				sector = u.Sector
			}
			base, vol, drift = u.BasePrice, u.Vol, u.Drift
		}
		c.Sector = sector

		FUTContractMap[c.Ticker] = c
		sym := Symbol{
			Ticker:    c.Ticker,
			Name:      c.Name + " (Futures)",
			Sector:    sector,
			BasePrice: base,
			Vol:       vol,
			Drift:     drift,
		}
		FUTSymbols = append(FUTSymbols, sym)
		FUTSymbolMap[c.Ticker] = sym
	}

	sort.Slice(FUTSymbols, func(i, j int) bool { return FUTSymbols[i].Ticker < FUTSymbols[j].Ticker })
}

// IsFuturesSymbol reports whether ticker is a catalogued single-stock future.
func IsFuturesSymbol(ticker string) bool {
	_, ok := FUTContractMap[ticker]
	return ok
}

// FuturesTickerFor returns the continuous futures ticker for an equity
// underlying ("RELIANCE" -> "RELIANCE-FUT"), and whether that future is
// catalogued.
func FuturesTickerFor(underlying string) (string, bool) {
	t := underlying + futuresTickerSuffix
	_, ok := FUTContractMap[t]
	return t, ok
}

// UnderlyingOf returns the cash-equity ticker for a futures ticker
// ("RELIANCE-FUT" -> "RELIANCE"), or "" if ticker is not a catalogued future.
func UnderlyingOf(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.Underlying
	}
	if strings.HasSuffix(ticker, futuresTickerSuffix) {
		// Not catalogued, but structurally a futures ticker -- strip the
		// suffix so callers matching bhavcopy rows still get the right key.
		return strings.TrimSuffix(ticker, futuresTickerSuffix)
	}
	return ""
}

// FuturesTickers returns every catalogued "-FUT" ticker, sorted.
func FuturesTickers() []string {
	out := make([]string, 0, len(FUTSymbols))
	for _, s := range FUTSymbols {
		out = append(out, s.Ticker)
	}
	return out
}

// LotSizeFor returns the current board lot (in units) for a futures ticker, or
// 1 for anything that is not a catalogued future -- so every existing
// whole-share caller keeps its exact behaviour by passing a symbol this
// returns 1 for.
func LotSizeFor(ticker string) float64 {
	if c, ok := FUTContractMap[ticker]; ok && c.LotSize > 0 {
		return float64(c.LotSize)
	}
	return 1
}

// LotSizeAsOf returns the lot size that was in force for ticker on the given
// date, walking LotHistory (newest-last). Falls back to LotSizeFor when the
// history has no entry at or before `when` (or none at all). Used by the
// backtest so a long replay sizes each period with a period-correct lot.
func LotSizeAsOf(ticker string, when time.Time) float64 {
	c, ok := FUTContractMap[ticker]
	if !ok {
		return 1
	}
	day := when.Format("2006-01-02")
	best := 0
	for _, r := range c.LotHistory {
		if r.LotSize <= 0 {
			continue
		}
		if r.EffectiveFrom <= day {
			best = r.LotSize // history is newest-last; keep the latest that qualifies
		}
	}
	if best > 0 {
		return float64(best)
	}
	return LotSizeFor(ticker)
}

// FuturesSectorFor returns the sector classification for a futures ticker
// (inherited from the underlying), or "" if unknown.
func FuturesSectorFor(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.Sector
	}
	return ""
}

// NSESymbolForFutures returns the NSE F&O bhavcopy symbol to match against for
// a catalogued futures ticker.
func NSESymbolForFutures(ticker string) string {
	if c, ok := FUTContractMap[ticker]; ok {
		return c.nseSymbol()
	}
	return UnderlyingOf(ticker)
}
