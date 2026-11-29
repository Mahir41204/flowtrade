# Motilal Oswal OpenAPI — Complete Endpoint Reference

Source: https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction

## Base URLs

| Environment | Base URL |
|---|---|
| Production (REST) | `https://openapi.motilaloswal.com` |
| UAT/Test (REST) | `https://openapi.motilaloswaluat.com` |
| Production WebSocket | `wss://openapi.motilaloswal.com/ws` (marked WIP in docs — verify before relying on it) |
| UAT WebSocket | `wss://uatopenapi.motilaloswal.com/ws` |

⚠️ Note: two slightly different UAT hostnames appear across MO's own docs for login specifically (`uattrade.motilaloswaluat.com` vs `uattrade.motilaloswal.com:83`). Use the one confirmed on your API portal dashboard.

---

## Common Header Parameters (required on every call except login)

| Header | Example | Notes |
|---|---|---|
| Accept | `application/json` | |
| User-Agent | `MOSL/V.1.1.0` | |
| Authorization | `774aac4a0a8846cc865d7df05c095b13_M` | authtoken from login |
| ApiKey | your app's API key | |
| ClientLocalIp | `1.2.3.4` | |
| ClientPublicIp | `1.2.3.4` | |
| MacAddress | `00:00:00:00:00:00` | |
| SourceId | `WEB`\|`MOBILE`\|`DESKTOP` | |
| vendorinfo | client code or vendor short name | |
| osname / osversion | e.g. `Windows 10` / `10.0.19041` | |
| devicemodel / manufacturer | | |
| productname / productversion | your product's name/version | |
| installedappid | mandatory for DESKTOP/MOBILE | |
| imeino | mandatory for MOBILE | |
| browsername / browserversion | mandatory for WEB | |
| apisecretkey | your API secret | |
| accesstoken | from Generate Access Token call | |

Standard response shape:
```json
{ "status": "SUCCESS", "message": "...", "errorcode": "", "data": {} }
```

---

## 1. Authentication / Profile

| Action | Method | Endpoint |
|---|---|---|
| Login (portal redirect) | GET (browser) | `https://invest.motilaloswal.com/OpenAPI/Login.aspx?apikey={apikey}` (UAT: `uattrade.motilaloswaluat.com`) |
| Login through API (direct) | POST | `/rest/login/v7/authdirectapi` |
| Generate Access Token | POST | `/rest/login/v1/getaccesstoken` |
| Resend OTP | POST | `/rest/login/v5/resendotp` |
| Verify OTP | POST | `/rest/login/v5/verifyotp` |
| Get Profile | POST | `/rest/login/v5/getprofile` |
| Logout | POST | `/rest/login/v5/logout` |

**authdirectapi** password field = `SHA256(password + apikey)`. Body needs `userid`, `password`, `2FA` (DOB dd/mm/yyyy), and either `totp` (6-digit code) or omit for OTP flow.

Auth token expires daily at 6 AM (exchange compliance) — build a daily re-auth step into your Go scheduler.

---

## 2. Orders

| Action | Method | Endpoint |
|---|---|---|
| Place Order | POST | `/rest/trans/v2/placeorder` |
| Modify Order | POST | `/rest/trans/v5/modifyorder` |
| Cancel Order | POST | `/rest/trans/v2/cancelorder` |
| Order Book | POST | `/rest/book/v5/getorderbook` |
| Trade Book | POST | `/rest/book/v4/gettradebook` |
| Order Detail (by uniqueorderid) | POST | `/rest/book/v5/getorderdetailbyuniqueorderid` |
| Trade Detail (by uniqueorderid) | POST | `/rest/book/v4/gettradedetailbyuniqueorderid` |

**Place Order body:** `exchange`, `symboltoken`, `buyorsell` (BUY/SELL), `ordertype` (LIMIT/MARKET/STOPLOSS), `producttype` (NORMAL/DELIVERY/SELLFROMDP/VALUEPLUS/BTST/MTF), `orderduration` (DAY/GTC/GTD/IOC), `price`, `triggerprice`, `quantityinlot`, `disclosedquantity`, `amoorder` (Y/N), `goodtilldate`, `algoid`, `tag`, `participantcode`.

**Modify Order body:** `uniqueorderid`, `newordertype`, `neworderduration`, `newprice`, `newtriggerprice`, `newquantityinlot`, `newdisclosedquantity`, `newgoodtilldate`, `lastmodifiedtime`, and `qtytradedtoday`. The last two values come from the current order-book row and are sent back to guard against modifying stale order state. Only attempt a change after confirming the broker order is in a modifiable status; the adapter currently permits `Sent`, `Confirm`, and `Partial`, and stops when the order-book state or concurrency fields are unavailable. A successful modify response means the request was accepted for processing, not that a fill occurred; reconcile from the order book afterward.

MO's `algoid` is an exchange/API identifier, not FlowTrade's local audit ID. The adapter records its own automation tag (`rf-auto`) and does not send `OrderRequest.AlgoID` as the broker's `algoid` field.

Response gives `uniqueorderid` — save this, it's what you use for modify/cancel/detail lookups.

---

## 3. Portfolio

| Action | Method | Endpoint |
|---|---|---|
| Holdings (DP) | POST | `/rest/report/v3/getdpholding` |
| Positions | POST | `/rest/book/v4/getposition` |
| Position Conversion | POST | `/rest/trans/v2/positionconversion` |
| Position Detail | POST | `/rest/book/v4/getpositiondetail` |

---

## 4. Margin / Limits

| Action | Method | Endpoint |
|---|---|---|
| Margin Summary | POST | `/rest/report/v3/getreportmarginsummary` |
| Margin Detail | POST | `/rest/report/v3/getreportmargindetail` |

---

## 5. Market Data

| Action | Method | Endpoint |
|---|---|---|
| LTP / Quote | POST | `/rest/report/v3/getltpdata` |
| EOD data (OHLCV, JSON) | POST | `/rest/report/v3/geteoddatabyexchangename` |
| EOD data (CSV) | GET | `/geteoddatacsv?name={exchangename}` |
| Index list (JSON) | POST | `/rest/report/v3/getindexdatabyexchangename` |
| Index list (CSV) | GET | `/getindexdatacsv?name={BSE\|NSE}` |
| Index LTP | POST | `/rest/report/v3/getindexltpdata` |
| DPR (daily price range, NIFTY/BANKNIFTY) | POST | `/rest/report/v3/getdprvalues` |
| DPR (CSV) | GET | `/getdprcsv?symbol={NIFTY\|BANKNIFTY}` |

⚠️ LTP values (open/high/low/close/ltp) are returned **in paisa**, not rupees — divide by 100.

---

## 6. Master Data (Scrip/Instrument)

| Action | Method | Endpoint |
|---|---|---|
| Scrip list by exchange (JSON) | POST | `/rest/report/v3/getscripsbyexchangename` |
| Scrip list by exchange (CSV) | GET | `/getscripmastercsv?name={exchangename}` |

`exchangename` values: `NSE`, `BSE`, `NSEFO`, `NSECD`, `MCX`, `BSEFO`, `NCDEX`, `NSECO`, `BSECO`.

The scrip-master response includes an instrument-level `ticksize`. Price rounding for marketable limits and stop-limit prices must use this per-instrument value; a missing or invalid tick size is not safe to replace with a global constant.

This is how you resolve human-readable symbols → `symboltoken` for order placement. Worth caching/refreshing this daily in FlowTrade rather than hitting it per-request.

---

## 7. Reference / Misc

| Action | Method | Endpoint |
|---|---|---|
| Participant Detail | POST | `/rest/report/v3/getparticipantsdetail` |
| Brokerage Detail | POST | `/rest/report/v3/getbrokeragedetail` |

---

## 8. Real-time: WebSocket Broadcast (market data)

Connect after auth, then call client-library functions:
- `Mofsl.connect()`
- `Mofsl.IndexRegister("NSE"|"BSE")` / `Mofsl.IndexUnregister(...)`
- `Mofsl.Register("BSE"|"NSE", "CASH"|"DERIVATIVES", scripcode)` / `Mofsl.UnRegister(...)`

Quote packet types you'll receive: `DayOHLC`, `LTP`, `DPR`, `MarketDepth`, `OpenInterest`, `Index`.

## 9. Real-time: Trade WebSocket (order/trade status)

Endpoint: `wss://uatopenapi.motilaloswal.com/ws` (UAT) / `wss://openapi.motilaloswal.com/ws` (Live, WIP per docs)

After connecting, send auth JSON:
```json
{ "clientid": "AA020", "authtoken": "auth_token", "apikey": "api_key" }
```
Then subscribe via `action`: `TradeSubscribe`, `TradeUnsubscribe`, `OrderSubscribe`, `OrderUnsubscribe`, `logout`, `heartbeat`.

## 10. Webhook (alternative to WebSocket for trade status)

| Method | Endpoint |
|---|---|
| GET | `/webhook` (prod) / same path on UAT host |

Body: `{ "clientid", "authtoken", "apikey" }` → returns trade status JSON pushes.

---

## Official SDKs (may save you from hand-rolling the Go client)

- C#/.NET: https://github.com/motradingapi/DotNetSDK.git
- Python: https://github.com/motradingapi/PythonSDK.git
- Node.js: https://github.com/motradingapi/NodeJSSDK.git
- Java: https://github.com/motradingapi/JavaSDK.git

No official Go SDK — but the Python/Node ones are worth skimming for request-signing and header-construction details before you write the Go client from scratch, since the docs are a bit thin on things like exact IP/MAC header enforcement behavior in practice.

---

## Key Parameter Constants

| Parameter | Values |
|---|---|
| Ordertype | LIMIT, MARKET, STOPLOSS |
| Producttype | NORMAL, DELIVERY, VALUEPLUS, SELLFROMDP, BTST |
| Exchange | NSE, BSE, NSEFO, NSECD, MCX, BSEFO |
| Buyorsell | BUY, SELL |
| Orderduration | DAY, GTC, GTD, IOC |
| Order Status | Unknown, Sent, Confirm, Cancel, Partial, Traded, Rejected, Error |

Full error code table (MO1xxx/MO2xxx/MO8xxx series) is in the source doc if you want to build proper error-handling mappings in Go — happy to pull that into a separate file too if useful.

---

## Things worth double-checking directly with MOFSL before you go live

1. Whether the Live WebSocket (`wss://openapi.motilaloswal.com/ws`) is actually production-ready — MO's own docs flag it "(WIP)".
2. The exact UAT login hostname — conflicting values appear across MO's FAQ vs main docs.
3. Rate limits — not specified in the public docs; ask `tradingapi@motilaloswal.com` directly since you're building automated/algo order flow.
4. Static IP requirement — some third-party integration guides (AutoTrader, Stocks Developer) mention static IP setup as a prerequisite for the trading API; confirm if this applies to direct API integration too.
