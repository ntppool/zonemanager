// Package smallzones shares one zone per continent between the countries
// that have no servers and very little demand. Each such country's label
// becomes an alias to its continent's shared zone, and the allocator sees
// the shared zone as a single country with the members' summed demand.
// The package is pure: it reads no database and does no I/O.
package smallzones

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.ntppool.org/zonemanager/zones"
)

// Prefix starts the name of every shared zone: _small.<continent>.
const Prefix = "_small."

// Member is a country in a shared zone, with its own demand per IP version.
type Member struct {
	Name   string
	Demand map[zones.IPVersion]float64
}

// Zone is one continent's shared zone.
type Zone struct {
	Name      string // Prefix + continent
	Continent string
	Members   []Member // sorted by name
}

// Demand returns the members' summed demand in IP version v.
func (z Zone) Demand(v zones.IPVersion) float64 {
	var sum float64
	for _, m := range z.Members {
		sum += m.Demand[v]
	}
	return sum
}

// Choose picks the shared zones for one build. countries and servers hold
// the input of each IP version; every version in countries must list the
// same country names under the same continents.
//
// A country is a member when no server in any version lists it and its
// demand is below threshold in every version. A continent gets a zone
// only when its members' summed demand is above 0 in every version. A
// threshold of 0 turns the feature off and returns nil. The zones are
// sorted by name, and so are their members.
func Choose(countries map[zones.IPVersion][]zones.Country,
	servers map[zones.IPVersion][]zones.Server, threshold float64,
) ([]Zone, error) {
	if threshold == 0 {
		return nil, nil
	}

	versions := slices.Sorted(maps.Keys(countries))
	if len(versions) == 0 {
		return nil, nil
	}

	byName := make(map[zones.IPVersion]map[string]zones.Country, len(versions))
	for _, v := range versions {
		m := make(map[string]zones.Country, len(countries[v]))
		for _, c := range countries[v] {
			if _, dup := m[c.Name]; dup {
				return nil, fmt.Errorf("country %q is listed twice for %s", c.Name, v)
			}
			m[c.Name] = c
		}
		byName[v] = m
	}

	first := versions[0]
	for _, v := range versions[1:] {
		for name, c := range byName[first] {
			o, ok := byName[v][name]
			if !ok {
				return nil, fmt.Errorf("country %q is in the %s list but not in the %s list", name, first, v)
			}
			if o.Continent != c.Continent {
				return nil, fmt.Errorf("country %q is in continent %q for %s but %q for %s",
					name, c.Continent, first, o.Continent, v)
			}
		}
		for name := range byName[v] {
			if _, ok := byName[first][name]; !ok {
				return nil, fmt.Errorf("country %q is in the %s list but not in the %s list", name, v, first)
			}
		}
	}

	hasServer := make(map[string]bool)
	for _, list := range servers {
		for _, s := range list {
			for _, name := range s.Countries {
				hasServer[name] = true
			}
		}
	}

	byContinent := make(map[string][]Member)
	for name, c := range byName[first] {
		if hasServer[name] {
			continue
		}
		m := Member{Name: name, Demand: make(map[zones.IPVersion]float64, len(versions))}
		qualifies := true
		for _, v := range versions {
			d := byName[v][name].Demand
			if !(d < threshold) {
				qualifies = false
				break
			}
			m.Demand[v] = d
		}
		if qualifies {
			byContinent[c.Continent] = append(byContinent[c.Continent], m)
		}
	}

	var out []Zone
	for _, continent := range slices.Sorted(maps.Keys(byContinent)) {
		z := Zone{Name: Prefix + continent, Continent: continent, Members: byContinent[continent]}
		slices.SortFunc(z.Members, func(a, b Member) int { return strings.Compare(a.Name, b.Name) })
		keep := true
		for _, v := range versions {
			if !(z.Demand(v) > 0) {
				keep = false
				break
			}
		}
		if keep {
			out = append(out, z)
		}
	}
	return out, nil
}

// Merge returns one IP version's countries with each zone's members
// replaced by one Country: name Zone.Name, the zone's continent and the
// members' summed demand in v. The other countries are unchanged. The
// result is sorted by name, as dbinput.Countries returns it.
func Merge(countries []zones.Country, v zones.IPVersion, shared []Zone) ([]zones.Country, error) {
	member := Aliases(shared)

	present := make(map[string]bool, len(countries))
	out := make([]zones.Country, 0, len(countries)+len(shared))
	for _, c := range countries {
		present[c.Name] = true
		if _, ok := member[c.Name]; ok {
			continue
		}
		out = append(out, c)
	}

	for _, z := range shared {
		if present[z.Name] {
			return nil, fmt.Errorf("a country is already named %q", z.Name)
		}
		for _, m := range z.Members {
			if !present[m.Name] {
				return nil, fmt.Errorf("member %q of shared zone %q is not in the %s country list", m.Name, z.Name, v)
			}
		}
		out = append(out, zones.Country{Name: z.Name, Continent: z.Continent, Demand: z.Demand(v)})
	}

	slices.SortFunc(out, func(a, b zones.Country) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// ByName returns the zones keyed by Zone.Name.
func ByName(shared []Zone) map[string]Zone {
	out := make(map[string]Zone, len(shared))
	for _, z := range shared {
		out[z.Name] = z
	}
	return out
}

// Aliases maps each member country to the name of its shared zone.
func Aliases(shared []Zone) map[string]string {
	out := make(map[string]string)
	for _, z := range shared {
		for _, m := range z.Members {
			out[m.Name] = z.Name
		}
	}
	return out
}
