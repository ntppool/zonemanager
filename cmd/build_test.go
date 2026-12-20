package cmd

import (
	"maps"
	"slices"
	"testing"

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
