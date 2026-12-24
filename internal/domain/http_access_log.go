package domain

import "time"

// HTTPAccessEntry records a proxy response without request data beyond its method, Domain and path.
type HTTPAccessEntry struct {
	At              time.Time `json:"at"`
	Method          string    `json:"method"`
	Domain          string    `json:"domain"`
	Path            string    `json:"path"`
	Status          int       `json:"status"`
	FirstResponseMS float64   `json:"first_response_ms"`
}
