package zones

import (
	"fmt"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

// testConfig has the floor at 1, no server minimum factor and no limits.
func testConfig() Config {
	c := DefaultConfig()
	c.MinServersFloor = 1
	c.MinServersFactor = 0
	c.ServerLimit = 1.0
	c.AccountLimit = 1.0
	return c
}

func limited(c Config, server, account float64) Config {
	c.ServerLimit = server
	c.AccountLimit = account
	return c
}

// srv makes a server with the given account in the given countries.
func srv(id, netspeed int64, account string, countries ...string) Server {
	return Server{
		ID:        id,
		IP:        fmt.Sprintf("192.0.2.%d", id%250+1),
		Netspeed:  netspeed,
		Account:   account,
		Countries: countries,
		InGlobal:  true,
	}
}

func ctry(name, continent string, demand float64) Country {
	return Country{Name: name, Continent: continent, Demand: demand}
}

// input builds an Input. Each server's continents are those of its
// countries.
func input(countries []Country, servers ...Server) Input {
	cont := map[string]string{}
	var continents []string
	for _, c := range countries {
		cont[c.Name] = c.Continent
		if !slices.Contains(continents, c.Continent) {
			continents = append(continents, c.Continent)
		}
	}
	sort.Strings(continents)
	for i := range servers {
		var cs []string
		for _, c := range servers[i].Countries {
			cs = append(cs, cont[c])
		}
		slices.Sort(cs)
		servers[i].Continents = slices.Compact(cs)
	}
	return Input{IPVersion: V4, Servers: servers, Countries: countries, Continents: continents}
}

func assertAccounting(t *testing.T, res Result) {
	t.Helper()
	var allocated float64
	for _, z := range res.Countries {
		allocated += z.Total()
	}
	if d := math.Abs(res.Capacity - allocated - res.Residual); d > 1e-6 {
		t.Errorf("accounting: capacity %v != allocated %v + residual %v (off by %v)", res.Capacity, allocated, res.Residual, d)
	}
}

func mustAllocate(t *testing.T, in Input, cfg Config, slot int64) Result {
	t.Helper()
	res, err := Allocate(in, cfg, slot)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	assertAccounting(t, res)
	return res
}

func zoneOf(t *testing.T, res Result, name string) ZoneResult {
	t.Helper()
	for _, z := range res.Countries {
		if z.Name == name {
			return z
		}
	}
	t.Fatalf("no zone %q in the result", name)
	return ZoneResult{}
}

func weightOf(z ZoneResult, id int64) float64 {
	for _, m := range z.Members {
		if m.ServerID == id {
			return m.Weight
		}
	}
	return 0
}

func TestTargetsAndMinServers(t *testing.T) {
	cfg := testConfig()
	cfg.MinServersFloor = 2
	cfg.MinServersFactor = 0.3
	var servers []Server
	for i := int64(1); i <= 5; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "a"))
		servers = append(servers, srv(i+10, 100, fmt.Sprintf("b%d", i), "b"))
	}
	in := input([]Country{ctry("a", "europe", 0.75), ctry("b", "europe", 0.25)}, servers...)
	res := mustAllocate(t, in, cfg, 0)
	a, b := zoneOf(t, res, "a"), zoneOf(t, res, "b")
	if a.MinServers != 3 || b.MinServers != 2 {
		t.Errorf("min servers = %d and %d, want 3 and 2", a.MinServers, b.MinServers)
	}
	near(t, "target a", a.Target, 750, 1e-9)
	near(t, "target b", b.Target, 250, 1e-9)
	if res.Capacity != 1000 || res.Servers != 10 {
		t.Errorf("capacity %v servers %d, want 1000 and 10", res.Capacity, res.Servers)
	}
}

func TestSplitOffers(t *testing.T) {
	s := srv(1, 100, "a1", "p", "q")
	got := splitOffers(s, map[string]float64{"p": 0.3, "q": 0.1})
	near(t, "p", got["p"], 75, 1e-9)
	near(t, "q", got["q"], 25, 1e-9)
	if got := splitOffers(s, map[string]float64{"p": 0, "q": 0}); len(got) != 0 {
		t.Errorf("zero demand: %v, want empty", got)
	}
	// Only the countries with demand take part.
	got = splitOffers(s, map[string]float64{"p": 0.3})
	if len(got) != 1 || math.Abs(got["p"]-100) > 1e-9 {
		t.Errorf("one country with demand: %v", got)
	}
}

func TestServerInTwoCountries(t *testing.T) {
	servers := []Server{srv(1, 100, "a1", "p", "q")}
	for i := int64(2); i <= 5; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "x"))
	}
	in := input([]Country{ctry("p", "europe", 0.3), ctry("q", "europe", 0.1), ctry("x", "europe", 0)}, servers...)
	res := mustAllocate(t, in, testConfig(), 0)
	p, q := zoneOf(t, res, "p"), zoneOf(t, res, "q")
	near(t, "p native", p.Native, 75, 1e-6)
	near(t, "q native", q.Native, 25, 1e-6)
	if p.Total() < 0.9*150-1e-6 || q.Total() < 0.9*50-1e-6 {
		t.Errorf("totals %v and %v, want at least 135 and 45", p.Total(), q.Total())
	}
	if !p.Satisfied || !q.Satisfied {
		t.Errorf("satisfied = %v and %v", p.Satisfied, q.Satisfied)
	}
}

func TestExcessIsLent(t *testing.T) {
	var servers []Server
	for i := int64(1); i <= 4; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "de"))
	}
	in := input([]Country{ctry("de", "europe", 0.1), ctry("fr", "europe", 0.9)}, servers...)
	res := mustAllocate(t, in, testConfig(), 0)
	de, fr := zoneOf(t, res, "de"), zoneOf(t, res, "fr")
	near(t, "de native", de.Native, 40, 1e-6)
	near(t, "de imported", de.Imported, 0, 1e-6)
	near(t, "fr imported", fr.Imported, 324, 1e-6)
	near(t, "fr native", fr.Native, 0, 1e-9)
	near(t, "residual", res.Residual, 36, 1e-6)
	var ws []float64
	for _, m := range fr.Members {
		if !m.Imported {
			t.Errorf("fr member %d is not imported", m.ServerID)
		}
		ws = append(ws, m.Weight)
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(ws)))
	if len(ws) != 4 {
		t.Fatalf("fr members = %v, want 4", ws)
	}
	for i, want := range []float64{90, 90, 90, 54} {
		near(t, "fr weight", ws[i], want, 1e-6)
	}
	if len(res.Supply) != 1 {
		t.Errorf("supply = %v, want de only", res.Supply)
	}
	near(t, "de lent", res.Supply["de"].Lent, 324, 1e-6)
	near(t, "de idle", res.Supply["de"].Idle, 36, 1e-6)
}

func TestSupplyFollowsNativeOffers(t *testing.T) {
	// Server 1 offers p 750 and q 250 and fills both natively (300 and
	// 100). r has no servers and imports 450 of the 600 left.
	in := input([]Country{ctry("p", "europe", 0.3), ctry("q", "europe", 0.1), ctry("r", "europe", 0.5)},
		srv(1, 1000, "a1", "p", "q"))
	res := mustAllocate(t, in, testConfig(), 0)
	near(t, "r imported", zoneOf(t, res, "r").Imported, 450, 1e-6)
	near(t, "p lent", res.Supply["p"].Lent, 337.5, 1e-6)
	near(t, "p idle", res.Supply["p"].Idle, 112.5, 1e-6)
	near(t, "q lent", res.Supply["q"].Lent, 112.5, 1e-6)
	near(t, "q idle", res.Supply["q"].Idle, 37.5, 1e-6)
	if _, ok := res.Supply["r"]; ok {
		t.Errorf("r has no servers but has supply %v", res.Supply["r"])
	}
}

func TestSupplySplitsZeroDemandServersEqually(t *testing.T) {
	servers := []Server{
		srv(1, 100, "a1", "p"),
		srv(2, 300, "a2", "y", "z"), // both without demand
		srv(3, 200, "a3"),           // in no country
	}
	in := input([]Country{ctry("p", "europe", 0.6), ctry("y", "europe", 0), ctry("z", "europe", 0)}, servers...)
	res := mustAllocate(t, in, testConfig(), 0)

	y, z, none := res.Supply["y"], res.Supply["z"], res.Supply[""]
	near(t, "y lent", y.Lent, z.Lent, 1e-9)
	near(t, "y idle", y.Idle, z.Idle, 1e-9)
	near(t, "y and z", y.Lent+y.Idle+z.Lent+z.Idle, 300, 1e-6)
	near(t, "no country", none.Lent+none.Idle, 200, 1e-6)

	var lent, idle, imported float64
	for _, s := range res.Supply {
		lent += s.Lent
		idle += s.Idle
	}
	for _, c := range res.Countries {
		imported += c.Imported
	}
	near(t, "lent vs imported", lent, imported, 1e-6)
	near(t, "idle vs residual", idle, res.Residual, 1e-6)
	if imported <= 0 {
		t.Errorf("p imported nothing; the test needs it to import")
	}
}

func TestSupplyKeepsZeroDemandCountryOfMixedServer(t *testing.T) {
	// Server 1 is the only server in y, which has no demand; all its
	// supply goes to p, but y still gets an entry.
	in := input([]Country{ctry("p", "europe", 0.5), ctry("q", "europe", 0.4), ctry("y", "europe", 0)},
		srv(1, 1000, "a1", "p", "y"))
	res := mustAllocate(t, in, testConfig(), 0)
	y, ok := res.Supply["y"]
	if !ok {
		t.Fatalf("supply = %v, want an entry for y", res.Supply)
	}
	if y != (Supply{}) {
		t.Errorf("y supply = %+v, want zero", y)
	}
	near(t, "p lent", res.Supply["p"].Lent, zoneOf(t, res, "q").Imported, 1e-6)
}

func TestTinyZoneIsFilled(t *testing.T) {
	// The pool is big and t's target is 1, far below eps × capacity: t
	// still gets filled.
	var servers []Server
	for i := int64(1); i <= 4; i++ {
		servers = append(servers, srv(i, 1_000_000_000, fmt.Sprintf("a%d", i), "x"))
	}
	in := input([]Country{ctry("t", "europe", 1/4e9), ctry("x", "europe", 0)}, servers...)
	cfg := testConfig()
	cfg.MinServersFloor = 2
	res := mustAllocate(t, in, cfg, 0)
	tz := zoneOf(t, res, "t")
	if !tz.Satisfied {
		t.Errorf("t = %+v, want it satisfied", tz)
	}
	if len(tz.Members) < 2 {
		t.Errorf("t has %d members, want at least 2", len(tz.Members))
	}
}

func TestSelfSufficientZoneKeepsCapacity(t *testing.T) {
	servers := []Server{srv(1, 900, "a1", "k")}
	for i := int64(2); i <= 10; i++ {
		servers = append(servers, srv(i, 10, fmt.Sprintf("a%d", i), "k"))
	}
	servers = append(servers, srv(11, 10, "a11", "x"))
	in := input([]Country{ctry("k", "europe", 0.1), ctry("x", "europe", 0)}, servers...)
	res := mustAllocate(t, in, limited(testConfig(), 0.15, 0.20), 0)
	k := zoneOf(t, res, "k")
	near(t, "native", k.Native, 100, 1e-6)
	near(t, "big server", weightOf(k, 1), 100*15.0/105, 1e-6)
	near(t, "imported", k.Imported, 0, 1e-9)
}

func TestCapacityRichServerPoorZone(t *testing.T) {
	cfg := testConfig()
	cfg.MinServersFloor = 20
	var servers []Server
	for i := int64(1); i <= 10; i++ {
		servers = append(servers, srv(i, 1000, fmt.Sprintf("a%d", i), "k"))
	}
	for i := int64(11); i <= 40; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "x"))
	}
	in := input([]Country{ctry("k", "europe", 0.5), ctry("x", "europe", 0)}, servers...)
	res := mustAllocate(t, in, cfg, 0)
	k := zoneOf(t, res, "k")
	near(t, "native", k.Native, 6500, 1e-6)
	near(t, "imported", k.Imported, 1000, 1e-6)
	if len(k.Members) != 20 {
		t.Errorf("members = %d, want 20", len(k.Members))
	}
	for _, m := range k.Members {
		if !m.Imported && m.Weight > 650+1e-6 {
			t.Errorf("native %d has weight %v, want at most 650", m.ServerID, m.Weight)
		}
		if m.Imported {
			near(t, "imported member", m.Weight, 100, 1e-6)
		}
	}
	if !k.Satisfied {
		t.Errorf("k not satisfied")
	}
	near(t, "residual", res.Residual, 5500, 1e-6)
}

func TestScarceContinentPoolIsShared(t *testing.T) {
	servers := []Server{srv(1, 100, "ax", "x")}
	for i := int64(2); i <= 4; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "y"))
	}
	in := input([]Country{
		ctry("a", "europe", 0.375), ctry("b", "europe", 0.125), ctry("x", "europe", 0),
		ctry("y", "asia", 0.5),
	}, servers...)
	res := mustAllocate(t, in, testConfig(), 0)
	a, b := zoneOf(t, res, "a"), zoneOf(t, res, "b")
	near(t, "x in a", weightOf(a, 1), 75, 1e-6)
	near(t, "x in b", weightOf(b, 1), 25, 1e-6)
	near(t, "a total", a.Total(), 135, 1e-6)
	near(t, "b total", b.Total(), 45, 1e-6)
	near(t, "residual", res.Residual, 20, 1e-6)
}

func TestOneDonorCountsOnce(t *testing.T) {
	cfg := testConfig()
	cfg.MinServersFloor = 4
	in := input([]Country{ctry("d", "europe", 1.0), ctry("x", "europe", 0)},
		srv(1, 100, "a1", "d"), srv(2, 10000, "a2", "x"))
	res := mustAllocate(t, in, cfg, 0)
	d := zoneOf(t, res, "d")
	near(t, "total", d.Total(), 9090, 1e-6)
	if len(d.Members) != 2 {
		t.Errorf("members = %d, want 2", len(d.Members))
	}
	if d.Satisfied {
		t.Errorf("d is satisfied with 2 of 4 servers")
	}
}

func TestCountStuckZoneStops(t *testing.T) {
	cfg := testConfig()
	cfg.MinServersFloor = 20
	in := input([]Country{ctry("z", "europe", 0.001), ctry("x", "europe", 0)}, srv(1, 1000, "a1", "x"))
	res := mustAllocate(t, in, cfg, 0)
	z := zoneOf(t, res, "z")
	near(t, "total", z.Total(), 0.9*1.0, 1e-6)
	if len(z.Members) != 1 {
		t.Errorf("members = %d, want 1", len(z.Members))
	}
}

func TestSingleOperatorZoneEmpties(t *testing.T) {
	in := input([]Country{ctry("z", "europe", 1.0)},
		srv(1, 100, "a1", "z"), srv(2, 100, "a1", "z"), srv(3, 100, "a1", "z"))
	res := mustAllocate(t, in, limited(testConfig(), 1.0, 0.2), 0)
	z := zoneOf(t, res, "z")
	if len(z.Members) != 0 {
		t.Errorf("members = %v, want none", z.Members)
	}
	near(t, "residual", res.Residual, 300, 1e-6)
}

func TestHopelessZoneDoesNotStarve(t *testing.T) {
	servers := []Server{srv(1, 20, "a1", "k")}
	for i := int64(2); i <= 5; i++ {
		servers = append(servers, srv(i, 20, fmt.Sprintf("a%d", i+4), "k"))
	}
	for i := int64(11); i <= 14; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i-9), "x"))
	}
	in := input([]Country{ctry("h", "europe", 0.5), ctry("k", "europe", 0.5), ctry("x", "europe", 0)}, servers...)
	res := mustAllocate(t, in, limited(testConfig(), 1.0, 0.2), 0)
	h, k := zoneOf(t, res, "h"), zoneOf(t, res, "k")
	if len(h.Members) != 0 {
		t.Errorf("h has members %v, want none", h.Members)
	}
	near(t, "k native", k.Native, 100, 1e-6)
	near(t, "k total", k.Total(), 225, 1e-6)
	near(t, "residual", res.Residual, 275, 1e-6)
}

func TestAccountNativeAndOverflowInOneZone(t *testing.T) {
	var servers []Server
	for i := int64(1); i <= 5; i++ {
		servers = append(servers, srv(i, 100, fmt.Sprintf("a%d", i), "z"))
	}
	servers = append(servers, srv(6, 1000, "a1", "x"))
	in := input([]Country{ctry("z", "europe", 0.5), ctry("x", "europe", 0)}, servers...)
	res := mustAllocate(t, in, limited(testConfig(), 1.0, 0.2), 0)
	z := zoneOf(t, res, "z")
	near(t, "native", z.Native, 500, 1e-6)
	near(t, "imported", z.Imported, 0, 1e-6)
}

func TestSortShort(t *testing.T) {
	zs := []shortZone{
		{Name: "A", Total: 10, Target: 100, Demand: 0.2},
		{Name: "B", Total: 50, Target: 100, Demand: 0.2},
		{Name: "C", Total: 10, Target: 100, Demand: 0.3},
	}
	sortShort(zs)
	var got []string
	for _, z := range zs {
		got = append(got, z.Name)
	}
	if want := []string{"C", "A", "B"}; !reflect.DeepEqual(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestDominatedZonesFillEachOther(t *testing.T) {
	in := input([]Country{ctry("p", "europe", 0.5), ctry("q", "europe", 0.5)},
		srv(1, 100, "a1", "p"), srv(2, 100, "a1", "p"),
		srv(3, 100, "a2", "q"), srv(4, 100, "a2", "q"))
	res := mustAllocate(t, in, limited(testConfig(), 1.0, 0.5), 0)
	for _, name := range []string{"p", "q"} {
		z := zoneOf(t, res, name)
		if z.Total() < 180-1e-6 {
			t.Errorf("%s total = %v, want at least 180", name, z.Total())
		}
		acct := map[string]float64{}
		for _, m := range z.Members {
			acct[m.Account] += m.Weight
		}
		if len(acct) != 2 {
			t.Errorf("%s has accounts %v, want both", name, acct)
		}
		for a, w := range acct {
			if w > 0.5*z.Total()*(1+1e-9) {
				t.Errorf("%s account %s has %v of %v", name, a, w, z.Total())
			}
		}
	}
}

func TestOverflowShareFollowsSpare(t *testing.T) {
	in := input([]Country{ctry("z", "europe", 0.01), ctry("x", "europe", 0)},
		srv(1, 1000, "a1", "x"), srv(2, 2000, "a2", "x"), srv(3, 3000, "a3", "x"))
	const slots = 6000
	first := map[int64]int{}
	for slot := int64(0); slot < slots; slot++ {
		z := zoneOf(t, mustAllocate(t, in, testConfig(), slot), "z")
		if len(z.Members) != 1 {
			t.Fatalf("slot %d: members = %v, want one", slot, z.Members)
		}
		first[z.Members[0].ServerID]++
	}
	for id, want := range map[int64]float64{1: 1.0 / 6, 2: 2.0 / 6, 3: 3.0 / 6} {
		got := float64(first[id]) / slots
		if math.Abs(got-want) > 0.03 {
			t.Errorf("server %d is z's first overflow in %.3f of slots, want %.3f ± 0.03", id, got, want)
		}
	}
}

func TestDeterministicWithinSlot(t *testing.T) {
	in := scaleInput(rand.New(rand.NewPCG(1, 2)), 200, 20)
	cfg := DefaultConfig()
	a := mustAllocate(t, in, cfg, 5)
	b := mustAllocate(t, in, cfg, 5)
	if !reflect.DeepEqual(a, b) {
		t.Errorf("two runs with the same slot differ")
	}
	c := mustAllocate(t, in, cfg, 6)
	if reflect.DeepEqual(a, c) {
		t.Errorf("a different slot gave the same allocation")
	}
}

func TestFallbackMembership(t *testing.T) {
	s1 := srv(1, 100, "a1", "de")
	s2 := srv(2, 200, "a2", "de")
	s2.InGlobal = false
	s3 := srv(3, 300, "a3", "us")
	in := input([]Country{ctry("de", "europe", 0.5), ctry("us", "north-america", 0.5)}, s1, s2, s3)
	// s3 is also a member of europe by staff assignment.
	in.Servers[2].Continents = []string{"europe", "north-america"}
	res := mustAllocate(t, in, testConfig(), 0)

	ids := func(ms []Member) []int64 {
		var r []int64
		for _, m := range ms {
			r = append(r, m.ServerID)
		}
		return r
	}
	if got, want := ids(res.Global), []int64{1, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("global = %v, want %v", got, want)
	}
	if got, want := ids(res.Continents["europe"]), []int64{1, 2, 3}; !reflect.DeepEqual(got, want) {
		t.Errorf("europe = %v, want %v", got, want)
	}
	if got, want := ids(res.Continents["north-america"]), []int64{3}; !reflect.DeepEqual(got, want) {
		t.Errorf("north-america = %v, want %v", got, want)
	}
	for _, m := range res.Continents["europe"] {
		if m.ServerID == 2 && m.Weight != 200 {
			t.Errorf("continent weight = %v, want the full netspeed 200", m.Weight)
		}
	}
}

// An IP version with no eligible servers has no capacity; Allocate returns
// empty zones instead of failing, so the other IP version still builds.
func TestAllocateNoServers(t *testing.T) {
	in := input([]Country{ctry("de", "europe", 0.6), ctry("jp", "asia", 0.4)})
	res := mustAllocate(t, in, DefaultConfig(), 0)
	assertAccounting(t, res)
	if res.Capacity != 0 || res.Servers != 0 {
		t.Errorf("Capacity %v, Servers %d; want 0, 0", res.Capacity, res.Servers)
	}
	for _, z := range res.Countries {
		if len(z.Members) != 0 || z.Satisfied {
			t.Errorf("zone %s: %d members, satisfied %v; want empty and short", z.Name, len(z.Members), z.Satisfied)
		}
	}
}

func TestAllocateErrors(t *testing.T) {
	countries := []Country{ctry("de", "europe", 0.5)}
	good := func() Input { return input(countries, srv(1, 100, "a1", "de"), srv(2, 100, "a2", "de")) }
	tests := []struct {
		name   string
		modify func(*Input, *Config)
		want   string
	}{
		{"duplicate ID", func(in *Input, _ *Config) { in.Servers[1].ID = 1 }, "duplicate server"},
		{"netspeed zero", func(in *Input, _ *Config) { in.Servers[1].Netspeed = 0 }, "netspeed"},
		{"unknown country", func(in *Input, _ *Config) { in.Servers[1].Countries = []string{"fr"} }, "fr"},
		{"unknown continent", func(in *Input, _ *Config) { in.Servers[1].Continents = []string{"asia"} }, "asia"},
		{"coverage above keep", func(_ *Input, c *Config) { c.Coverage, c.Keep = 0.95, 0.9 }, "coverage"},
		{"keep too large", func(_ *Input, c *Config) { c.Keep = 1.6 }, "keep"},
		{"server limit zero", func(_ *Input, c *Config) { c.ServerLimit = 0 }, "server limit"},
		{"account limit above one", func(_ *Input, c *Config) { c.AccountLimit = 1.1 }, "account limit"},
		{"floor zero", func(_ *Input, c *Config) { c.MinServersFloor = 0 }, "floor"},
		{"negative factor", func(_ *Input, c *Config) { c.MinServersFactor = -1 }, "factor"},
		{"short slot", func(_ *Input, c *Config) { c.SlotLength = 30 * time.Second }, "slot length"},
		{"fractional slot", func(_ *Input, c *Config) { c.SlotLength = 60500 * time.Millisecond }, "whole seconds"},
		{"negative demand", func(in *Input, _ *Config) { in.Countries[0].Demand = -0.1 }, "demand"},
		{"demand above one", func(in *Input, _ *Config) {
			in.Countries = append(in.Countries, ctry("fr", "europe", 0.6))
		}, "demand"},
		{"duplicate country", func(in *Input, _ *Config) {
			in.Countries = append(in.Countries, ctry("de", "europe", 0.1))
		}, "duplicate country"},
	}
	if _, err := Allocate(good(), testConfig(), 0); err != nil {
		t.Fatalf("baseline input fails: %v", err)
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in, cfg := good(), testConfig()
			in.Countries = slices.Clone(in.Countries)
			tt.modify(&in, &cfg)
			_, err := Allocate(in, cfg, 0)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want one mentioning %q", err, tt.want)
			}
		})
	}
}

// scaleInput generates servers across countries: demand and server counts
// both follow a power law, so some countries have far more capacity than
// demand and many have none.
func scaleInput(rng *rand.Rand, nServers, nCountries int) Input {
	continents := []string{"africa", "asia", "europe", "north-america", "oceania", "south-america"}
	countries := make([]Country, nCountries)
	var sum float64
	for i := range countries {
		d := 1 / math.Pow(float64(i+1), 1.1)
		countries[i] = Country{Name: fmt.Sprintf("c%03d", i), Continent: continents[rng.IntN(len(continents))], Demand: d}
		sum += d
	}
	for i := range countries {
		countries[i].Demand = countries[i].Demand / sum * 0.98
	}
	// Server placement: a different power law from demand, so capacity and
	// demand don't line up.
	place := make([]float64, nCountries)
	var psum float64
	for i := range place {
		place[i] = 1 / math.Pow(float64(rng.IntN(nCountries)+1), 1.0)
		psum += place[i]
	}
	pick := func() int {
		r := rng.Float64() * psum
		for i, p := range place {
			r -= p
			if r <= 0 {
				return i
			}
		}
		return nCountries - 1
	}
	speeds := []int64{10000, 25000, 50000, 100000, 250000, 512000, 1000000}
	nAccounts := nServers / 3
	servers := make([]Server, nServers)
	for i := range servers {
		c := pick()
		cs := []string{countries[c].Name}
		if rng.IntN(20) == 0 {
			if c2 := pick(); c2 != c {
				cs = append(cs, countries[c2].Name)
				sort.Strings(cs)
			}
		}
		acct := int(math.Pow(rng.Float64(), 2) * float64(nAccounts))
		servers[i] = srv(int64(i+1), speeds[rng.IntN(len(speeds))], fmt.Sprintf("a%d", acct), cs...)
	}
	return input(countries, servers...)
}

func TestAllocateScale(t *testing.T) {
	if testing.Short() {
		t.Skip("slow")
	}
	in := scaleInput(rand.New(rand.NewPCG(42, 7)), 3500, 246)
	start := time.Now()
	res, err := Allocate(in, DefaultConfig(), 123)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Allocate: %v", err)
	}
	t.Logf("allocated %d servers over %d countries in %v", len(in.Servers), len(in.Countries), elapsed)
	if elapsed > 10*time.Second {
		t.Errorf("took %v, want under 10s", elapsed)
	}
	assertAccounting(t, res)
	var satisfied int
	for _, z := range res.Countries {
		if z.Satisfied {
			satisfied++
		}
	}
	t.Logf("%d of %d zones satisfied, residual %.0f of %.0f", satisfied, len(res.Countries), res.Residual, res.Capacity)
}

// TestAllocateRandomInputs runs many small generated inputs. Allocate
// checks the limits on every zone it returns and errors when they break or
// when the backfill doesn't settle, so a clean run is the assertion, along
// with the accounting.
func TestAllocateRandomInputs(t *testing.T) {
	configs := []Config{DefaultConfig(), testConfig(), limited(testConfig(), 0.3, 0.4)}
	for seed := uint64(0); seed < 300; seed++ {
		rng := rand.New(rand.NewPCG(seed, 99))
		in := scaleInput(rng, 20+rng.IntN(300), 5+rng.IntN(60))
		cfg := configs[int(seed)%len(configs)]
		res, err := Allocate(in, cfg, int64(seed))
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		assertAccounting(t, res)
		assertImportBreakdown(t, res)
		for _, z := range res.Countries {
			seen := map[int64]bool{}
			for _, m := range z.Members {
				if m.Weight <= 0 || seen[m.ServerID] {
					t.Fatalf("seed %d zone %s: bad member %+v", seed, z.Name, m)
				}
				seen[m.ServerID] = true
			}
		}
	}
}

func TestImportsBySourceAndPass(t *testing.T) {
	tests := []struct {
		name      string
		countries []Country
		servers   []Server
		want      []ImportShare
	}{
		{
			"both passes",
			[]Country{ctry("y", "asia", 0), ctry("x", "europe", 0)},
			[]Server{srv(1, 40, "a1", "y"), srv(2, 160, "a2", "x")},
			[]ImportShare{{"asia", PassContinent, 40}, {"europe", PassGlobal, 50}},
		},
		{
			"continent pass uses its own continent",
			[]Country{ctry("y", "asia", 0), ctry("x", "europe", 0)},
			[]Server{srv(1, 200, "a1", "x", "y")},
			[]ImportShare{{"asia", PassContinent, 90}},
		},
		{
			"global pass splits distinct country continents",
			[]Country{ctry("w", "africa", 0), ctry("x", "europe", 0), ctry("y", "europe", 0)},
			[]Server{srv(1, 200, "a1", "w", "x", "y")},
			[]ImportShare{{"africa", PassGlobal, 45}, {"europe", PassGlobal, 45}},
		},
		{"server has no country", nil, []Server{srv(1, 200, "a1")}, []ImportShare{{NoContinent, PassGlobal, 90}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := input(append(tc.countries, ctry("a", "asia", 0.5)), tc.servers...)
			for i := range in.Servers {
				in.Servers[i].Continents = nil
			}
			res := mustAllocate(t, in, testConfig(), 0)
			got := zoneOf(t, res, "a").ImportedFrom
			if len(got) != len(tc.want) {
				t.Fatalf("import shares = %v, want %v", got, tc.want)
			}
			for i, want := range tc.want {
				if got[i].Continent != want.Continent || got[i].Pass != want.Pass || math.Abs(got[i].Weight-want.Weight) > 1e-6 {
					t.Errorf("share %d = %+v, want %+v", i, got[i], want)
				}
			}
			assertImportBreakdown(t, res)
		})
	}
}

func TestImportedMemberReceivesWeightFromBothPasses(t *testing.T) {
	in := input([]Country{ctry("a", "asia", 0.5), ctry("y", "asia", 0), ctry("x", "europe", 0)},
		srv(1, 20, "a1", "y"), srv(2, 100, "a2", "y"), srv(3, 80, "a3", "x"))
	res := mustAllocate(t, in, limited(testConfig(), 0.5, 1), 0)
	a := zoneOf(t, res, "a")
	for _, member := range a.Members {
		if member.ServerID == 2 && member.ByPass[PassContinent] > 0 && member.ByPass[PassGlobal] > 0 {
			assertImportBreakdown(t, res)
			return
		}
	}
	t.Fatalf("expected server 2 to receive weight from both passes: %+v", a.Members)
}

func TestAllCountriesListsZeroDemand(t *testing.T) {
	in := input([]Country{ctry("b", "asia", 0.5), ctry("a", "asia", 0)}, srv(1, 200, "a1", "b"))
	res := mustAllocate(t, in, testConfig(), 0)
	if len(res.AllCountries) != 2 || res.AllCountries[0] != in.Countries[1] || res.AllCountries[1] != in.Countries[0] {
		t.Errorf("all countries = %+v, want a and b in name order", res.AllCountries)
	}
	if len(res.Countries) != 1 || res.Countries[0].Name != "b" {
		t.Errorf("allocated countries = %+v, want only b", res.Countries)
	}
}

func assertImportBreakdown(t *testing.T, res Result) {
	t.Helper()
	for _, z := range res.Countries {
		var total float64
		for _, share := range z.ImportedFrom {
			total += share.Weight
			if share.Weight <= 0 || (share.Pass == PassContinent && share.Continent != z.Continent) {
				t.Errorf("%s: invalid import share %+v", z.Name, share)
			}
		}
		if math.Abs(total-z.Imported) > 1e-9*max(1, z.Imported) {
			t.Errorf("%s: import shares total %g, want %g", z.Name, total, z.Imported)
		}
		for _, m := range z.Members {
			if !m.Imported {
				if m.ByPass != nil {
					t.Errorf("%s: native member %d has pass weights %v", z.Name, m.ServerID, m.ByPass)
				}
				continue
			}
			total := m.ByPass[PassContinent] + m.ByPass[PassGlobal]
			if math.Abs(total-m.Weight) > 1e-9*max(1, m.Weight) {
				t.Errorf("%s: member %d pass weights total %g, want %g", z.Name, m.ServerID, total, m.Weight)
			}
		}
	}
}
