package cmd

import (
	"math"
	"slices"
	"testing"

	"go.ntppool.org/zonemanager/dbinput"
	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/zones"
)

func pipelineInputs() (dbinput.Inputs, demand.Shares) {
	rows := []dbinput.ZoneRow{
		{ID: 1, Name: "@"},
		{ID: 2, Name: "africa", ParentID: 1},
		{ID: 3, Name: "europe", ParentID: 1},
		{ID: 4, Name: "km", ParentID: 2},
		{ID: 5, Name: "sn", ParentID: 2},
		{ID: 6, Name: "de", ParentID: 3},
	}
	server := func(id int64, ip string) zones.Server {
		return zones.Server{
			ID: id, IP: ip, Netspeed: 100000, Account: "a1",
			Countries: []string{"de"}, Continents: []string{"europe"}, InGlobal: true,
		}
	}
	in := dbinput.Inputs{
		Zones: rows,
		Servers: map[zones.IPVersion][]zones.Server{
			zones.V4: {server(1, "192.0.2.1")},
			zones.V6: {server(2, "2001:db8::1")},
		},
	}
	shares := demand.Shares{
		V4: map[string]float64{"de": 0.9, "km": 0.0001, "sn": 0.0002},
		V6: map[string]float64{"de": 0.9, "km": 0.0002, "sn": 0.0001},
	}
	return in, shares
}

func hasCountry(r zones.Result, name string) bool {
	return slices.ContainsFunc(r.AllCountries, func(c zones.Country) bool { return c.Name == name })
}

func TestAllocateVersionsShared(t *testing.T) {
	in, shares := pipelineInputs()
	results, shared, _, err := allocateVersions(in, shares, zones.DefaultConfig(), 1, 0.0005)
	if err != nil {
		t.Fatal(err)
	}

	if len(shared) != 1 || shared[0].Name != "_small.africa" || len(shared[0].Members) != 2 {
		t.Fatalf("shared = %+v, want one zone _small.africa with two members", shared)
	}
	wantDemand := map[zones.IPVersion]map[string]float64{
		zones.V4: {"km": 0.0001, "sn": 0.0002},
		zones.V6: {"km": 0.0002, "sn": 0.0001},
	}
	for _, m := range shared[0].Members {
		for v, want := range wantDemand {
			if got := m.Demand[v]; !(math.Abs(got-want[m.Name]) <= 1e-12) {
				t.Errorf("%s %s demand %g, want %g", m.Name, v, got, want[m.Name])
			}
		}
	}

	if len(results) != 2 {
		t.Fatalf("%d results, want 2", len(results))
	}
	for _, r := range results {
		z, ok := r.Zone("_small.africa")
		if !ok {
			t.Errorf("%s: no zone _small.africa", r.IPVersion)
		} else if !(math.Abs(z.Demand-0.0003) <= 1e-12) {
			t.Errorf("%s: _small.africa demand %g, want 0.0003", r.IPVersion, z.Demand)
		}
		for _, name := range []string{"km", "sn"} {
			if _, ok := r.Zone(name); ok {
				t.Errorf("%s: zone %s in the results", r.IPVersion, name)
			}
			if hasCountry(r, name) {
				t.Errorf("%s: %s in AllCountries", r.IPVersion, name)
			}
		}
		if !hasCountry(r, "_small.africa") {
			t.Errorf("%s: _small.africa not in AllCountries", r.IPVersion)
		}
	}
}

func TestAllocateVersionsSharedOff(t *testing.T) {
	in, shares := pipelineInputs()
	results, shared, _, err := allocateVersions(in, shares, zones.DefaultConfig(), 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if shared != nil {
		t.Errorf("shared = %+v, want nil", shared)
	}
	for _, r := range results {
		for _, name := range []string{"de", "km", "sn"} {
			if _, ok := r.Zone(name); !ok {
				t.Errorf("%s: no zone %s", r.IPVersion, name)
			}
		}
		if _, ok := r.Zone("_small.africa"); ok {
			t.Errorf("%s: zone _small.africa with the feature off", r.IPVersion)
		}
	}
}
