package main

import (
	"github.com/prometheus/client_golang/prometheus"
)

// Prometheus metrics (package scope)
var (
	durationHist = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "apicache_upstream_duration_seconds",
			Help:    "Duration of upstream requests handled by apicache.",
			Buckets: prometheus.DefBuckets,
		},
		[]string{"frm_host", "path", "status"},
	)
	payloadHist = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Name:    "apicache_upstream_payload_bytes",
			Help:    "Payload size in bytes of upstream responses handled by apicache.",
			Buckets: prometheus.ExponentialBuckets(256, 2, 12),
		},
		[]string{"frm_host", "path", "status"},
	)
	requestsCtr = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "apicache_upstream_requests_total",
			Help: "Total upstream requests handled by apicache.",
		},
		[]string{"frm_host", "path", "status"},
	)
	cacheRequestCtr = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Name: "apicache_cache_requests_total",
			Help: "Requests served by the cache server, partitioned by cache outcome.",
		},
		[]string{"outcome"}, // values: hit, miss
	)
)

// RegisterMetrics registers all metrics. Ignore AlreadyRegistered errors.
func RegisterMetrics() {
	_ = prometheus.Register(durationHist)
	_ = prometheus.Register(payloadHist)
	_ = prometheus.Register(requestsCtr)
	_ = prometheus.Register(cacheRequestCtr)
}
