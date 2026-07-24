package broker

import "sync"

var (
	mu       sync.RWMutex
	registry = map[string]Broker{}
)

// Register adds (or replaces) the adapter for its own Code(). Real
// adapters are constructed with their config and registered explicitly in
// cmd/api/main.go -- unlike the strategy registry, brokers need runtime
// config (API keys, base URLs) to construct, so they can't self-register
// via a dependency-free init().
func Register(b Broker) {
	mu.Lock()
	defer mu.Unlock()
	registry[b.Code()] = b
}

// Get looks up a broker by its stored BrokerConnection.Broker code.
func Get(code string) (Broker, bool) {
	mu.RLock()
	defer mu.RUnlock()
	b, ok := registry[code]
	return b, ok
}

// Codes lists every registered broker code (real or stub).
func Codes() []string {
	mu.RLock()
	defer mu.RUnlock()
	codes := make([]string, 0, len(registry))
	for c := range registry {
		codes = append(codes, c)
	}
	return codes
}
