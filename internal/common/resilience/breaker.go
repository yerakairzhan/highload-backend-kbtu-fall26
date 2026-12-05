// Package resilience holds the circuit breaker shared by the Redis and Kafka
// clients.
package resilience

import (
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/sony/gobreaker/v2"
)

// NewBreaker opens after 5 failures in a row: calls then fail at once instead
// of each waiting for its timeout on a dependency that is down. After 5 s it
// lets one trial call through; if that succeeds, it closes again.
func NewBreaker(name string) *gobreaker.CircuitBreaker[any] {
	return gobreaker.NewCircuitBreaker[any](gobreaker.Settings{
		Name:        name,
		MaxRequests: 1,
		Timeout:     5 * time.Second,
		ReadyToTrip: func(c gobreaker.Counts) bool { return c.ConsecutiveFailures >= 5 },
		OnStateChange: func(name string, from, to gobreaker.State) {
			log.Warnf("Circuit breaker %q: %s -> %s", name, from, to)
		},
	})
}
