package cmd

import (
	"maps"
	"slices"
	"sync/atomic"

	"github.com/prometheus/client_golang/prometheus"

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
	zoneSatisfied  = allocDesc("zone_satisfied", "1 when the country zone meets its coverage and server minimum or has no demand, else 0.", zoneLabels...)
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
		zoneDemand, zoneTarget, zoneNative, zoneImported, zoneMembers, zoneMinServers, zoneSatisfied,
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

func (c *allocCollector) set(results []zones.Result) {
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
		for _, country := range result.AllCountries {
			zone, hasAllocation := allocated[country.Name]
			satisfied := 0.0
			if !hasAllocation || zone.Satisfied {
				satisfied = 1
			}
			name, continent := country.Name, country.Continent
			add(zoneDemand, zone.Demand, v, name, continent)
			add(zoneTarget, zone.Target, v, name, continent)
			add(zoneNative, zone.Native, v, name, continent)
			add(zoneMembers, float64(len(zone.Members)), v, name, continent)
			add(zoneMinServers, float64(zone.MinServers), v, name, continent)
			add(zoneSatisfied, satisfied, v, name, continent)

			type importSource struct {
				continent string
				pass      zones.Pass
			}
			imported := make(map[importSource]float64, len(zone.ImportedFrom))
			for _, share := range zone.ImportedFrom {
				imported[importSource{share.Continent, share.Pass}] = share.Weight
			}
			for _, source := range sources {
				for _, pass := range []zones.Pass{zones.PassContinent, zones.PassGlobal} {
					add(zoneImported, imported[importSource{source, pass}], v, name, continent, source, string(pass))
				}
			}
			supply := result.Supply[name]
			add(countryLent, supply.Lent, v, name, continent)
			add(countryIdle, supply.Idle, v, name, continent)
		}
		unassigned := result.Supply[""]
		add(countryLent, unassigned.Lent, v, zones.NoContinent, zones.NoContinent)
		add(countryIdle, unassigned.Idle, v, zones.NoContinent, zones.NoContinent)
	}
	c.last.Store(&snapshot)
}
