package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/zones"
)

var reportTime = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

func sampleReport() Report {
	return Report{
		Time: reportTime,
		Slot: 1_996_000,
		Demand: demand.Source{
			Origin:    "data-api",
			FetchedAt: reportTime,
		},
		DemandStart: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC),
		DemandEnd:   time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC),
		Results: []zones.Result{
			{
				IPVersion: zones.V4,
				Slot:      1_996_000,
				Capacity:  5000,
				Servers:   12,
				Residual:  250,
				Countries: []zones.ZoneResult{
					{
						Name: "de", Continent: "europe", Demand: 0.1, Target: 500,
						MinServers: 2, Native: 450, Overflow: 50, Satisfied: true,
						Members: []zones.Member{
							{ServerID: 1, IP: "192.0.2.1", Account: "a1", Weight: 450},
							{ServerID: 9, IP: "198.51.100.9", Account: "a2", Weight: 50, Overflow: true},
						},
					},
					{
						Name: "us", Continent: "north-america", Demand: 0.2, Target: 1000,
						MinServers: 20, Native: 100, Overflow: 0, Satisfied: false,
						Members: []zones.Member{{ServerID: 2, IP: "192.0.2.2", Account: "a3", Weight: 100}},
					},
				},
			},
			{IPVersion: zones.V6, Slot: 1_996_000, Capacity: 800, Servers: 4, Residual: 3},
		},
		Unmatched: map[zones.IPVersion]map[string]float64{
			zones.V4: {"xk": 0.0042},
			zones.V6: {"eu": 0.001},
		},
		Unknown: map[zones.IPVersion]float64{zones.V4: 0.0123, zones.V6: 0.0456},
	}
}

func text(t *testing.T, r Report) string {
	t.Helper()
	var b bytes.Buffer
	if err := Text(&b, r); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestTextHeaderSaysNoASNLimit(t *testing.T) {
	out := text(t, sampleReport())
	for _, want := range []string{
		"ASN limit: not applied (no ASN data yet)",
		"Time: 2026-12-09T12:00:00Z",
		"Slot: 1996000",
		"Demand: data-api",
		"2026-12-05 to 2026-12-09",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestTextHeaderShowsSnapshotDemand(t *testing.T) {
	r := sampleReport()
	r.Demand = demand.Source{Origin: "snapshot", Reason: "HTTP 500", FetchedAt: reportTime.Add(-26 * time.Hour)}
	r.DemandStart, r.DemandEnd = time.Time{}, time.Time{}
	out := text(t, r)
	for _, want := range []string{"snapshot", "HTTP 500", "1d2h", "dates unknown"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestTextListsShortZonesUnmatchedAndResidual(t *testing.T) {
	out := text(t, sampleReport())
	for _, want := range []string{
		"IPv4: capacity 5000.0, servers 12, residual 250.0",
		"IPv6: capacity 800.0, servers 4, residual 3.0",
		"Short zones",
		"xk",
		"0.42%", // unmatched xk
		"1.23%", // unknown IPv4 share
		"4.56%", // unknown IPv6 share
		"Overflow servers",
		"198.51.100.9",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// The US line: 20% demand, target 1000, total 100 → load factor 10.0,
	// short; it comes before de (10%) in the table.
	us, de := -1, -1
	var usLine string
	for i, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch {
		case f[0] == "us" && usLine == "":
			us, usLine = i, line
		case f[0] == "de" && de < 0:
			de = i
		}
	}
	if us < 0 || de < 0 || us > de {
		t.Fatalf("zone table order: us at %d, de at %d:\n%s", us, de, out)
	}
	f := strings.Fields(usLine)
	if f[len(f)-2] != "10.0" || f[len(f)-1] != "short" {
		t.Errorf("us line %q: want load factor 10.0 then short", usLine)
	}
}

func TestJSONRoundTrips(t *testing.T) {
	r := sampleReport()
	var b bytes.Buffer
	if err := JSON(&b, r); err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Results) != 2 || got.Results[0].Slot != r.Slot {
		t.Fatalf("results = %+v", got.Results)
	}
	zs := got.Results[0].Countries
	if len(zs) != 2 || zs[0].Name != "de" || len(zs[0].Members) != 2 || zs[1].Name != "us" || len(zs[1].Members) != 1 {
		t.Errorf("countries = %+v", zs)
	}
	if !zs[0].Members[1].Overflow || zs[0].Members[1].IP != "198.51.100.9" {
		t.Errorf("overflow member lost: %+v", zs[0].Members)
	}
	if got.Unmatched[zones.V4]["xk"] != 0.0042 || got.Unknown[zones.V6] != 0.0456 {
		t.Errorf("unmatched/unknown = %v / %v", got.Unmatched, got.Unknown)
	}
	if got.Demand.Origin != "data-api" || !got.DemandEnd.Equal(r.DemandEnd) {
		t.Errorf("demand = %+v, end %v", got.Demand, got.DemandEnd)
	}
}
