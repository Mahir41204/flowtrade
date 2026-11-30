# Manual verification checklist

This is the running record of verification that requires a broker-controlled
environment, operator access, or an end-to-end exercise that the automated
test suite cannot establish. Do not mark a row complete without recording
the evidence requested below.

Reviewed: 2026-11-30.

## Current status

- **Broker configuration and sandbox/UAT runs:** Intentionally deferred
  until all non-broker implementation and local verification work across the
  phases is complete. Do not configure or connect a broker during the current
  workstream. No broker order was submitted or queried during this review.
- **Reason:** The workspace `backend/.env` selects
  `MOTILAL_ENVIRONMENT=production`; Upstox sandbox mode/token are not
  configured. No broker order was submitted or queried during this review.
- **Safety decision:** Do not run the application’s broker workflows from
  the current environment. Configure an isolated test instance before any
  broker request. The `.env` credential values and database contents were
  not opened or copied into this report.
- **Upstox documentation check:** Upstox currently lists sandbox-enabled
  Place, Modify, and Cancel Order APIs. This makes sandbox verification
  possible. Adapter support now requires explicit sandbox configuration; the
  app must be restarted in a non-production environment with an Upstox
  sandbox-app token before verification. See [Upstox order API verification](upstox-order-api-reference.md).

## Mandatory isolation gate

Complete these steps before manual broker testing:

- [ ] Use a separate local test process and disposable database/schema; do
  not point the test process at production or a user's normal app database.
- [ ] Confirm the selected broker environment in the effective runtime
  configuration, not only in an example file. Record the exact base host with
  secrets and account identifiers removed.
- [ ] For Motilal Oswal, explicitly select UAT and confirm requests route to
  `https://openapi.motilaloswaluat.com`. The current workspace selects
  production, so this check must fail until configuration is corrected.
- [ ] For Upstox, set `UPSTOX_ENVIRONMENT=sandbox` and
  `UPSTOX_SANDBOX_ACCESS_TOKEN` from a freshly generated sandbox app token
  in a non-production runtime. The sandbox uses the documented V3 hosts with
  that token. Do not substitute the standard OAuth token; verify
  Place/Modify/Cancel only until other endpoints are confirmed sandbox-enabled.
- [ ] Connect Upstox from the Brokers page and confirm the connection uses
  sandbox mode; verify that a pre-existing OAuth session is rejected while
  sandbox mode is selected and that OAuth login is unavailable in that mode.
- [ ] Confirm no live broker connection is selected, no production endpoint
  is reachable from the test configuration, and the API keys/session tokens
  are not written to logs, screenshots, or this record.
- [ ] Record tester, date/time with timezone, commit, broker environment,
  sanitized host, and test database identity.

If any item cannot be confirmed, stop without submitting an order and record
the reason under the test case.

## Deferred final gate: broker lifecycle tests

Run these only after all non-broker phases and their local verification are
complete, and only after the isolation gate is complete. This deferral is a
sequencing decision; it does not waive any broker verification requirement.
Use the smallest accepted sandbox/UAT quantity and a test instrument the
broker explicitly supports. Broker UAT behavior is not proof of production
execution behavior.

| ID | Manual check | Pass evidence | Status |
| --- | --- | --- | --- |
| BRK-01 | Place a basic order and verify FlowTrade persists its local intent before the broker call, then saves the broker order ID and returned status. | Sanitized request/response and local order row before/after; broker order-book row when the sandbox endpoint accepts the sandbox token. | Not run |
| BRK-02 | Cancel a working order and verify broker terminal status is reconciled locally without duplicate trade/P&L entries. | Broker cancel response and later order-book status; local state and trade rows. | Not run |
| BRK-03 | Modify a working order using valid broker-supported quantity and price changes; confirm FlowTrade and broker agree on the final order. | Before/after order-book snapshots and local order record. | Not run |
| BRK-04 | Submit a stop-limit order with valid trigger/limit relationship; verify broker acceptance, trigger behavior, and reported status. | Sanitized payload, broker acknowledgement, order-book lifecycle. | Not run |
| BRK-05 | Cause or obtain a partial entry fill. Verify the protective stop quantity equals only the broker-confirmed filled quantity. | Entry filled quantity and linked stop quantity from broker and local DB. | Blocked pending controllable partial-fill UAT |
| BRK-06 | Increase the entry’s filled quantity after an initial partial fill. Verify FlowTrade modifies the existing stop in place, confirms its total quantity from the broker order book, and blocks further actions while the result is unresolved. | Ordered broker snapshots showing the original stop, modify request/acknowledgement, confirmed total and filled quantity, no duplicate stop, and behavior under timeout or status/quantity mismatch. | Deferred: final broker gate; local regression added, run pending |
| BRK-07 | Race stop cancellation against a strategy exit. Confirm FlowTrade does not submit the market exit until stop cancellation is confirmed; confirm no orphaned stop remains afterward. | Timestamped cancel response/order-book state, exit order, final positions and open orders. | Not run |
| BRK-08 | For Motilal UAT, confirm order-book, positions, holdings, and cash/margin responses parse into FlowTrade values. For Upstox, perform only against endpoints explicitly marked sandbox-enabled; account/portfolio reads may need sanitized captured responses or a separate non-trading verification route if the sandbox does not expose them. | Sanitized raw response fixtures and normalized FlowTrade values checked against the broker UI/API or documented sandbox response. | Not run |
| BRK-09 | With an isolated broker test connection, verify a stale/missing stored market bar rejects an exposure-increasing manual live buy before broker submission, including a limit buy whose user-provided limit is valid. Confirm a fresh bar still passes the freshness stage and a reducing sell remains available during the data outage. | Local rejected buy and response for stale data; broker order book confirms no buy submission; fresh-bar and reducing-sell evidence. | Not run |
| BRK-10 | With an isolated test account holding a long position, verify administrator flatten-all can submit its market close when the market-data store has no fresh bar. Verify unavailable risk settings, an active kill switch, failed initial position/order reads leave resting orders untouched. Verify a failed cancel skips the close for that symbol while other symbols continue; with checks passing, confirm positions are reread after cancellation before close submission. | Fault-injected missing/stale feed and each preflight/cancel failure, broker open-order snapshots before/after, preflight and post-cancel position snapshots, market close acknowledgement, and final broker position/order state. | Not run |

If a broker sandbox cannot produce partial fills or trigger events, mark that
scenario **not verifiable in that sandbox**. Keep deterministic adapter tests
for the state machine, and retain the live deployment blocker until an
approved controlled verification route exists. Never infer a fill from an
accepted submission.

## Restart, outage, and reconciliation exercises

Use an isolated database and a controllable test broker/proxy. These tests
must not be induced by interrupting a production order flow.

| ID | Manual check | Pass evidence | Status |
| --- | --- | --- | --- |
| REC-01 | Restart after persisting `submitting` but before calling the broker. Confirm reconciliation/operator handling does not blindly resend the order. | Local intent, restart logs, no second broker submission, explicit resolution record. | Not run |
| REC-02 | Simulate broker acceptance followed by a lost response or process restart before saving the broker ID. Confirm the order remains visibly unresolved and blocks another action. | Fault-injection point, broker-side order, local unresolved intent, blocked follow-up decision. | Not run |
| REC-03 | Restart after acknowledgement but before fill reconciliation. Confirm later broker order-book state updates status and accounting exactly once. | Broker order history, local status transitions, trade ledger before/after repeated reconciliation. | Not run |
| REC-04 | Simulate broker order-book, positions, holdings, and database read failures independently. Confirm the run reports errors/discrepancies and never records a clean reconciliation. | Injected failure, reconciliation run status, discrepancy rows, logs. | Not run |
| REC-05 | Simulate a database outage while loading risk settings. Confirm automated evaluation skips, resting paper orders do not fill, and manual order/modify/liquidation calls are rejected. | Injected DB error, API response/status, no broker call, no fill. | Automated regression tests pass; manual outage exercise not run |
| REC-06 | Verify operator resolution for a submission with no broker order ID and a protective-stop submission with unknown outcome. The MFA-protected trading-ops endpoint may link an order ID only after the operator finds it in the broker order book; it keeps the local state unresolved until a later reconciliation confirms broker state. | Broker order-book evidence, audited local link, later reconciliation state, and engine behavior remaining blocked until confirmation. | Implementation added; regression tests pending; broker exercise deferred to final gate |

## Evidence record for each run

Copy and complete this block for every manual run:

```text
Test ID:
Result: PASS / FAIL / BLOCKED / NOT VERIFIABLE IN SANDBOX
Tester:
Date/time and timezone:
Commit:
Broker and environment:
Sanitized API host:
Isolated database/schema identity:
Order identifiers (sandbox/UAT only):
Sanitized request/response evidence location:
FlowTrade local state before/after:
Broker state before/after:
Logs or fault-injection evidence location:
Unexpected behavior / discrepancy:
Follow-up issue:
```

Keep raw credentials, access tokens, TOTP values, personal account details,
and production order identifiers out of this file and attached evidence.

## Broker documentation checked

- Motilal Oswal publishes separate UAT endpoints in its [official API
  documentation](https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction)
  and [FAQ](https://invest.motilaloswal.com/moAPI/APIDocumentation/FAQ).
- Upstox documents sandbox setup and sandbox-enabled order APIs in its
  [Sandbox documentation](https://upstox.com/developer/api-documentation/sandbox/)
  and [Place Order V3 reference](https://upstox.com/developer/api-documentation/v3/place-order/).

Documentation review establishes endpoint availability only; it does not
verify this application’s behavior against either broker.
