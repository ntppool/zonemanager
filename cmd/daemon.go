package cmd

import (
	"context"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/zones"
)

// buildResult describes one written zone file.
type buildResult struct {
	Report report.Report
	Serial int64
	Bytes  int
}

// buildFunc builds and writes the zone file for time t.
type buildFunc func(ctx context.Context, t time.Time) (buildResult, error)

// daemon runs builds on a schedule and tracks whether a zone file has
// been written.
type daemon struct {
	build   buildFunc
	metrics *metrics

	written atomic.Bool // a zone file has been written
}

func newDaemon(build buildFunc, m *metrics) *daemon {
	return &daemon{build: build, metrics: m}
}

// cycle runs one build for now and records the outcome. A failed build
// leaves the last good zone file and the readiness state as they were.
// A build that ends because ctx is done (shutdown) returns its error but
// isn't counted or timed as a build.
func (d *daemon) cycle(ctx context.Context, now time.Time) error {
	start := time.Now()
	res, err := d.build(ctx, now)
	if err != nil && ctx.Err() != nil {
		slog.InfoContext(ctx, "build stopped", "time", now.UTC().Format(time.RFC3339), "err", err)
		return err
	}
	d.metrics.duration.Observe(time.Since(start).Seconds())
	if err != nil {
		d.metrics.builds.WithLabelValues("error").Inc()
		slog.ErrorContext(ctx, "build failed", "time", now.UTC().Format(time.RFC3339), "err", err)
		return err
	}
	d.metrics.builds.WithLabelValues("ok").Inc()
	d.metrics.record(res, now)
	d.written.Store(true)
	return nil
}

// ready is the readiness and startup handler: 200 once a zone file has
// been written, 503 before that. It sets only the status; the health
// server writes its standard JSON body.
func (d *daemon) ready(w http.ResponseWriter, _ *http.Request) {
	if !d.written.Load() {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// run builds now and then again at each nextRun until ctx is done. A
// failed build doesn't stop it.
func (d *daemon) run(ctx context.Context, interval, slot time.Duration) error {
	// The loop condition matters: when a build runs past the next
	// scheduled time, the timer and ctx.Done are both ready and select
	// may pick the timer.
	for ctx.Err() == nil {
		now := time.Now()
		_ = d.cycle(ctx, now) // logged and counted by cycle

		select {
		case <-ctx.Done():
		case <-time.After(time.Until(nextRun(now, interval, slot))):
		}
	}
	return nil
}

// nextRun is the time of the build after one at now: now+interval or the
// start of the next slot, whichever is earlier.
func nextRun(now time.Time, interval, slot time.Duration) time.Time {
	boundary := zones.SlotStart(zones.Slot(now, slot)+1, slot)
	if next := now.Add(interval); next.Before(boundary) {
		return next
	}
	return boundary
}
