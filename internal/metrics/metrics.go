// Package metrics exports Prometheus metrics for monitoring zbx-partman operation.
package metrics

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry — a separate registry to avoid pulling in default Go runtime metrics
// for short-lived cron runs.
var (
	reg = prometheus.NewRegistry()

	PartitionsCreated = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "zbx_partman_partitions_created_total",
		Help: "Number of partitions created, by table.",
	}, []string{"table"})

	PartitionsDropped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "zbx_partman_partitions_dropped_total",
		Help: "Number of partitions dropped, by table.",
	}, []string{"table"})

	Errors = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "zbx_partman_errors_total",
		Help: "Number of errors during partition management, by phase.",
	}, []string{"phase"})

	RunDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "zbx_partman_run_duration_seconds",
		Help:    "Duration of partition management run, by phase.",
		Buckets: prometheus.DefBuckets,
	}, []string{"phase"})

	LastSuccessUnix = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "zbx_partman_last_success_unix",
		Help: "Unix timestamp of last successful run.",
	})
)

func init() {
	reg.MustRegister(PartitionsCreated, PartitionsDropped, Errors, RunDuration, LastSuccessUnix)
}

// Serve starts an HTTP server exposing /metrics. Blocks until the context is cancelled.
func Serve(ctx context.Context, addr string, log *slog.Logger) error {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.HandlerFor(reg, promhttp.HandlerOpts{Registry: reg}))
	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("metrics endpoint started", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}
