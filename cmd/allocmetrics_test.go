package cmd

import (
	"context"
	"errors"
	"maps"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/smallzones"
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
	c.set(allocationMetricsResults(t), nil)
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
	c.set(allocationMetricsResults(t), nil)
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{
		"zone_demand_ratio": 4, "zone_target_weight": 4, "zone_native_weight": 4, "zone_members": 4,
		"zone_min_servers": 4, "zone_satisfied": 4, "zone_shared": 4, "zone_imported_weight": 24,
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
	c.set(results, nil)
	for i := range results {
		results[i].AllCountries = results[i].AllCountries[:1]
	}
	c.set(results, nil)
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
	c.set(snapshots[0], nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			c.set(snapshots[i%2], nil)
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
		if count != 64 || markers != 4 {
			t.Fatalf("scraped %d series and %d build markers, want 64 series and 4 markers", count, markers)
		}
	}
}

func sharedMetricsFixture() ([]zones.Result, []smallzones.Zone) {
	countries := []zones.Country{
		{Name: "de", Continent: "europe", Demand: 0.1},
		{Name: "_small.africa", Continent: "africa", Demand: 0.0004},
	}
	results := []zones.Result{{
		IPVersion:    zones.V4,
		AllCountries: countries,
		Continents:   map[string][]zones.Member{"africa": nil, "europe": nil},
		Countries: []zones.ZoneResult{
			{
				Name: "de", Continent: "europe", Demand: 0.1, Target: 500, Native: 450, Imported: 50,
				MinServers: 2, Members: make([]zones.Member, 2), Satisfied: true,
			},
			{
				Name: "_small.africa", Continent: "africa", Demand: 0.0004, Target: 400, Imported: 400,
				ImportedFrom: []zones.ImportShare{
					{Continent: "africa", Pass: zones.PassContinent, Weight: 100},
					{Continent: "europe", Pass: zones.PassGlobal, Weight: 300},
				},
				MinServers: 21, Members: make([]zones.Member, 20),
			},
		},
		Supply: map[string]zones.Supply{"de": {Lent: 5, Idle: 7}, "_small.africa": {Lent: 3, Idle: 4}},
	}}
	shared := []smallzones.Zone{{
		Name: "_small.africa", Continent: "africa",
		Members: []smallzones.Member{
			{Name: "cv", Demand: map[zones.IPVersion]float64{zones.V4: 0}},
			{Name: "km", Demand: map[zones.IPVersion]float64{zones.V4: 0.0001}},
			{Name: "sn", Demand: map[zones.IPVersion]float64{zones.V4: 0.0003}},
		},
	}}
	return results, shared
}

func near(t *testing.T, what string, got float64, ok bool, want float64) {
	t.Helper()
	if !ok || !(math.Abs(got-want) <= 1e-9) {
		t.Errorf("%s = %g (present %v), want %g", what, got, ok, want)
	}
}

func TestAllocMetricsSharedMembers(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	results, shared := sharedMetricsFixture()
	c.set(results, shared)

	plain := []string{"zone_demand_ratio", "zone_target_weight", "zone_native_weight", "zone_members", "zone_min_servers", "zone_satisfied", "zone_shared"}
	for _, tc := range []struct {
		zone, continent string
		want            []float64
		continentPass   float64
		globalPass      float64
	}{
		{"km", "africa", []float64{0.0001, 100, 0, 20, 21, 0, 1}, 25, 75},
		{"sn", "africa", []float64{0.0003, 300, 0, 20, 21, 0, 1}, 75, 225},
		{"cv", "africa", []float64{0, 0, 0, 20, 21, 0, 1}, 0, 0},
		{"de", "europe", []float64{0.1, 500, 450, 2, 2, 1, 0}, 0, 0},
	} {
		for i, name := range plain {
			labels := map[string]string{"ip_version": "v4", "zone": tc.zone, "continent": tc.continent}
			got, ok := gauge(t, reg, name, labels)
			near(t, name+" "+tc.zone, got, ok, tc.want[i])
		}
		for _, source := range []string{"africa", "europe", "none"} {
			for _, pass := range []string{"continent", "global"} {
				var want float64
				switch {
				case tc.zone == "de":
				case source == "africa" && pass == "continent":
					want = tc.continentPass
				case source == "europe" && pass == "global":
					want = tc.globalPass
				}
				labels := map[string]string{
					"ip_version": "v4", "zone": tc.zone, "continent": tc.continent,
					"source_continent": source, "pass": pass,
				}
				got, ok := gauge(t, reg, "zone_imported_weight", labels)
				if tc.zone == "de" && source == "europe" && pass == "continent" {
					want = 0 // the de fixture has no ImportedFrom
				}
				near(t, "imported "+tc.zone+" "+source+" "+pass, got, ok, want)
			}
		}
	}
	for _, zone := range []string{"km", "sn", "cv"} {
		for _, name := range []string{"country_lent_weight", "country_idle_weight"} {
			labels := map[string]string{"ip_version": "v4", "country": zone, "continent": "africa"}
			got, ok := gauge(t, reg, name, labels)
			near(t, name+" "+zone, got, ok, 0)
		}
	}
	assertNoSharedSeries(t, reg)
}

func assertNoSharedSeries(t *testing.T, reg *prometheus.Registry) {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if strings.HasPrefix(label.GetValue(), smallzones.Prefix) {
					t.Errorf("%s has a series labelled %q", family.GetName(), label.GetValue())
				}
			}
		}
	}
}

func TestAllocMetricsSharedSums(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	results, shared := sharedMetricsFixture()
	c.set(results, shared)
	sum := func(name string, extra map[string]string) float64 {
		var total float64
		for _, zone := range []string{"km", "sn", "cv"} {
			labels := map[string]string{"ip_version": "v4", "zone": zone, "continent": "africa"}
			maps.Copy(labels, extra)
			got, ok := gauge(t, reg, name, labels)
			if !ok {
				t.Fatalf("%s %v missing", name, labels)
			}
			total += got
		}
		return total
	}
	near(t, "target sum", sum("zone_target_weight", nil), true, 400)
	for _, source := range []string{"africa", "europe", "none"} {
		for _, pass := range []string{"continent", "global"} {
			var want float64
			switch {
			case source == "africa" && pass == "continent":
				want = 100
			case source == "europe" && pass == "global":
				want = 300
			}
			near(t, "imported sum "+source+" "+pass,
				sum("zone_imported_weight", map[string]string{"source_continent": source, "pass": pass}), true, want)
		}
	}
}

func TestAllocMetricsSharedMembershipChanges(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	results, shared := sharedMetricsFixture()
	c.set(results, shared)
	labels := map[string]string{"ip_version": "v4", "zone": "km", "continent": "africa"}
	got, ok := gauge(t, reg, "zone_shared", labels)
	near(t, "zone_shared km shared", got, ok, 1)
	assertNoSharedSeries(t, reg)

	// km becomes an ordinary zone.
	results[0].AllCountries = []zones.Country{
		{Name: "de", Continent: "europe", Demand: 0.1},
		{Name: "km", Continent: "africa", Demand: 0.001},
	}
	results[0].Countries = results[0].Countries[:1]
	c.set(results, nil)
	got, ok = gauge(t, reg, "zone_shared", labels)
	near(t, "zone_shared km ordinary", got, ok, 0)
	assertNoSharedSeries(t, reg)
}

func TestAllocMetricsSharedZeroDemandKeepsSnapshot(t *testing.T) {
	c := newAllocCollector()
	reg := prometheus.NewPedanticRegistry()
	reg.MustRegister(c)
	results, shared := sharedMetricsFixture()
	c.set(results, shared)

	zero := slices.Clone(shared)
	zero[0].Members = []smallzones.Member{{Name: "km", Demand: map[zones.IPVersion]float64{zones.V4: 0}}}
	c.set(results, zero)
	labels := map[string]string{"ip_version": "v4", "zone": "sn", "continent": "africa"}
	got, ok := gauge(t, reg, "zone_target_weight", labels)
	near(t, "sn target after rejected snapshot", got, ok, 300)
}

func TestRecordCountsSharedMembers(t *testing.T) {
	reg := prometheus.NewRegistry()
	m := newMetrics(reg)
	results, shared := sharedMetricsFixture()
	m.record(buildResult{Report: report.Report{Results: results, Shared: shared}}, time.Now())
	got, ok := gauge(t, reg, "zones", map[string]string{"ip_version": "v4"})
	near(t, "zones", got, ok, 3)
	got, ok = gauge(t, reg, "zones_unsatisfied", map[string]string{"ip_version": "v4"})
	near(t, "zones_unsatisfied", got, ok, 2)
}
