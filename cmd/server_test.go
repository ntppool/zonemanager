package cmd

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.ntppool.org/zonemanager/demand"
)

var serverArgs = []string{
	"server", "--demand-snapshot", "s.json", "--origin", "pool.ntp.dev",
	"--ns", "ns1.example.com.",
}

func TestServerDefaults(t *testing.T) {
	s := parse(t, serverArgs...).Server
	if s.Interval != 3*time.Minute {
		t.Errorf("interval %s, want 3m", s.Interval)
	}
	if s.DemandInterval != time.Hour {
		t.Errorf("demand interval %s, want 1h", s.DemandInterval)
	}
	if s.MetricsPort != 9000 {
		t.Errorf("metrics port %d, want 9000", s.MetricsPort)
	}
	if s.HTTPPort != 8000 {
		t.Errorf("HTTP port %d, want 8000", s.HTTPPort)
	}
	if s.HealthPort != 8080 {
		t.Errorf("health port %d, want 8080", s.HealthPort)
	}
}

func TestServerRejectsTime(t *testing.T) {
	_, err := parseCLI(t, append(serverArgs, "--time", "2026-12-09T10:00:00Z")...)
	if err == nil || !strings.Contains(err.Error(), "--time") {
		t.Errorf("err = %v, want one mentioning --time", err)
	}
}

func TestServerRejectsZeroInterval(t *testing.T) {
	for _, flag := range []string{"--interval", "--demand-interval"} {
		if _, err := parseCLI(t, append(serverArgs, flag, "0s")...); err == nil {
			t.Errorf("%s 0s parsed", flag)
		}
	}
}

// fakeLoad returns a demandCache load function that counts its calls and
// returns origin and err.
func fakeLoad(calls *int, origin string, err error) func(context.Context) (demand.Shares, demand.Source, error) {
	return func(context.Context) (demand.Shares, demand.Source, error) {
		*calls++
		if err != nil {
			return demand.Shares{}, demand.Source{}, err
		}
		return demand.Shares{}, demand.Source{Origin: origin}, nil
	}
}

func TestDemandCache(t *testing.T) {
	calls := 0
	c := &demandCache{load: fakeLoad(&calls, demand.OriginDataAPI, nil), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	for _, at := range []time.Duration{0, 59 * time.Minute} {
		if _, src, err := c.get(ctx, t0.Add(at)); err != nil || src.Origin != demand.OriginDataAPI {
			t.Fatalf("get at +%s: %v, %v", at, src, err)
		}
	}
	if calls != 1 {
		t.Errorf("loads after +59m = %d, want 1", calls)
	}
	if _, _, err := c.get(ctx, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("loads after +60m = %d, want 2", calls)
	}
}

func TestDemandCacheRetriesAfterSnapshot(t *testing.T) {
	calls := 0
	c := &demandCache{load: fakeLoad(&calls, demand.OriginSnapshot, nil), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	for _, at := range []time.Duration{0, 3 * time.Minute} {
		if _, _, err := c.get(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Errorf("loads = %d, want 2", calls)
	}
}

func TestDemandCacheError(t *testing.T) {
	calls := 0
	fail := errors.New("no data-api and no snapshot")
	c := &demandCache{load: fakeLoad(&calls, "", fail), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	if _, _, err := c.get(ctx, t0); !errors.Is(err, fail) {
		t.Errorf("get err = %v, want %v", err, fail)
	}
	if _, _, err := c.get(ctx, t0.Add(3*time.Minute)); !errors.Is(err, fail) {
		t.Errorf("second get err = %v, want %v", err, fail)
	}
	if calls != 2 {
		t.Errorf("loads = %d, want 2", calls)
	}
}

// The zone serial is in seconds, so builds less than a second apart
// would write different zones with the same serial.
func TestServerRejectsSubSecondInterval(t *testing.T) {
	if _, err := parseCLI(t, append(serverArgs, "--interval", "500ms")...); err == nil {
		t.Error("--interval 500ms parsed")
	}
	if _, err := parseCLI(t, append(serverArgs, "--interval", "1s")...); err != nil {
		t.Errorf("--interval 1s: %v", err)
	}
}

func TestServerWithoutOutDir(t *testing.T) {
	if got := parse(t, serverArgs...).Server.OutDir; got != "" {
		t.Errorf("out-dir = %q, want empty", got)
	}
}

func TestBuildRequiresOutDir(t *testing.T) {
	args := append([]string{"build"}, serverArgs[1:]...)
	if _, err := parseCLI(t, args...); err == nil || !strings.Contains(err.Error(), "--out-dir") {
		t.Errorf("err = %v, want one mentioning --out-dir", err)
	}
}
