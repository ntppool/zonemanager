// Package dbinput loads the allocation inputs from the pool database.
// Access is read-only.
package dbinput

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"go.ntppool.org/api/dnsrule"

	"go.ntppool.org/zonemanager/ntpdb"
	"go.ntppool.org/zonemanager/zones"
)

const (
	globalZone = "@"

	dnsTTLSetting = "dns_ttl"
	// defaultTTL is used when the dns_ttl setting is absent, as the api's
	// GetDnsZoneData does.
	defaultTTL = 120
)

// ZoneRow is a zone with dns = true.
type ZoneRow struct {
	ID       int64
	Name     string
	ParentID int64 // 0 when NULL
}

// Inputs is what Load reads from the database.
type Inputs struct {
	Zones   []ZoneRow
	Servers map[zones.IPVersion][]zones.Server
	TTL     int
}

// AccountKey identifies the account a server counts against. A server
// without an account counts as its own account.
func AccountKey(accountID pgtype.Int8, serverID int64) string {
	if accountID.Valid {
		return "a" + strconv.FormatInt(accountID.Int64, 10)
	}
	return "s" + strconv.FormatInt(serverID, 10)
}

// Load reads the DNS zones, the servers eligible for DNS as of asOf, their
// zone memberships and the DNS TTL.
func Load(ctx context.Context, q *ntpdb.Queries, asOf time.Time) (Inputs, error) {
	zoneRows, err := q.ListDnsZones(ctx)
	if err != nil {
		return Inputs{}, fmt.Errorf("listing DNS zones: %w", err)
	}
	rows := make([]ZoneRow, 0, len(zoneRows))
	for _, z := range zoneRows {
		rows = append(rows, ZoneRow{ID: z.ID, Name: z.Name, ParentID: z.ParentID.Int64})
	}

	roles, err := zoneRoles(rows)
	if err != nil {
		return Inputs{}, err
	}

	serverRows, err := q.ListActiveServers(ctx, ntpdb.ListActiveServersParams{
		ScoreThreshold: dnsrule.ActiveScoreThreshold,
		AsOf:           asOfDate(asOf),
		LeadDays:       dnsrule.DnsRemovalLeadDays,
	})
	if err != nil {
		return Inputs{}, fmt.Errorf("listing active servers: %w", err)
	}

	memberships, err := q.ListServerZones(ctx)
	if err != nil {
		return Inputs{}, fmt.Errorf("listing server zones: %w", err)
	}

	servers, err := buildServers(serverRows, memberships, roles)
	if err != nil {
		return Inputs{}, err
	}

	ttl := defaultTTL
	switch v, err := q.GetSystemSettingInt(ctx, dnsTTLSetting); {
	case err == nil:
		ttl = int(v)
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return Inputs{}, fmt.Errorf("reading setting %s: %w", dnsTTLSetting, err)
	}

	return Inputs{Zones: rows, Servers: servers, TTL: ttl}, nil
}

// buildServers converts the eligible server rows, by IP version, with the
// countries, continents and global zone each is a member of. memberships
// are the servers' DNS zone memberships. A server in no DNS zone is left
// out: DNS serves a server only through its zones (the api's
// GetZoneActiveServers joins server_zones), so it gets no DNS traffic.
func buildServers(rows []ntpdb.ListActiveServersRow, memberships []ntpdb.ServerZone, roles map[int64]zoneRole) (map[zones.IPVersion][]zones.Server, error) {
	zonesByServer := make(map[int64][]int64)
	for _, m := range memberships {
		zonesByServer[m.ServerID] = append(zonesByServer[m.ServerID], m.ZoneID)
	}

	servers := map[zones.IPVersion][]zones.Server{zones.V4: nil, zones.V6: nil}
	for _, row := range rows {
		version, s, err := serverFromRow(row)
		if err != nil {
			return nil, err
		}
		if len(zonesByServer[row.ID]) == 0 {
			continue
		}
		for _, zoneID := range zonesByServer[row.ID] {
			switch role := roles[zoneID]; role.kind {
			case kindCountry:
				s.Countries = append(s.Countries, role.name)
			case kindContinent:
				s.Continents = append(s.Continents, role.name)
			case kindGlobal:
				s.InGlobal = true
			}
		}
		slices.Sort(s.Countries)
		slices.Sort(s.Continents)
		servers[version] = append(servers[version], s)
	}
	return servers, nil
}

func asOfDate(t time.Time) pgtype.Date {
	t = t.UTC()
	return pgtype.Date{
		Time:  time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC),
		Valid: true,
	}
}

// serverFromRow converts a database row. The address must parse and be of
// the family the row's ip_version says.
func serverFromRow(row ntpdb.ListActiveServersRow) (zones.IPVersion, zones.Server, error) {
	addr, err := netip.ParseAddr(row.Ip)
	if err != nil {
		return "", zones.Server{}, fmt.Errorf("server %d: address %q: %w", row.ID, row.Ip, err)
	}
	var version zones.IPVersion
	switch row.IpVersion {
	case ntpdb.ServersIpVersionV4:
		version = zones.V4
	case ntpdb.ServersIpVersionV6:
		version = zones.V6
	default:
		return "", zones.Server{}, fmt.Errorf("server %d: unknown ip_version %q", row.ID, row.IpVersion)
	}
	if !version.Matches(addr) {
		return "", zones.Server{}, fmt.Errorf("server %d: address %q doesn't match ip_version %s", row.ID, row.Ip, row.IpVersion)
	}
	return version, zones.Server{
		ID:       row.ID,
		IP:       addr.String(),
		Netspeed: row.Netspeed,
		Account:  AccountKey(row.AccountID, row.ID),
	}, nil
}

type zoneKind int

const (
	kindOther zoneKind = iota
	kindGlobal
	kindContinent
	kindCountry
)

type zoneRole struct {
	kind      zoneKind
	name      string
	continent string // for countries
}

// classify assigns zone roles: "@" is global, a zone whose parent is "@"
// is a continent, a zone whose parent is a continent is a country. Others
// are ignored. It returns the roles by zone ID and the zone ID of "@"; when
// there is no "@" the ID is 0 and no roles are assigned.
func classify(rows []ZoneRow) (map[int64]zoneRole, int64) {
	roles := make(map[int64]zoneRole, len(rows))
	var globalID int64
	for _, r := range rows {
		if r.Name == globalZone {
			globalID = r.ID
			roles[r.ID] = zoneRole{kind: kindGlobal, name: r.Name}
		}
	}
	if globalID == 0 {
		return roles, 0
	}
	for _, r := range rows {
		if r.ParentID == globalID && r.ID != globalID {
			roles[r.ID] = zoneRole{kind: kindContinent, name: r.Name}
		}
	}
	for _, r := range rows {
		if _, done := roles[r.ID]; done {
			continue
		}
		if parent, ok := roles[r.ParentID]; ok && parent.kind == kindContinent {
			roles[r.ID] = zoneRole{kind: kindCountry, name: r.Name, continent: parent.name}
		}
	}
	return roles, globalID
}

func zoneRoles(rows []ZoneRow) (map[int64]zoneRole, error) {
	roles, globalID := classify(rows)
	if globalID == 0 {
		return nil, fmt.Errorf("no DNS zone named %q", globalZone)
	}
	return roles, nil
}

// Countries lists every DNS country zone, sorted by name, with the demand
// share for one IP version (keyed by pool zone name); a country without a
// demand row has demand 0. continents are the continent zone names, sorted.
// unmatched holds the demand entries that aren't a country zone (such as
// "xk" or a continent name), unchanged.
func Countries(rows []ZoneRow, demand map[string]float64) (countries []zones.Country, continents []string, unmatched map[string]float64) {
	roles, _ := classify(rows)
	matched := make(map[string]bool)
	for _, role := range roles {
		switch role.kind {
		case kindContinent:
			continents = append(continents, role.name)
		case kindCountry:
			countries = append(countries, zones.Country{
				Name:      role.name,
				Continent: role.continent,
				Demand:    demand[role.name],
			})
			matched[role.name] = true
		}
	}
	slices.Sort(continents)
	slices.SortFunc(countries, func(a, b zones.Country) int { return strings.Compare(a.Name, b.Name) })
	unmatched = make(map[string]float64)
	for name, share := range demand {
		if !matched[name] {
			unmatched[name] = share
		}
	}
	return countries, continents, unmatched
}
