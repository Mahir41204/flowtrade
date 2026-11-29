# Risk gate failure modes

Risk checks protect new exposure. A missing or unreadable required state is a
rejection, never an approval. Exits that reduce exposure retain their own
documented handling.

| Required state | Failure behaviour | Evidence |
| --- | --- | --- |
| Trade history for automation capital budget | Rejects the proposed exposure and returns a reason. | `risk/budget.go`; `risk/failclosed_test.go` |
| Account trade/equity history for circuit breaker | Halts new exposure when drawdown cannot be calculated. | `risk/drawdown.go`; `risk/failclosed_test.go` |
| Automation trade history and held lots for drawdown suspension | Blocks new exposure if the read fails. Current unrealized P&L is marked from available prices; missing prices hold at cost. | `risk/gates.go`; `risk/drawdown_test.go`; `risk/failclosed_test.go` |
| Automation's held positions for validation | Rejects when held lots cannot be verified. | `risk/pipeline.go`; `risk/failclosed_test.go` |
| User risk settings | The documented first-run defaults apply only when no settings row exists. Other read failures skip automated evaluation, leave resting paper orders unfilled, reject manual/place/modify/flatten actions, and prevent risk-gated liquidation. | `engine/engine.go`; `engine/risk_settings_test.go`; `api/handlers/manual_trade.go`; `api/handlers/manual_trade_intent_test.go`; `api/handlers/risk.go` |
| Pending live order state | Automated runtime blocks on a DB error, an unresolved submission intent, an unresolved protective-stop submission, or a broker order in a non-terminal state. A confirmed resting protective stop does not block the position it guards. | `engine/live.go`; `engine/live_order_intent_test.go`; `engine/live_protective_stop_test.go` |
| Broker positions/cash for a manual live order | Rejects before order submission if the broker cannot provide required state. | `api/handlers/manual_trade.go` (`brokerRiskState`) |

## Drawdown semantics

Account circuit breakers use available portfolio/trade history. Per-automation
suspension adds current unrealized P&L for the automation's reconstructed open
lots when a current price is available. The historical running peak is based
on realized P&L because the database does not store a past marked-to-market
equity series. A missing current price values that lot at cost. This is safer
than treating an unknown asset as worthless, but can understate a current loss
when its price feed is missing; the live stale-price gate remains a separate
control.

## Remaining review

- Verify account drawdown and suspension behaviour under actual database
  outages and restore/restart scenarios in an isolated integration environment.
- Review every manual and automated order path for consistent suspension,
  pending-order, and exit semantics.
- Risk-settings query failures now fail closed. Verify this behavior during
  isolated database outage and restart exercises, including how an operator
  clears an unresolved protective-stop submission.
- Validate stale-price thresholds and emergency shutdown recovery end to end.
- Do not interpret these tests as a guarantee against broker, database, or
  market-data outages in production.
