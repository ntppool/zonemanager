package cmd

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/zones"
)

func TestNextRun(t *testing.T) {
	at := func(s string) time.Time {
		t.Helper()
		v, err := time.Parse(time.RFC3339, "2026-12-10T"+s+"Z")
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, tc := range []struct {
		interval time.Duration
		now      string
		want     string
	}{
		{3 * time.Minute, "10:00:00", "10:03:00"},
		{3 * time.Minute, "10:13:30", "10:15:00"},
		{3 * time.Minute, "10:14:59", "10:15:00"},
		{3 * time.Minute, "10:15:00", "10:18:00"},
		{20 * time.Minute, "10:01:00", "10:15:00"},
	} {
		got := nextRun(at(tc.now), tc.interval, 15*time.Minute)
		if want := at(tc.want); !got.Equal(want) {
			t.Errorf("nextRun(%s, %s) = %s, want %s", tc.now, tc.interval, got.Format(time.TimeOnly), want.Format(time.TimeOnly))
		}
	}
}

// readyCode returns the status code d.ready writes.
func readyCode(d *daemon) int {
	rec := httptest.NewRecorder()
	d.ready(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	return rec.Code
}

func TestCycleSuccess(t *testing.T) {
	m := newMetrics(prometheus.NewRegistry())
	res := buildResult{
		Report: report.Report{
			Demand: demand.Source{Origin: demand.OriginSnapshot, FetchedAt: time.Unix(1796770000, 0)},
			Results: []zones.Result{{
				IPVersion: zones.V4,
				Servers:   10,
				Countries: []zones.ZoneResult{{Satisfied: true}, {Satisfied: false}},
			}},
		},
		Serial: 1796774400,
		Data:   make([]byte, 1234),
	}
	d := newDaemon(func(context.Context, time.Time) (buildResult, error) { return res, nil }, m)

	if got := readyCode(d); got != http.StatusServiceUnavailable {
		t.Errorf("ready before any build = %d, want 503", got)
	}

	now := time.Unix(1796774400, 0)
	if err := d.cycle(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if got := readyCode(d); got != http.StatusOK {
		t.Errorf("ready after a build = %d, want 200", got)
	}

	for name, tc := range map[string]struct {
		c    prometheus.Collector
		want float64
	}{
		"builds ok":         {m.builds.WithLabelValues("ok"), 1},
		"serial":            {m.serial, 1796774400},
		"bytes":             {m.bytes, 1234},
		"from snapshot":     {m.demandFromSnapshot, 1},
		"demand fetched":    {m.demandFetched, 1796770000},
		"servers v4":        {m.servers.WithLabelValues("v4"), 10},
		"zones v4":          {m.zones.WithLabelValues("v4"), 2},
		"unsatisfied v4":    {m.unsatisfied.WithLabelValues("v4"), 1},
		"last success time": {m.lastSuccess, float64(now.Unix())},
	} {
		if got := testutil.ToFloat64(tc.c); got != tc.want {
			t.Errorf("%s = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCycleKeepsLastGoodZone(t *testing.T) {
	m := newMetrics(prometheus.NewRegistry())
	fail := errors.New("database down")
	var err error
	d := newDaemon(func(context.Context, time.Time) (buildResult, error) {
		return buildResult{Serial: 100, Data: []byte(`{"a":1}`)}, err
	}, m)

	if d.current() != nil {
		t.Fatal("zone exists before the first build")
	}
	t1 := time.Unix(1796774400, 0)
	if err := d.cycle(context.Background(), t1); err != nil {
		t.Fatal(err)
	}

	good := d.current()
	if good == nil || good.Serial != 100 || string(good.Data) != `{"a":1}` {
		t.Fatalf("current zone = %+v", good)
	}

	err = fail
	if got := d.cycle(context.Background(), t1.Add(3*time.Minute)); !errors.Is(got, fail) {
		t.Errorf("cycle error = %v, want %v", got, fail)
	}
	if d.current() != good {
		t.Error("failed build replaced the current zone")
	}
	if got := testutil.ToFloat64(m.builds.WithLabelValues("error")); got != 1 {
		t.Errorf("builds error = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.lastSuccess); got != float64(t1.Unix()) {
		t.Errorf("last success = %v, want %v", got, t1.Unix())
	}
	if got := readyCode(d); got != http.StatusOK {
		t.Errorf("ready after a failed build = %d, want 200", got)
	}
}

func TestRunRetriesAfterError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calls := 0
	d := newDaemon(func(context.Context, time.Time) (buildResult, error) {
		calls++
		if calls == 1 {
			return buildResult{}, errors.New("data-api down")
		}
		cancel()
		return buildResult{}, nil
	}, newMetrics(prometheus.NewRegistry()))

	if err := d.run(ctx, 10*time.Millisecond, 15*time.Minute); err != nil {
		t.Errorf("run = %v, want nil", err)
	}
	if calls != 2 {
		t.Errorf("build called %d times, want 2", calls)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	calls := 0
	d := newDaemon(func(context.Context, time.Time) (buildResult, error) {
		calls++
		cancel()
		return buildResult{}, ctx.Err()
	}, newMetrics(prometheus.NewRegistry()))

	if err := d.run(ctx, time.Minute, 15*time.Minute); err != nil {
		t.Errorf("run = %v, want nil", err)
	}
	if calls != 1 {
		t.Errorf("build called %d times, want 1", calls)
	}
}

// Both result series exist from the start, so an alert on an increase
// of errors also sees the first failure after a restart.
func TestMetricsBuildsSeriesAtStart(t *testing.T) {
	m := newMetrics(prometheus.NewRegistry())
	if got := testutil.CollectAndCount(m.builds); got != 2 {
		t.Errorf("builds_total series at start = %d, want 2", got)
	}
}

// When the build that sees the cancel runs past the next scheduled time,
// the timer and ctx.Done are both ready; run must still not build again.
func TestRunNoBuildAfterCancel(t *testing.T) {
	for range 100 {
		ctx, cancel := context.WithCancel(context.Background())
		calls := 0
		d := newDaemon(func(context.Context, time.Time) (buildResult, error) {
			calls++
			cancel()
			return buildResult{}, nil
		}, newMetrics(prometheus.NewRegistry()))

		if err := d.run(ctx, time.Nanosecond, 15*time.Minute); err != nil {
			t.Fatalf("run = %v, want nil", err)
		}
		if calls != 1 {
			t.Fatalf("build called %d times after cancel, want 1", calls)
		}
	}
}

// A build stopped by shutdown isn't a failed build.
func TestCycleShutdownDoesNotStore(t *testing.T) {
	m := newMetrics(prometheus.NewRegistry())
	ctx, cancel := context.WithCancel(context.Background())
	d := newDaemon(func(ctx context.Context, _ time.Time) (buildResult, error) {
		cancel()
		return buildResult{Serial: 1, Data: []byte("x")}, ctx.Err()
	}, m)

	if err := d.cycle(ctx, time.Unix(1796774400, 0)); !errors.Is(err, context.Canceled) {
		t.Errorf("cycle error = %v, want %v", err, context.Canceled)
	}
	if d.current() != nil {
		t.Error("cancelled build stored a zone")
	}
	if got := testutil.ToFloat64(m.builds.WithLabelValues("error")); got != 0 {
		t.Errorf("builds error = %v, want 0", got)
	}
	if got := readyCode(d); got != http.StatusServiceUnavailable {
		t.Errorf("ready after a cancelled build = %d, want 503", got)
	}
}
