package cmd

import (
	"log/slog"
	"maps"
	"slices"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"

	"go.ntppool.org/zonemanager/smallzones"
	"go.ntppool.org/zonemanager/zones"
)

func allocDesc(name, help string, labels ...string) *prometheus.Desc {
	return prometheus.NewDesc("zonemanager_"+name, help, labels, nil)
}

var (
	zoneLabels    = []string{"ip_version", "zone", "continent"}
	countryLabels = []string{"ip_version", "country", "continent"}

	zoneDemand   = allocDesc("zone_demand_ratio", "Share of queries for the country zone.", zoneLabels...)
	zoneTarget   = allocDesc("zone_target_weight", "Target weight of the country zone.", zoneLabels...)
	zoneNative   = allocDesc("zone_native_weight", "Weight assigned to native servers in the country zone.", zoneLabels...)
	zoneImported = allocDesc("zone_imported_weight", "Weight imported into the country zone by source continent and backfill pass.",
		"ip_version", "zone", "continent", "source_continent", "pass")
	zoneMembers    = allocDesc("zone_members", "Number of servers assigned to the country zone.", zoneLabels...)
	zoneMinServers = allocDesc("zone_min_servers", "Minimum server count for the country zone.", zoneLabels...)
	zoneSatisfied  = allocDesc("zone_satisfied", "1 when the country zone meets its coverage and server minimum or has no demand, else 0. A shared zone member reports its shared zone's value, also when it has no demand of its own.", zoneLabels...)
	zoneShared     = allocDesc("zone_shared", "1 when the country is allocated as a member of its continent's shared zone, whether or not that zone was published, else 0.", zoneLabels...)
	countryLent    = allocDesc("country_lent_weight", "Weight lent to other zones by servers attributed to this country.", countryLabels...)
	countryIdle    = allocDesc("country_idle_weight", "Spare weight left after backfill attributed to this country.", countryLabels...)
)

// allocCollector exports one complete snapshot from the last successful build.
type allocCollector struct {
	last atomic.Pointer[[]prometheus.Metric]
}

func newAllocCollector() *allocCollector { return &allocCollector{} }

func (c *allocCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range []*prometheus.Desc{
		zoneDemand, zoneTarget, zoneNative, zoneImported, zoneMembers, zoneMinServers, zoneSatisfied, zoneShared,
		countryLent, countryIdle,
	} {
		ch <- desc
	}
}

func (c *allocCollector) Collect(ch chan<- prometheus.Metric) {
	if snapshot := c.last.Load(); snapshot != nil {
		for _, metric := range *snapshot {
			ch <- metric
		}
	}
}

// set replaces the exported snapshot. A shared zone in AllCountries is
// exported as its member countries, each with the zone's target, native
// and imported weight scaled by the member's share of the zone's demand;
// the member and minimum server counts are the whole zone's, repeated on
// every member. No series is named after the shared zone. If a shared
// zone has no demand in a version, nothing is stored and the last good
// snapshot stays.
func (c *allocCollector) set(results []zones.Result, shared []smallzones.Zone) {
	sharedByName := smallzones.ByName(shared)
	var snapshot []prometheus.Metric
	add := func(desc *prometheus.Desc, value float64, labels ...string) {
		snapshot = append(snapshot, prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labels...))
	}
	for _, result := range results {
		v := string(result.IPVersion)
		sources := slices.Sorted(maps.Keys(result.Continents))
		if _, exists := result.Continents[zones.NoContinent]; !exists {
			sources = append(sources, zones.NoContinent)
		}
		allocated := make(map[string]zones.ZoneResult, len(result.Countries))
		for _, zone := range result.Countries {
			allocated[zone.Name] = zone
		}

		// emit writes the series of one country. scale is the country's
		// share of the zone result: 1 for an ordinary country.
		emit := func(name, continent string, zone zones.ZoneResult, demand, scale float64,
			satisfied bool, supply zones.Supply, isShared bool,
		) {
			satisfiedValue, sharedValue := 0.0, 0.0
			if satisfied {
				satisfiedValue = 1
			}
			if isShared {
				sharedValue = 1
			}
			add(zoneDemand, demand, v, name, continent)
			add(zoneTarget, zone.Target*scale, v, name, continent)
			add(zoneNative, zone.Native*scale, v, name, continent)
			add(zoneMembers, float64(len(zone.Members)), v, name, continent)
			add(zoneMinServers, float64(zone.MinServers), v, name, continent)
			add(zoneSatisfied, satisfiedValue, v, name, continent)
			add(zoneShared, sharedValue, v, name, continent)

			type importSource struct {
				continent string
				pass      zones.Pass
			}
			imported := make(map[importSource]float64, len(zone.ImportedFrom))
			for _, share := range zone.ImportedFrom {
				imported[importSource{share.Continent, share.Pass}] = share.Weight * scale
			}
			for _, source := range sources {
				for _, pass := range []zones.Pass{zones.PassContinent, zones.PassGlobal} {
					add(zoneImported, imported[importSource{source, pass}], v, name, continent, source, string(pass))
				}
			}
			add(countryLent, supply.Lent, v, name, continent)
			add(countryIdle, supply.Idle, v, name, continent)
		}

		for _, country := range result.AllCountries {
			zone, hasAllocation := allocated[country.Name]
			satisfied := !hasAllocation || zone.Satisfied
			if sz, ok := sharedByName[country.Name]; ok {
				total := sz.Demand(result.IPVersion)
				if !(total > 0) {
					slog.Error("shared zone has no demand, keeping the last gauges",
						"zone", sz.Name, "ip_version", v, "demand", total)
					return
				}
				zone.Native = 0
				for _, member := range sz.Members {
					d := member.Demand[result.IPVersion]
					emit(member.Name, sz.Continent, zone, d, d/total, satisfied, zones.Supply{}, true)
				}
				continue
			}
			emit(country.Name, country.Continent, zone, zone.Demand, 1, satisfied,
				result.Supply[country.Name], false)
		}
		unassigned := result.Supply[""]
		add(countryLent, unassigned.Lent, v, zones.NoContinent, zones.NoContinent)
		add(countryIdle, unassigned.Idle, v, zones.NoContinent, zones.NoContinent)
	}
	c.last.Store(&snapshot)
}
