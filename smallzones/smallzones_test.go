package smallzones

import (
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.ntppool.org/zonemanager/zones"
)

const tolerance = 1e-12

func c(name, continent string, demand float64) zones.Country {
	return zones.Country{Name: name, Continent: continent, Demand: demand}
}

func near(a, b float64) bool { return math.Abs(a-b) <= tolerance }

func fixture() (map[zones.IPVersion][]zones.Country, map[zones.IPVersion][]zones.Server) {
	countries := map[zones.IPVersion][]zones.Country{
		zones.V4: {
			c("aq", "antarctica", 0.000001),
			c("bv", "antarctica", 0),
			c("cv", "africa", 0),
			c("de", "europe", 0.1),
			c("km", "africa", 0.0001),
			c("mt", "europe", 0.0003),
			c("nr", "oceania", 0.0001),
			c("sn", "africa", 0.0004),
			c("za", "africa", 0.01),
		},
		zones.V6: {
			c("aq", "antarctica", 0),
			c("bv", "antarctica", 0),
			c("cv", "africa", 0),
			c("de", "europe", 0.1),
			c("km", "africa", 0.0002),
			c("mt", "europe", 0.0001),
			c("nr", "oceania", 0.0001),
			c("sn", "africa", 0.0003),
			c("za", "africa", 0.01),
		},
	}
	servers := map[zones.IPVersion][]zones.Server{
		zones.V4: {
			{ID: 1, Countries: []string{"za"}},
			{ID: 2, Countries: []string{"de"}},
		},
		zones.V6: {
			{ID: 3, Countries: []string{"de"}},
			{ID: 4, Countries: []string{"nr"}},
		},
	}
	return countries, servers
}

func demand(v4, v6 float64) map[zones.IPVersion]float64 {
	return map[zones.IPVersion]float64{zones.V4: v4, zones.V6: v6}
}

func chooseFixture(t *testing.T) []Zone {
	t.Helper()
	countries, servers := fixture()
	got, err := Choose(countries, servers, 0.0005)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func sameZones(t *testing.T, got, want []Zone) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d zones %+v, want %d", len(got), got, len(want))
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.Name != w.Name || g.Continent != w.Continent || len(g.Members) != len(w.Members) {
			t.Fatalf("zone %d: got %+v, want %+v", i, g, w)
		}
		for j := range w.Members {
			gm, wm := g.Members[j], w.Members[j]
			if gm.Name != wm.Name {
				t.Errorf("%s member %d: got %s, want %s", w.Name, j, gm.Name, wm.Name)
			}
			for _, v := range []zones.IPVersion{zones.V4, zones.V6} {
				if !near(gm.Demand[v], wm.Demand[v]) {
					t.Errorf("%s/%s %s demand %g, want %g", w.Name, wm.Name, v, gm.Demand[v], wm.Demand[v])
				}
			}
		}
	}
}

func TestChoose(t *testing.T) {
	got := chooseFixture(t)
	// za and de have servers; nr has a v6 server only, which still keeps
	// it out; antarctica's summed v6 demand is 0.
	sameZones(t, got, []Zone{
		{Name: "_small.africa", Continent: "africa", Members: []Member{
			{Name: "cv", Demand: demand(0, 0)},
			{Name: "km", Demand: demand(0.0001, 0.0002)},
			{Name: "sn", Demand: demand(0.0004, 0.0003)},
		}},
		{Name: "_small.europe", Continent: "europe", Members: []Member{
			{Name: "mt", Demand: demand(0.0003, 0.0001)},
		}},
	})
}

func TestChooseOff(t *testing.T) {
	countries, servers := fixture()
	got, err := Choose(countries, servers, 0)
	if err != nil || got != nil {
		t.Errorf("Choose(0) = %v, %v; want nil, nil", got, err)
	}
}

func TestChooseStrictThreshold(t *testing.T) {
	countries := map[zones.IPVersion][]zones.Country{
		zones.V4: {c("km", "africa", 0.0005), c("sn", "africa", 0.0001)},
		zones.V6: {c("km", "africa", 0.0001), c("sn", "africa", 0.0001)},
	}
	got, err := Choose(countries, nil, 0.0005)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || len(got[0].Members) != 1 || got[0].Members[0].Name != "sn" {
		t.Errorf("got %+v, want only sn as a member", got)
	}
}

func TestChooseMissingDemandCountsZero(t *testing.T) {
	// km has no demand row in v6: dbinput.Countries gives it Demand 0.
	countries := map[zones.IPVersion][]zones.Country{
		zones.V4: {c("km", "africa", 0.0001), c("sn", "africa", 0.0002)},
		zones.V6: {c("km", "africa", 0), c("sn", "africa", 0.0002)},
	}
	got, err := Choose(countries, nil, 0.0005)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %+v, want one zone", got)
	}
	z := got[0]
	if len(z.Members) != 2 || z.Members[0].Name != "km" {
		t.Fatalf("members %+v", z.Members)
	}
	if z.Members[0].Demand[zones.V6] != 0 {
		t.Errorf("km v6 demand %g, want 0", z.Members[0].Demand[zones.V6])
	}
	if d := z.Demand(zones.V6); !near(d, 0.0002) {
		t.Errorf("Demand(V6) = %g, want 0.0002", d)
	}
	if d := z.Demand(zones.V4); !near(d, 0.0003) {
		t.Errorf("Demand(V4) = %g, want 0.0003", d)
	}
}

func TestChooseMismatchedCountries(t *testing.T) {
	countries, servers := fixture()
	missing := map[zones.IPVersion][]zones.Country{
		zones.V4: countries[zones.V4],
		zones.V6: slices.DeleteFunc(slices.Clone(countries[zones.V6]), func(x zones.Country) bool { return x.Name == "km" }),
	}
	if _, err := Choose(missing, servers, 0.0005); err == nil || !strings.Contains(err.Error(), "km") {
		t.Errorf("missing country: err = %v, want one naming km", err)
	}

	moved := map[zones.IPVersion][]zones.Country{
		zones.V4: countries[zones.V4],
		zones.V6: slices.Clone(countries[zones.V6]),
	}
	for i := range moved[zones.V6] {
		if moved[zones.V6][i].Name == "km" {
			moved[zones.V6][i].Continent = "asia"
		}
	}
	if _, err := Choose(moved, servers, 0.0005); err == nil || !strings.Contains(err.Error(), "km") {
		t.Errorf("moved country: err = %v, want one naming km", err)
	}
}

func TestChooseStableOrder(t *testing.T) {
	countries, servers := fixture()
	want, err := Choose(countries, servers, 0.0005)
	if err != nil {
		t.Fatal(err)
	}

	shuffled := map[zones.IPVersion][]zones.Country{}
	for v, list := range countries {
		l := slices.Clone(list)
		slices.Reverse(l)
		shuffled[v] = l
	}
	got, err := Choose(shuffled, servers, 0.0005)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("shuffled input: got %+v, want %+v", got, want)
	}
}

func TestChooseDuplicateCountry(t *testing.T) {
	countries, servers := fixture()
	countries[zones.V4] = append(countries[zones.V4], c("km", "africa", 0.0001))
	if _, err := Choose(countries, servers, 0.0005); err == nil || !strings.Contains(err.Error(), "km") {
		t.Errorf("err = %v, want one naming km", err)
	}
}

func TestMerge(t *testing.T) {
	countries, _ := fixture()
	shared := chooseFixture(t)

	got, err := Merge(countries[zones.V4], zones.V4, shared)
	if err != nil {
		t.Fatal(err)
	}
	// "_" sorts before lowercase letters.
	names := make([]string, len(got))
	for i, x := range got {
		names[i] = x.Name
	}
	want := []string{"_small.africa", "_small.europe", "aq", "bv", "de", "nr", "za"}
	if !slices.Equal(names, want) {
		t.Fatalf("names %v, want %v", names, want)
	}
	if got[0].Continent != "africa" || !near(got[0].Demand, 0.0005) {
		t.Errorf("_small.africa = %+v", got[0])
	}
	if got[1].Continent != "europe" || !near(got[1].Demand, 0.0003) {
		t.Errorf("_small.europe = %+v", got[1])
	}
	for _, x := range got[2:] {
		i := slices.IndexFunc(countries[zones.V4], func(o zones.Country) bool { return o.Name == x.Name })
		if i < 0 || !reflect.DeepEqual(x, countries[zones.V4][i]) {
			t.Errorf("country %s changed: %+v", x.Name, x)
		}
	}

	v6, err := Merge(countries[zones.V6], zones.V6, shared)
	if err != nil {
		t.Fatal(err)
	}
	if !near(v6[0].Demand, 0.0005) || !near(v6[1].Demand, 0.0001) {
		t.Errorf("v6 demand %g, %g", v6[0].Demand, v6[1].Demand)
	}
}

func TestMergeNameCollision(t *testing.T) {
	countries, _ := fixture()
	list := append(slices.Clone(countries[zones.V4]), c("_small.africa", "africa", 0.1))
	if _, err := Merge(list, zones.V4, chooseFixture(t)); err == nil || !strings.Contains(err.Error(), "_small.africa") {
		t.Errorf("err = %v, want one naming _small.africa", err)
	}
}

func TestMergeUnknownMember(t *testing.T) {
	countries, _ := fixture()
	list := slices.DeleteFunc(slices.Clone(countries[zones.V4]), func(x zones.Country) bool { return x.Name == "sn" })
	if _, err := Merge(list, zones.V4, chooseFixture(t)); err == nil || !strings.Contains(err.Error(), "sn") {
		t.Errorf("err = %v, want one naming sn", err)
	}
}

func TestAliases(t *testing.T) {
	want := map[string]string{
		"cv": "_small.africa",
		"km": "_small.africa",
		"sn": "_small.africa",
		"mt": "_small.europe",
	}
	if got := Aliases(chooseFixture(t)); !reflect.DeepEqual(got, want) {
		t.Errorf("Aliases = %v, want %v", got, want)
	}
}

func TestByName(t *testing.T) {
	got := ByName(chooseFixture(t))
	if len(got) != 2 || got["_small.europe"].Continent != "europe" {
		t.Errorf("ByName = %+v", got)
	}
}
