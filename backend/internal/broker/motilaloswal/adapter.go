package motilaloswal

import "context"

// Client (constructed via New in client.go) already implements every
// data-shaped broker.Broker method: Quotes/Candles in marketdata.go,
// Positions/Holdings/Balance/PlaceOrder/CancelOrder/OrderBook in trading.go.
// This file adds only the three identity/lifecycle methods the interface
// also requires, so *Client satisfies broker.Broker in full.

func (c *Client) Code() string        { return "motilal_oswal" }
func (c *Client) DisplayName() string { return "Motilal Oswal" }

// Connect validates the Market Data session (the credential pair Connect
// flows realistically have available -- see docs/description.md's
// "authentication, session management" adapter responsibility). Interactive
// (trading) credentials are validated lazily, the first time a trading
// method is called, since they're commonly added later (see trading.go).
func (c *Client) Connect(ctx context.Context) error {
	_, err := c.marketDataToken(ctx)
	return err
}
