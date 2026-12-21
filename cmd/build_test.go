package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.ntppool.org/zonemanager/dbinput"
	"go.ntppool.org/zonemanager/report"
	"go.ntppool.org/zonemanager/smallzones"
	"go.ntppool.org/zonemanager/zones"
)

func sharedZone(continent string, members ...string) smallzones.Zone {
	z := smallzones.Zone{Name: smallzones.Prefix + continent, Continent: continent}
	for _, m := range members {
		z.Members = append(z.Members, smallzones.Member{Name: m})
	}
	return z
}

// zoneWithMembers is a country zone result with two servers.
func zoneWithMembers(name string) zones.ZoneResult {
	return zones.ZoneResult{Name: name, Members: []zones.Member{{ServerID: 1}, {ServerID: 2}}}
}

func TestSharedAliasesSkipsEmptyZone(t *testing.T) {
	rep := report.Report{
		Shared: []smallzones.Zone{
			sharedZone("africa", "km", "sn"),
			sharedZone("europe", "mt"),
		},
		Results: []zones.Result{
			{
				IPVersion: zones.V4, Servers: 5,
				Countries: []zones.ZoneResult{zoneWithMembers("_small.africa"), zoneWithMembers("_small.europe")},
			},
			{
				IPVersion: zones.V6, Servers: 3,
				Countries: []zones.ZoneResult{zoneWithMembers("_small.africa"), {Name: "_small.europe"}},
			},
		},
	}

	aliases, skipped := sharedAliases(rep)
	want := map[string]string{"km": "_small.africa", "sn": "_small.africa"}
	if !maps.Equal(aliases, want) {
		t.Errorf("aliases = %v, want %v", aliases, want)
	}
	if !slices.Equal(skipped, []string{"_small.europe"}) {
		t.Errorf("skipped = %v, want [_small.europe]", skipped)
	}

	// A version with no servers at all doesn't count.
	rep.Results[1] = zones.Result{
		IPVersion: zones.V6,
		Countries: []zones.ZoneResult{zoneWithMembers("_small.africa")},
	}
	aliases, skipped = sharedAliases(rep)
	want["mt"] = "_small.europe"
	if !maps.Equal(aliases, want) {
		t.Errorf("no IPv6 servers: aliases = %v, want %v", aliases, want)
	}
	if len(skipped) != 0 {
		t.Errorf("no IPv6 servers: skipped = %v, want none", skipped)
	}
}

func emptySharedReport() report.Report {
	return report.Report{
		Time:   time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC),
		Shared: []smallzones.Zone{sharedZone("africa", "km", "sn")},
		Results: []zones.Result{
			{IPVersion: zones.V4, Countries: []zones.ZoneResult{{Name: "_small.africa"}}},
			{IPVersion: zones.V6, Countries: []zones.ZoneResult{{Name: "_small.africa"}}},
		},
	}
}

func TestSharedAliasesNoServersAnywhere(t *testing.T) {
	rep := emptySharedReport()
	aliases, skipped := sharedAliases(rep)
	if len(aliases) != 0 {
		t.Errorf("aliases = %v, want none", aliases)
	}
	if !slices.Equal(skipped, []string{"_small.africa"}) {
		t.Errorf("skipped = %v, want [_small.africa]", skipped)
	}

	// The writer still publishes the zone, without the aliases.
	z := ZoneFlags{Origin: "example.org", OutDir: t.TempDir(), NS: []string{"ns1.example.org."}}
	res, err := z.write(context.Background(), rep, dbinput.Inputs{TTL: 120},
		zones.Config{ServerLimit: 0.15, AccountLimit: 0.2}, nil)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(z.OutDir, "example.org.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 || !bytes.Equal(res.Data, data) || strings.Contains(string(data), "time.km") {
		t.Errorf("zone file has time.km or is empty:\n%s", data)
	}
}

func TestWriteWithoutOutDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	rep := emptySharedReport()
	z := ZoneFlags{Origin: "example.org", NS: []string{"ns1.example.org."}}
	res, err := z.write(context.Background(), rep, dbinput.Inputs{TTL: 120},
		zones.Config{ServerLimit: 0.15, AccountLimit: 0.2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(res.Data) || res.Serial != rep.Time.Unix() {
		t.Errorf("invalid build result: serial %d, data %q", res.Serial, res.Data)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("unexpected output files: %v", entries)
	}
}
