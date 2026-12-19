// Package zones allocates servers to GeoDNS zones.
package zones

import (
	"net/netip"
	"time"
)

// IPVersion is the IP family of a server address and of the records
// built from it.
type IPVersion string

const (
	V4 IPVersion = "v4"
	V6 IPVersion = "v6"
)

// Matches reports whether addr is a plain address of this IP version: an
// IPv4 address for V4, an IPv6 address that isn't IPv4-mapped and has no
// zone for V6.
func (v IPVersion) Matches(addr netip.Addr) bool {
	switch v {
	case V4:
		return addr.Is4()
	case V6:
		return addr.Is6() && !addr.Is4In6() && addr.Zone() == ""
	}
	return false
}

// Server is a server eligible for DNS.
type Server struct {
	ID         int64
	IP         string
	Netspeed   int64
	Account    string   // dbinput.AccountKey
	Countries  []string // country zone names, sorted
	Continents []string // continent zones it's a member of, sorted
	InGlobal   bool     // member of "@"
}

// Country is a country zone and its share of one IP version's queries.
type Country struct {
	Name, Continent string
	Demand          float64 // fraction of this IP version's queries
}

// Input is everything the allocation needs for one IP version.
type Input struct {
	IPVersion  IPVersion
	Servers    []Server
	Countries  []Country
	Continents []string
}

// Config holds the allocation settings.
type Config struct {
	Coverage, Keep            float64
	MinServersFloor           int
	MinServersFactor          float64
	ServerLimit, AccountLimit float64
	SlotLength                time.Duration
}

// DefaultConfig returns the default allocation settings.
func DefaultConfig() Config {
	return Config{
		Coverage:         0.9,
		Keep:             1.0,
		MinServersFloor:  20,
		MinServersFactor: 0.3,
		ServerLimit:      0.15,
		AccountLimit:     0.20,
		SlotLength:       15 * time.Minute,
	}
}

// Pass is the backfill pass that placed imported weight.
type Pass string

const (
	PassContinent Pass = "continent"
	PassGlobal    Pass = "global"
)

// NoContinent is the source continent of a server in no country.
const NoContinent = "none"

// ImportShare is imported weight from one source continent, placed by one pass.
type ImportShare struct {
	Continent string
	Pass      Pass
	Weight    float64
}
