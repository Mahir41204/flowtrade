package broker

import "sync"

// callCounters tracks one broker code's real API-call outcomes -- order
// placements and session resolutions, the two broker interactions that
// actually leave this app (see handlers.Metrics for where these surface).
// Plain integers behind one package-level mutex, not sync/atomic per field
// like engine.tickMetrics: the broker code set is small and calls happen
// at human/order cadence (nothing here is a hot path the way a request
// middleware is), so a single mutex protecting a handful of counters costs
// nothing worth avoiding it for.
type callCounters struct {
	OrdersPlaced  int64
	OrdersFailed  int64
	SessionOK     int64
	SessionFailed int64
}

var (
	metricsMu sync.Mutex
	metrics   = map[string]*callCounters{}
)

func countersFor(brokerCode string) *callCounters {
	c, ok := metrics[brokerCode]
	if !ok {
		c = &callCounters{}
		metrics[brokerCode] = c
	}
	return c
}

// RecordOrderPlaced counts one order-placement ATTEMPT'S outcome for
// brokerCode -- called from every call site that actually invokes
// Broker.PlaceOrder (see engine.LiveRuntime's place/placeProtectiveStop and
// handlers.placeViaBroker), regardless of whether the order originated
// from an automation or a manual trade: this counts calls to the broker,
// not orders by origin.
func RecordOrderPlaced(brokerCode string, success bool) {
	metricsMu.Lock()
	defer metricsMu.Unlock()
	c := countersFor(brokerCode)
	if success {
		c.OrdersPlaced++
	} else {
		c.OrdersFailed++
	}
}

// RecordSessionResolve counts one brokersession.Resolve outcome for
// brokerCode -- a climbing SessionFailed count with a healthy
// OrdersPlaced/OrdersFailed ratio points at a credential/session problem
// specifically (expired hosted-login, wrong stored password after a
// broker-side reset), not a broker API or market problem.
func RecordSessionResolve(brokerCode string, success bool) {
	metricsMu.Lock()
	defer metricsMu.Unlock()
	c := countersFor(brokerCode)
	if success {
		c.SessionOK++
	} else {
		c.SessionFailed++
	}
}

// Snapshot returns a defensive copy of every broker code's counters seen so
// far this process -- read by handlers.Metrics on each scrape. Copied
// (not returning the live map/pointers) so a scrape can never race a
// concurrent Record* call mutating the same struct it's reading.
func Snapshot() map[string]callCounters {
	metricsMu.Lock()
	defer metricsMu.Unlock()
	out := make(map[string]callCounters, len(metrics))
	for code, c := range metrics {
		out[code] = *c
	}
	return out
}
