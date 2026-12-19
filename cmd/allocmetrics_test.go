package cmd

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/zones"
)

func allocationMetricsResults(t *testing.T) []zones.Result {
	t.Helper()
	countries := []zones.Country{
		{Name: "de", Continent: "europe", Demand: 0.1},
		{Name: "km", Continent: "africa"},
	}
	v6, err := zones.Allocate(zones.Input{
		IPVersion: zones.V6, Countries: countries,
		Continents: []string{"africa", "europe"},
	}, zones.DefaultConfig(), 0)
	if err != nil {
		t.Fatal(err)
	}
	return []zones.Result{{
		IPVersion:    zones.V4,
		AllCountries: countries,
		Continents:   v6.Continents,
		Countries: []zones.ZoneResult{{
			Name: "de", Continent: "europe", Demand: 0.1, Target: 500, Native: 450, Imported: 50,
			MinServers: 2, Members: make([]zones.Member, 2), Satisfied: true,
			ImportedFrom: []zones.ImportShare{{Continent: "europe", Pass: zones.PassContinent, Weight: 50}},
		}},
		Supply: map[string]zones.Supply{"de": {Lent: 5, Idle: 7}, "": {Idle: 9}},
	}, v6}
}

func gauge(t *testing.T, reg *prometheus.Registry, name string, labels map[string]string) (float64, bool) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != "zonemanager_"+name {
			continue
		}
		for _, metric := range family.Metric {
			matches := len(metric.Label) == len(labels)
			for _, label := range metric.Label {
				want, ok := labels[label.GetName()]
				matches = matches && ok && label.GetValue() == want
			}
			if matches {
				return metric.GetGauge().GetValue(), true
			}
		}
	}
	return 0, false
}

func TestAllocMetricsZeroDemandZone(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	c.set(allocationMetricsResults(t))
	check := func(version, continent, zone string, names []string, values []float64) {
		t.Helper()
		for i, name := range names {
			key := "zone"
			if name == "country_lent_weight" || name == "country_idle_weight" {
				key = "country"
			}
			labels := map[string]string{"ip_version": version, key: zone, "continent": continent}
			if got, ok := gauge(t, reg, name, labels); !ok || got != values[i] {
				t.Errorf("%s %v = %g (present %v), want %g", name, labels, got, ok, values[i])
			}
		}
	}
	plain := []string{"zone_demand_ratio", "zone_target_weight", "zone_native_weight", "zone_members", "zone_min_servers", "zone_satisfied"}
	country := []string{"country_lent_weight", "country_idle_weight"}
	check("v4", "europe", "de", plain, []float64{0.1, 500, 450, 2, 2, 1})
	check("v4", "africa", "km", plain, []float64{0, 0, 0, 0, 0, 1})
	check("v6", "europe", "de", plain, []float64{0.1, 0, 0, 0, 20, 0})
	check("v6", "africa", "km", plain, []float64{0, 0, 0, 0, 0, 1})
	check("v4", "europe", "de", country, []float64{5, 7})
	check("v4", "africa", "km", country, []float64{0, 0})
	check("v4", "none", "none", country, []float64{0, 9})
	check("v6", "none", "none", country, []float64{0, 0})

	for _, version := range []string{"v4", "v6"} {
		for zone, continent := range map[string]string{"de": "europe", "km": "africa"} {
			for _, source := range []string{"africa", "europe", "none"} {
				for _, pass := range []string{"continent", "global"} {
					labels := map[string]string{
						"ip_version": version, "zone": zone, "continent": continent,
						"source_continent": source, "pass": pass,
					}
					var want float64
					if version == "v4" && zone == "de" && source == "europe" && pass == "continent" {
						want = 50
					}
					if got, ok := gauge(t, reg, "zone_imported_weight", labels); !ok || got != want {
						t.Errorf("imported %v = %g (present %v), want %g", labels, got, ok, want)
					}
				}
			}
		}
	}
}

func TestAllocMetricsSeriesCount(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	c.set(allocationMetricsResults(t))
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{
		"zone_demand_ratio": 4, "zone_target_weight": 4, "zone_native_weight": 4, "zone_members": 4,
		"zone_min_servers": 4, "zone_satisfied": 4, "zone_imported_weight": 24,
		"country_lent_weight": 6, "country_idle_weight": 6,
	}
	for _, family := range families {
		name := family.GetName()[len("zonemanager_"):]
		if got := len(family.Metric); got != want[name] {
			t.Errorf("%s: %d series, want %d", name, got, want[name])
		}
		delete(want, name)
	}
	if len(want) != 0 {
		t.Errorf("missing metric families: %v", want)
	}
}

func TestAllocMetricsNoSeriesBeforeBuild(t *testing.T) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(newAllocCollector())
	families, err := reg.Gather()
	if err != nil || len(families) != 0 {
		t.Fatalf("before build, got %d metric families, error %v", len(families), err)
	}
}

func TestAllocMetricsDropsRemovedZone(t *testing.T) {
	reg := prometheus.NewRegistry()
	c := newAllocCollector()
	reg.MustRegister(c)
	results := allocationMetricsResults(t)
	c.set(results)
	for i := range results {
		results[i].AllCountries = results[i].AllCountries[:1]
	}
	c.set(results)
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if label.GetValue() == "km" {
					t.Errorf("%s still has removed zone km", family.GetName())
				}
			}
		}
	}
}

func TestAllocMetricsFailedBuildKeepsValues(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newMetrics(reg)
	results := allocationMetricsResults(t)
	fail := false
	d := newDaemon(func(context.Context, time.Time) (buildResult, error) {
		if fail {
			return buildResult{}, errors.New("build failed")
		}
		return buildResult{Report: report.Report{Results: results}}, nil
	}, m)
	if err := d.cycle(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	fail = true
	if err := d.cycle(context.Background(), time.Now()); err == nil {
		t.Fatal("expected build failure")
	}
	labels := map[string]string{"ip_version": "v4", "zone": "de", "continent": "europe"}
	if got, ok := gauge(t, reg, "zone_native_weight", labels); !ok || got != 450 {
		t.Fatalf("after failed build, native weight = %g (present %v), want 450", got, ok)
	}
}

func TestAllocMetricsConcurrentScrape(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewRegistry()
	reg.MustRegister(c)
	// The two snapshots have identical labels. Every metric that differs
	// between snapshots switches from the same old marker to the same new one.
	makeResults := func(marker float64) []zones.Result {
		results := allocationMetricsResults(t)
		for i := range results {
			result := &results[i]
			result.Countries[0].Native = marker
			result.Supply = map[string]zones.Supply{"de": {Lent: marker}}
		}
		return results
	}
	const old, next = 1234, 5678
	snapshots := [2][]zones.Result{makeResults(old), makeResults(next)}
	c.set(snapshots[0])
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			c.set(snapshots[i%2])
		}
	}()
	defer func() { <-done }()
	for range 200 {
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		var count, markers int
		var version float64
		for _, family := range families {
			count += len(family.Metric)
			if name := family.GetName(); name != "zonemanager_zone_native_weight" && name != "zonemanager_country_lent_weight" {
				continue
			}
			for _, metric := range family.Metric {
				value := metric.GetGauge().GetValue()
				if value == 0 {
					continue
				}
				if (value != old && value != next) || (markers > 0 && value != version) {
					t.Fatalf("mixed or invalid build values: %g and %g", version, value)
				}
				version = value
				markers++
			}
		}
		if count != 60 || markers != 4 {
			t.Fatalf("scraped %d series and %d build markers, want 60 series and 4 markers", count, markers)
		}
	}
}
