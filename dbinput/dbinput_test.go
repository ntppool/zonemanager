package dbinput

import (
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"go.ntppool.org/zonemanager/ntpdb"
	"go.ntppool.org/zonemanager/zones"
)

func TestAccountKey(t *testing.T) {
	if got := AccountKey(pgtype.Int8{Int64: 7, Valid: true}, 99); got != "a7" {
		t.Errorf("AccountKey(7, 99) = %q, want a7", got)
	}
	k1 := AccountKey(pgtype.Int8{}, 1)
	k2 := AccountKey(pgtype.Int8{}, 2)
	if k1 != "s1" || k2 != "s2" {
		t.Errorf("NULL accounts: got %q and %q, want s1 and s2", k1, k2)
	}
	if k1 == k2 {
		t.Error("two NULL accounts share a key")
	}
	// A real account never collides with a NULL account's key.
	if AccountKey(pgtype.Int8{Int64: 1, Valid: true}, 1) == k1 {
		t.Error("account 1 and NULL-account server 1 share a key")
	}
}

func TestCountries(t *testing.T) {
	rows := []ZoneRow{
		{ID: 1, Name: "@"},
		{ID: 2, Name: "europe", ParentID: 1},
		{ID: 3, Name: "de", ParentID: 2},
		{ID: 4, Name: "uk", ParentID: 2},
		{ID: 5, Name: "asia", ParentID: 1},
		{ID: 6, Name: "fr", ParentID: 2},
	}
	demand := map[string]float64{"de": 0.6, "uk": 0.3, "xk": 0.1}

	countries, continents, unmatched := Countries(rows, demand)

	wantCountries := []zones.Country{
		{Name: "de", Continent: "europe", Demand: 0.6},
		{Name: "fr", Continent: "europe", Demand: 0},
		{Name: "uk", Continent: "europe", Demand: 0.3},
	}
	if !reflect.DeepEqual(countries, wantCountries) {
		t.Errorf("countries = %+v, want %+v", countries, wantCountries)
	}
	if want := []string{"asia", "europe"}; !reflect.DeepEqual(continents, want) {
		t.Errorf("continents = %v, want %v", continents, want)
	}
	if want := map[string]float64{"xk": 0.1}; !reflect.DeepEqual(unmatched, want) {
		t.Errorf("unmatched = %v, want %v", unmatched, want)
	}
}

func TestCountriesIgnoresOtherZones(t *testing.T) {
	rows := []ZoneRow{
		{ID: 1, Name: "@"},
		{ID: 2, Name: "europe", ParentID: 1},
		{ID: 3, Name: "de", ParentID: 2},
		{ID: 4, Name: "berlin", ParentID: 3}, // child of a country
		{ID: 5, Name: "orphan", ParentID: 99},
		{ID: 6, Name: "loose"},
	}
	countries, continents, unmatched := Countries(rows, nil)
	if want := []zones.Country{{Name: "de", Continent: "europe"}}; !reflect.DeepEqual(countries, want) {
		t.Errorf("countries = %+v, want %+v", countries, want)
	}
	if want := []string{"europe"}; !reflect.DeepEqual(continents, want) {
		t.Errorf("continents = %v, want %v", continents, want)
	}
	if len(unmatched) != 0 {
		t.Errorf("unmatched = %v, want none", unmatched)
	}
}

func TestCountriesDemandForContinentIsUnmatched(t *testing.T) {
	rows := []ZoneRow{
		{ID: 1, Name: "@"},
		{ID: 2, Name: "europe", ParentID: 1},
		{ID: 3, Name: "de", ParentID: 2},
	}
	countries, _, unmatched := Countries(rows, map[string]float64{"europe": 0.4, "de": 0.5})
	if want := []zones.Country{{Name: "de", Continent: "europe", Demand: 0.5}}; !reflect.DeepEqual(countries, want) {
		t.Errorf("countries = %+v, want %+v", countries, want)
	}
	if want := map[string]float64{"europe": 0.4}; !reflect.DeepEqual(unmatched, want) {
		t.Errorf("unmatched = %v, want %v", unmatched, want)
	}
}

func TestServerFromRow(t *testing.T) {
	account := pgtype.Int8{Int64: 5, Valid: true}
	tests := []struct {
		name    string
		row     ntpdb.ListActiveServersRow
		wantV   zones.IPVersion
		wantIP  string
		wantErr bool
	}{
		{"v4 ok", ntpdb.ListActiveServersRow{ID: 1, Ip: "192.0.2.1", IpVersion: ntpdb.ServersIpVersionV4, Netspeed: 1000, AccountID: account}, zones.V4, "192.0.2.1", false},
		{"v6 ok", ntpdb.ListActiveServersRow{ID: 2, Ip: "2001:db8::1", IpVersion: ntpdb.ServersIpVersionV6, Netspeed: 1000}, zones.V6, "2001:db8::1", false},
		{"v6 address as v4", ntpdb.ListActiveServersRow{ID: 3, Ip: "2001:db8::1", IpVersion: ntpdb.ServersIpVersionV4}, "", "", true},
		{"v4 address as v6", ntpdb.ListActiveServersRow{ID: 4, Ip: "192.0.2.1", IpVersion: ntpdb.ServersIpVersionV6}, "", "", true},
		{"v4-mapped as v6", ntpdb.ListActiveServersRow{ID: 5, Ip: "::ffff:192.0.2.1", IpVersion: ntpdb.ServersIpVersionV6}, "", "", true},
		{"not an address", ntpdb.ListActiveServersRow{ID: 6, Ip: "example.org", IpVersion: ntpdb.ServersIpVersionV4}, "", "", true},
		{"unknown version", ntpdb.ListActiveServersRow{ID: 7, Ip: "192.0.2.1", IpVersion: "v5"}, "", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, s, err := serverFromRow(tt.row)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got version %q server %+v", v, s)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if v != tt.wantV || s.IP != tt.wantIP || s.ID != tt.row.ID || s.Netspeed != tt.row.Netspeed {
				t.Errorf("got %q %+v", v, s)
			}
			if want := AccountKey(tt.row.AccountID, tt.row.ID); s.Account != want {
				t.Errorf("Account = %q, want %q", s.Account, want)
			}
		})
	}
}

// DNS serves a server only through the DNS zones it is a member of (the
// api's GetZoneActiveServers joins server_zones). A server in no DNS zone
// gets no DNS traffic today, so it must not add capacity or become
// overflow for any country.
func TestBuildServersSkipsServersInNoDNSZone(t *testing.T) {
	roles, _ := classify([]ZoneRow{
		{ID: 1, Name: "@"},
		{ID: 2, Name: "europe", ParentID: 1},
		{ID: 3, Name: "de", ParentID: 2},
	})
	rows := []ntpdb.ListActiveServersRow{
		{ID: 10, Ip: "192.0.2.10", IpVersion: ntpdb.ServersIpVersionV4, Netspeed: 1000},
		{ID: 11, Ip: "192.0.2.11", IpVersion: ntpdb.ServersIpVersionV4, Netspeed: 1000},
		{ID: 12, Ip: "2001:db8::12", IpVersion: ntpdb.ServersIpVersionV6, Netspeed: 1000},
	}
	memberships := []ntpdb.ServerZone{
		{ServerID: 10, ZoneID: 1},
		{ServerID: 10, ZoneID: 2},
		{ServerID: 10, ZoneID: 3},
		{ServerID: 12, ZoneID: 3},
		// server 11 is in no DNS zone
	}
	servers, err := buildServers(rows, memberships, roles)
	if err != nil {
		t.Fatal(err)
	}
	want := map[zones.IPVersion][]zones.Server{
		zones.V4: {{ID: 10, IP: "192.0.2.10", Netspeed: 1000, Account: "s10", Countries: []string{"de"}, Continents: []string{"europe"}, InGlobal: true}},
		zones.V6: {{ID: 12, IP: "2001:db8::12", Netspeed: 1000, Account: "s12", Countries: []string{"de"}}},
	}
	if !reflect.DeepEqual(servers, want) {
		t.Errorf("servers = %+v, want %+v", servers, want)
	}
}
