package geodns

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gdzones "github.com/abh/geodns/v3/zones"
	"github.com/miekg/dns"

	"go.ntppool.org/zonemanager/zones"
)

var update = flag.Bool("update", false, "rewrite the golden file")

const goldenPath = "testdata/example.org.json"

func testOptions() Options {
	return Options{
		Origin:       "example.org",
		Serial:       1796774400,
		TTL:          120,
		NS:           []string{"ns1.example.org", "ns2.example.org."},
		ServerLimit:  0.5,
		AccountLimit: 0.5,
	}
}

func member(id int64, ip, account string, weight float64) zones.Member {
	return zones.Member{ServerID: id, IP: ip, Account: account, Weight: weight}
}

// sampleResults has v4 and v6 results: uk and de with IPv4, uk with IPv6,
// europe and the global label with both, and fr with no members.
func sampleResults() []zones.Result {
	v4 := zones.Result{
		IPVersion: zones.V4,
		Countries: []zones.ZoneResult{
			{Name: "de", Continent: "europe", Members: []zones.Member{
				member(5, "198.51.100.5", "a3", 30),
				member(4, "198.51.100.4", "a2", 30),
				member(6, "198.51.100.6", "a4", 40),
			}},
			{Name: "fr", Continent: "europe"},
			{Name: "uk", Continent: "europe", Members: []zones.Member{
				member(3, "192.0.2.30", "a2", 10),
				member(1, "192.0.2.10", "a1", 20),
				member(2, "192.0.2.20", "a1", 25.5),
				member(7, "192.0.2.9", "a3", 44.5),
			}},
		},
		Continents: map[string][]zones.Member{
			"europe": {member(1, "192.0.2.10", "a1", 100), member(4, "198.51.100.4", "a2", 200)},
			"asia":   {member(8, "203.0.113.8", "a5", 50)},
		},
		Global: []zones.Member{
			member(1, "192.0.2.10", "a1", 100),
			member(4, "198.51.100.4", "a2", 200),
			member(8, "203.0.113.8", "a5", 50),
		},
	}
	v6 := zones.Result{
		IPVersion: zones.V6,
		Countries: []zones.ZoneResult{
			{Name: "uk", Continent: "europe", Members: []zones.Member{
				member(2, "2001:db8::2", "a1", 10),
				member(1, "2001:db8::1", "a1", 10),
				member(3, "2001:db8:0:1::3", "a2", 20),
			}},
		},
		Continents: map[string][]zones.Member{
			"europe": {member(1, "2001:db8::1", "a1", 100), member(3, "2001:db8:0:1::3", "a2", 300)},
		},
		Global: []zones.Member{member(1, "2001:db8::1", "a1", 100)},
	}
	return []zones.Result{v4, v6}
}

type zoneFile struct {
	Serial    int64                                 `json:"serial"`
	TTL       int                                   `json:"ttl"`
	MaxHosts  int                                   `json:"max_hosts"`
	Targeting string                                `json:"targeting"`
	Data      map[string]map[string]json.RawMessage `json:"data"`
}

func parse(t *testing.T, b []byte) zoneFile {
	t.Helper()
	var z zoneFile
	if err := json.Unmarshal(b, &z); err != nil {
		t.Fatalf("decoding output: %v", err)
	}
	return z
}

func addrs(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var recs [][]any
	if err := json.Unmarshal(raw, &recs); err != nil {
		t.Fatalf("decoding records: %v", err)
	}
	var out []string
	for _, r := range recs {
		out = append(out, r[0].(string))
	}
	return out
}

func weights(t *testing.T, raw json.RawMessage) []int64 {
	t.Helper()
	var recs [][]any
	if err := json.Unmarshal(raw, &recs); err != nil {
		t.Fatalf("decoding records: %v", err)
	}
	var out []int64
	for _, r := range recs {
		out = append(out, int64(r[1].(float64)))
	}
	return out
}

func TestBuildGolden(t *testing.T) {
	got, err := Build(sampleResults(), testOptions())
	if err != nil {
		t.Fatal(err)
	}
	if *update {
		if err := os.WriteFile(goldenPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("output differs from %s (run with -update to rewrite):\n%s", goldenPath, got)
	}

	z := parse(t, got)
	if z.Serial != 1796774400 || z.TTL != 120 || z.MaxHosts != 4 || z.Targeting != "country continent @" {
		t.Errorf("header = %+v", z)
	}
	// Global labels use the raw netspeed.
	if w := weights(t, z.Data["time"]["a"]); len(w) != 3 || w[0] != 100 || w[1] != 200 || w[2] != 50 {
		t.Errorf("time a weights = %v, want raw netspeed 100 200 50 in address order", w)
	}
	if w := weights(t, z.Data["time.europe"]["aaaa"]); len(w) != 2 || w[0] != 100 || w[1] != 300 {
		t.Errorf("time.europe aaaa weights = %v", w)
	}
	// Country labels total 1e9 per record type.
	for _, rt := range []string{"a", "aaaa"} {
		var sum int64
		for _, w := range weights(t, z.Data["time.uk"][rt]) {
			sum += w
		}
		if sum < 999_999_998 || sum > 1_000_000_002 {
			t.Errorf("time.uk %s weights total %d, want about 1e9", rt, sum)
		}
	}
	if got := string(z.Data["time.gb"]["alias"]); got != `"time.uk"` {
		t.Errorf("time.gb alias = %s", got)
	}
}

// TestBuildSeparatesIPVersions reads the generated file back and checks
// that every address is under the record type of its own family.
func TestBuildSeparatesIPVersions(t *testing.T) {
	out, err := Build(sampleResults(), testOptions())
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	var seenA, seenAAAA int
	for label, types := range z.Data {
		for rt, raw := range types {
			switch rt {
			case "a":
				for _, a := range addrs(t, raw) {
					seenA++
					if addr := netip.MustParseAddr(a); !addr.Is4() {
						t.Errorf("%s: %s under a is not IPv4", label, a)
					}
				}
			case "aaaa":
				for _, a := range addrs(t, raw) {
					seenAAAA++
					if addr := netip.MustParseAddr(a); !addr.Is6() || addr.Is4In6() {
						t.Errorf("%s: %s under aaaa is not IPv6", label, a)
					}
				}
			}
		}
	}
	if seenA == 0 || seenAAAA == 0 {
		t.Errorf("saw %d a and %d aaaa records, want some of each", seenA, seenAAAA)
	}
}

func TestBuildRejectsWrongIPVersion(t *testing.T) {
	for name, tc := range map[string]struct {
		version zones.IPVersion
		ip      string
	}{
		"v6 text in v4":   {zones.V4, "2001:db8::1"},
		"v4 text in v6":   {zones.V6, "192.0.2.1"},
		"v4-mapped in v6": {zones.V6, "::ffff:192.0.2.1"},
		"not an address":  {zones.V4, "192.0.2.300"},
	} {
		t.Run(name, func(t *testing.T) {
			r := zones.Result{IPVersion: tc.version, Global: []zones.Member{member(1, tc.ip, "a1", 10)}}
			if _, err := Build([]zones.Result{r}, testOptions()); err == nil {
				t.Error("Build succeeded, want an error")
			}
		})
	}
}

func TestBuildLoadsInGeoDNS(t *testing.T) {
	dir := t.TempDir()
	out, err := Build(sampleResults(), testOptions())
	if err != nil {
		t.Fatal(err)
	}
	path, err := WriteFile(dir, "example.org", out)
	if err != nil {
		t.Fatal(err)
	}
	zone := gdzones.NewZone("example.org")
	if err := zone.ReadZoneFile(path); err != nil {
		t.Fatal(err)
	}

	first := func(label string, targets []string, qts ...uint16) (string, uint16) {
		t.Helper()
		m := zone.FindLabels(label, targets, qts)
		if len(m) == 0 {
			t.Fatalf("FindLabels(%q, %v, %v) matched nothing", label, targets, qts)
		}
		return m[0].Label.Label, m[0].Type
	}

	if l, ty := first("time", []string{"de", "europe", "@"}, dns.TypeA); l != "time.de" || ty != dns.TypeA {
		t.Errorf("A from de: label %q type %d, want time.de A", l, ty)
	}
	if l, ty := first("time", []string{"de", "europe", "@"}, dns.TypeAAAA); l != "time.europe" || ty != dns.TypeAAAA {
		t.Errorf("AAAA from de: label %q type %d, want time.europe AAAA", l, ty)
	}
	if l, ty := first("time", []string{"xx", "asia", "@"}, dns.TypeA); l != "time.asia" || ty != dns.TypeA {
		t.Errorf("A from xx in asia: label %q type %d, want time.asia A", l, ty)
	}
	if l, ty := first("time", []string{"xx", "oceania", "@"}, dns.TypeA); l != "time" || ty != dns.TypeA {
		t.Errorf("A from xx in oceania: label %q type %d, want time A", l, ty)
	}
	// GeoDNS targets Great Britain as gb; the zone calls it uk.
	if l, ty := first("time", []string{"gb", "europe", "@"}, dns.TypeMF, dns.TypeA); l != "time.uk" || ty != dns.TypeA {
		t.Errorf("A from gb: label %q type %d, want time.uk A", l, ty)
	}
	if l, ty := first("", []string{"@"}, dns.TypeNS); l != "" || ty != dns.TypeNS {
		t.Errorf("apex NS: label %q type %d", l, ty)
	}
	if apex := zone.Labels[""]; apex == nil || len(apex.Records[dns.TypeA]) != 0 || len(apex.Records[dns.TypeAAAA]) != 0 {
		t.Errorf("apex has address records: %+v", apex)
	}
	if n := len(zone.Labels["time.uk"].Records[dns.TypeA]); n != 4 {
		t.Errorf("time.uk has %d A records, want 4", n)
	}
}

func TestBuildLeavesOutEmptyZones(t *testing.T) {
	out, err := Build(sampleResults(), testOptions())
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	if _, ok := z.Data["time.fr"]; ok {
		t.Error("time.fr has a label though it has no members")
	}
	if _, ok := z.Data["time.de"]["aaaa"]; ok {
		t.Error("time.de has aaaa records though it has no IPv6 members")
	}
	if _, ok := z.Data["time.de"]["a"]; !ok {
		t.Error("time.de has no a records")
	}
}

func TestBuildRoundingKeepsLimits(t *testing.T) {
	opt := testOptions()
	opt.ServerLimit = 0.15
	opt.AccountLimit = 0.20

	var ms []zones.Member
	id := int64(0)
	add := func(account string, ws ...float64) {
		for _, w := range ws {
			id++
			ms = append(ms, member(id, netip.AddrFrom4([4]byte{192, 0, 2, byte(id)}).String(), account, w))
		}
	}
	// Five accounts at exactly 20% of 30.
	add("a1", 1, 1, 1, 1, 1, 1)
	add("a2", 3, 3)
	add("a3", 1.1, 2.2, 2.7)
	add("a4", 0.5, 1.5, 1.7, 2.3)
	add("a5", 0.3, 0.5, 0.7, 0.9, 1.1, 1.3, 1.2)
	r := zones.Result{IPVersion: zones.V4, Countries: []zones.ZoneResult{{Name: "de", Continent: "europe", Members: ms}}}

	out, err := Build([]zones.Result{r}, opt)
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	var recs [][]any
	if err := json.Unmarshal(z.Data["time.de"]["a"], &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != len(ms) {
		t.Fatalf("%d records, want %d", len(recs), len(ms))
	}
	accountOf := make(map[string]string)
	for _, m := range ms {
		accountOf[m.IP] = m.Account
	}
	var total float64
	perAccount := make(map[string]float64)
	for _, rec := range recs {
		w := rec[1].(float64)
		total += w
		perAccount[accountOf[rec[0].(string)]] += w
	}
	for a, w := range perAccount {
		if w/total > 0.2+1e-6 {
			t.Errorf("account %s has %.9f of the label", a, w/total)
		}
	}
}

func TestBuildRejectsLimitBreak(t *testing.T) {
	opt := testOptions()
	opt.ServerLimit = 0.15
	opt.AccountLimit = 0.20

	// Eight servers on eight accounts, one of them above 15%.
	var ms []zones.Member
	for i := int64(1); i <= 8; i++ {
		w := 10.0
		if i == 1 {
			w = 20
		}
		ms = append(ms, member(i, netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}).String(), string(rune('a'+i)), w))
	}
	if _, err := Build([]zones.Result{{IPVersion: zones.V4, Countries: []zones.ZoneResult{{Name: "de", Members: ms}}}}, opt); err == nil || !strings.Contains(err.Error(), "server") {
		t.Errorf("server limit: err = %v", err)
	}

	// Ten equal servers, three on one account (30%).
	ms = nil
	for i := int64(1); i <= 10; i++ {
		acct := string(rune('a' + i))
		if i <= 3 {
			acct = "shared"
		}
		ms = append(ms, member(i, netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}).String(), acct, 10))
	}
	if _, err := Build([]zones.Result{{IPVersion: zones.V4, Countries: []zones.ZoneResult{{Name: "de", Members: ms}}}}, opt); err == nil || !strings.Contains(err.Error(), "account") {
		t.Errorf("account limit: err = %v", err)
	}
}

func TestBuildMinimumWeightIsOne(t *testing.T) {
	ms := []zones.Member{
		member(1, "192.0.2.1", "a1", 1e12),
		member(2, "192.0.2.2", "a2", 1e12),
		member(3, "192.0.2.3", "a3", 1e-3),
	}
	out, err := Build([]zones.Result{{IPVersion: zones.V4, Countries: []zones.ZoneResult{{Name: "de", Members: ms}}}}, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	w := weights(t, parse(t, out).Data["time.de"]["a"])
	if len(w) != 3 || w[2] != 1 {
		t.Errorf("weights = %v, want the tiny weight to be 1", w)
	}
}

func TestBuildNoGBAliasWithoutUK(t *testing.T) {
	r := sampleResults()
	r[0].Countries = r[0].Countries[:1] // de only
	r[1].Countries = nil
	out, err := Build(r, testOptions())
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	if _, ok := z.Data["time.gb"]; ok {
		t.Error("time.gb exists without time.uk")
	}
	if _, ok := z.Data["time.uk"]; ok {
		t.Error("time.uk exists")
	}
}

func TestBuildStaticMerge(t *testing.T) {
	opt := testOptions()
	opt.Static = map[string]map[string]json.RawMessage{
		"":    {"txt": json.RawMessage(`"v=spf1 -all"`)},
		"_dv": {"txt": json.RawMessage(`"verify-me"`)},
	}
	out, err := Build(sampleResults(), opt)
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	if got := string(z.Data[""]["txt"]); got != `"v=spf1 -all"` {
		t.Errorf("apex txt = %s", got)
	}
	if _, ok := z.Data[""]["ns"]; !ok {
		t.Error("apex lost its ns records")
	}
	if got := string(z.Data["_dv"]["txt"]); got != `"verify-me"` {
		t.Errorf("_dv txt = %s", got)
	}

	for name, static := range map[string]map[string]map[string]json.RawMessage{
		"time a":        {"time": {"a": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"time.de a":     {"time.de": {"a": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"time.zz a":     {"time.zz": {"a": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"apex ns":       {"": {"ns": json.RawMessage(`{"ns3.example.org.": null}`)}},
		"time mx":       {"time": {"mx": json.RawMessage(`[]`)}},
		"time.gb alias": {"time.gb": {"alias": json.RawMessage(`"time.de"`)}},
		"apex a":        {"": {"a": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"apex aaaa":     {"": {"aaaa": json.RawMessage(`[["2001:db8::99", 1]]`)}},
		"TIME a":        {"TIME": {"a": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"Time.DE A":     {"Time.DE": {"A": json.RawMessage(`[["192.0.2.99", 1]]`)}},
		"two cases":     {"_dv": {"txt": json.RawMessage(`"x"`)}, "_DV": {"txt": json.RawMessage(`"y"`)}},
	} {
		t.Run(name, func(t *testing.T) {
			opt := testOptions()
			opt.Static = static
			if _, err := Build(sampleResults(), opt); err == nil {
				t.Error("Build succeeded, want an error")
			}
		})
	}
}

// GeoDNS lowercases labels as it reads them, and a second spelling of a
// label replaces the first. Static labels are lowercased before merging,
// so "TIME" lands in the generated "time" label instead of replacing it.
func TestBuildStaticLabelCase(t *testing.T) {
	opt := testOptions()
	opt.Static = map[string]map[string]json.RawMessage{
		"TIME": {"TXT": json.RawMessage(`"test"`)},
	}
	out, err := Build(sampleResults(), opt)
	if err != nil {
		t.Fatal(err)
	}
	z := parse(t, out)
	if _, ok := z.Data["TIME"]; ok {
		t.Error("zone file has a TIME label next to time")
	}
	if got := string(z.Data["time"]["txt"]); got != `"test"` {
		t.Errorf("time txt = %s", got)
	}
	if _, ok := z.Data["time"]["a"]; !ok {
		t.Error("time lost its a records")
	}
}

func TestBuildOptionErrors(t *testing.T) {
	for name, mod := range map[string]func(*Options){
		"no origin":       func(o *Options) { o.Origin = "" },
		"no name server":  func(o *Options) { o.NS = nil },
		"zero ttl":        func(o *Options) { o.TTL = 0 },
		"zero serial":     func(o *Options) { o.Serial = 0 },
		"server limit 0":  func(o *Options) { o.ServerLimit = 0 },
		"account limit 2": func(o *Options) { o.AccountLimit = 2 },
	} {
		t.Run(name, func(t *testing.T) {
			opt := testOptions()
			mod(&opt)
			if _, err := Build(sampleResults(), opt); err == nil {
				t.Error("Build succeeded, want an error")
			}
		})
	}
	if _, err := Build(append(sampleResults(), sampleResults()[0]), testOptions()); err == nil {
		t.Error("two results for one IP version: Build succeeded, want an error")
	}
}

// zoneData returns a minimal zone file GeoDNS reads, with the given serial.
func zoneData(serial int) []byte {
	return []byte(fmt.Sprintf(`{"serial": %d, "ttl": 120, "max_hosts": 4, "data": {"": {"ns": {"ns1.example.org.": null}}}}`, serial))
}

func TestWriteFile(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteFile(dir, "example.org", zoneData(1))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(dir, "example.org.json"); path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if _, err := WriteFile(dir, "example.org", zoneData(2)); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(zoneData(2)) {
		t.Errorf("file = %q, %v", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "example.org.json" {
		t.Errorf("directory has %v, want only example.org.json", entries)
	}
	if _, err := WriteFile(dir, "../escape", zoneData(3)); err == nil {
		t.Error("origin with a path separator: want an error")
	}
	if _, err := WriteFile(filepath.Join(dir, "missing"), "example.org", zoneData(3)); err == nil {
		t.Error("missing directory: want an error")
	}
}

// Two builds that overlap must not share a temporary file: one would
// truncate and rename the file the other is still writing.
func TestWriteFileOwnTempFile(t *testing.T) {
	dir := t.TempDir()
	// A temporary file another build is in the middle of writing, under
	// the name an earlier version used.
	other := filepath.Join(dir, ".example.org.json.tmp")
	if err := os.WriteFile(other, []byte("other build"), 0o644); err != nil {
		t.Fatal(err)
	}
	path, err := WriteFile(dir, "example.org", zoneData(1))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(other); err != nil || string(b) != "other build" {
		t.Errorf("the other build's temporary file = %q, %v; want it untouched", b, err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(zoneData(1)) {
		t.Errorf("zone file = %q, %v", b, err)
	}
	// GeoDNS may run as another user, so the file must be world-readable.
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := fi.Mode().Perm(); mode&0o044 != 0o044 {
		t.Errorf("zone file mode %v, want readable by group and others", mode)
	}
}

// A file GeoDNS can't read must not replace the one it serves: WriteFile
// reads the temporary file with GeoDNS's reader before the rename.
func TestWriteFileRejectsUnreadableZone(t *testing.T) {
	opt := testOptions()
	opt.Static = map[string]map[string]json.RawMessage{
		"verify": {"txt": json.RawMessage(`42`)},
	}
	bad, err := Build(sampleResults(), opt)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	dir := t.TempDir()
	path, err := WriteFile(dir, "example.org", zoneData(1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := WriteFile(dir, "example.org", bad); err == nil {
		t.Fatal("WriteFile accepted a zone GeoDNS can't read")
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != string(zoneData(1)) {
		t.Errorf("zone file = %q, %v; want the earlier file", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %v, want only example.org.json", entries)
	}
	if _, err := WriteFile(dir, "example.org", []byte("not json")); err == nil {
		t.Error("WriteFile accepted a file that isn't JSON")
	}
}
