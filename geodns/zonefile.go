// Package geodns renders allocation results as a GeoDNS zone file.
package geodns

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"

	gdzones "github.com/abh/geodns/v3/zones"

	"go.ntppool.org/zonemanager/zones"
)

const (
	// countryWeightTotal is the total weight of a country label, per
	// record type.
	countryWeightTotal = 1_000_000_000

	// limitTolerance is how far the integer weights may exceed a limit.
	limitTolerance = 1e-6

	maxHosts  = 4
	targeting = "country continent @"

	globalLabel = "time"
	aliasLabel  = "time.gb"
	aliasTarget = "time.uk"
)

// Options configures Build.
type Options struct {
	Origin string
	Serial int64
	TTL    int
	NS     []string
	// Static holds records beyond the generated ones: label, then record
	// type, then the JSON GeoDNS expects for that type.
	Static map[string]map[string]json.RawMessage
	// ServerLimit and AccountLimit are the shares of a country label that
	// one server or account may supply, checked on the integer weights.
	ServerLimit, AccountLimit float64
}

// record is one address in a label.
type record struct {
	addr    netip.Addr
	id      int64
	account string
	weight  float64
}

// Build renders the results (one per IP version) as GeoDNS zone JSON.
func Build(results []zones.Result, opt Options) ([]byte, error) {
	if err := opt.validate(); err != nil {
		return nil, err
	}

	byVersion := make(map[zones.IPVersion]zones.Result, len(results))
	for _, r := range results {
		if _, ok := recordType(r.IPVersion); !ok {
			return nil, fmt.Errorf("unknown IP version %q", r.IPVersion)
		}
		if _, dup := byVersion[r.IPVersion]; dup {
			return nil, fmt.Errorf("two results for IP version %q", r.IPVersion)
		}
		byVersion[r.IPVersion] = r
	}
	versions := slices.Sorted(maps.Keys(byVersion))

	labels := make(labelSet)
	add := labels.add

	ns := make(map[string]any, len(opt.NS))
	for _, n := range opt.NS {
		if n == "" {
			return nil, errors.New("empty name server name")
		}
		if !strings.HasSuffix(n, ".") {
			n += "."
		}
		ns[n] = nil
	}
	nullMX := []any{map[string]any{"mx": ".", "preference": 0}}
	if err := add("", "ns", ns); err != nil {
		return nil, err
	}
	if err := add("", "mx", nullMX); err != nil {
		return nil, err
	}
	if err := add(globalLabel, "mx", nullMX); err != nil {
		return nil, err
	}

	for _, v := range versions {
		r := byVersion[v]
		rtype, _ := recordType(v)

		if recs, err := records(v, r.Global); err != nil {
			return nil, fmt.Errorf("global label: %w", err)
		} else if len(recs) > 0 {
			if err := add(globalLabel, rtype, rawWeights(recs)); err != nil {
				return nil, err
			}
		}

		for _, c := range slices.Sorted(maps.Keys(r.Continents)) {
			label := globalLabel + "." + c
			recs, err := records(v, r.Continents[c])
			if err != nil {
				return nil, fmt.Errorf("label %s: %w", label, err)
			}
			if len(recs) == 0 {
				continue
			}
			if err := add(label, rtype, rawWeights(recs)); err != nil {
				return nil, err
			}
		}

		for _, z := range r.Countries {
			label := globalLabel + "." + z.Name
			recs, err := records(v, z.Members)
			if err != nil {
				return nil, fmt.Errorf("label %s: %w", label, err)
			}
			if len(recs) == 0 {
				continue
			}
			scaled, err := scaleCountry(recs, opt)
			if err != nil {
				return nil, fmt.Errorf("label %s (%s): %w", label, rtype, err)
			}
			if err := add(label, rtype, scaled); err != nil {
				return nil, err
			}
		}
	}

	if _, ok := labels[aliasTarget]; ok {
		if _, taken := labels[aliasLabel]; taken {
			return nil, fmt.Errorf("label %q is both generated and the alias of %q", aliasLabel, aliasTarget)
		}
		labels[aliasLabel] = map[string]any{"alias": aliasTarget}
	}

	if err := mergeStatic(labels, opt.Static); err != nil {
		return nil, err
	}

	doc := map[string]any{
		"serial":    opt.Serial,
		"ttl":       opt.TTL,
		"max_hosts": maxHosts,
		"targeting": targeting,
		"data":      labels,
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return nil, fmt.Errorf("encoding zone file: %w", err)
	}
	return buf.Bytes(), nil
}

// labelSet maps a label to its record types and records.
type labelSet map[string]map[string]any

// add sets the label's records of one type; a type can be set only once.
func (l labelSet) add(label, rtype string, value any) error {
	if l[label] == nil {
		l[label] = make(map[string]any)
	}
	if _, dup := l[label][rtype]; dup {
		return fmt.Errorf("label %q has two sets of %s records", label, rtype)
	}
	l[label][rtype] = value
	return nil
}

// CheckOrigin reports an error if origin is empty or can't be used as the
// zone file's name (<origin>.json in the output directory).
func CheckOrigin(origin string) error {
	if origin == "" || origin != filepath.Base(origin) || strings.HasPrefix(origin, ".") {
		return fmt.Errorf("origin %q can't be a file name", origin)
	}
	return nil
}

func (o Options) validate() error {
	if err := CheckOrigin(o.Origin); err != nil {
		return err
	}
	switch {
	case len(o.NS) == 0:
		return errors.New("no name servers")
	case o.TTL < 1:
		return fmt.Errorf("ttl %d is below 1", o.TTL)
	case o.Serial < 1:
		return fmt.Errorf("serial %d is below 1", o.Serial)
	case !(o.ServerLimit > 0 && o.ServerLimit <= 1):
		return fmt.Errorf("server limit %v is outside (0, 1]", o.ServerLimit)
	case !(o.AccountLimit > 0 && o.AccountLimit <= 1):
		return fmt.Errorf("account limit %v is outside (0, 1]", o.AccountLimit)
	}
	return nil
}

func recordType(v zones.IPVersion) (string, bool) {
	switch v {
	case zones.V4:
		return "a", true
	case zones.V6:
		return "aaaa", true
	}
	return "", false
}

// records parses the members' addresses for one IP version and sorts them
// by address. An address that isn't of that version is an error.
func records(v zones.IPVersion, members []zones.Member) ([]record, error) {
	recs := make([]record, 0, len(members))
	for _, m := range members {
		addr, err := netip.ParseAddr(m.IP)
		if err != nil {
			return nil, fmt.Errorf("server %d: %w", m.ServerID, err)
		}
		if !v.Matches(addr) {
			return nil, fmt.Errorf("server %d: address %q is not a %s address", m.ServerID, m.IP, v)
		}
		if math.IsNaN(m.Weight) || math.IsInf(m.Weight, 0) || m.Weight <= 0 {
			return nil, fmt.Errorf("server %d: weight %v is not positive", m.ServerID, m.Weight)
		}
		recs = append(recs, record{addr: addr, id: m.ServerID, account: m.Account, weight: m.Weight})
	}
	slices.SortFunc(recs, func(a, b record) int {
		if c := a.addr.Compare(b.addr); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})
	for i := 1; i < len(recs); i++ {
		if recs[i].addr == recs[i-1].addr {
			return nil, fmt.Errorf("address %s appears twice (servers %d and %d)", recs[i].addr, recs[i-1].id, recs[i].id)
		}
	}
	return recs, nil
}

// rawWeights is the label's records with the weights unscaled, as the
// continent and global labels use them.
func rawWeights(recs []record) []any {
	out := make([]any, len(recs))
	for i, r := range recs {
		out[i] = []any{r.addr.String(), int64(math.Round(r.weight))}
	}
	return out
}

// scaleCountry scales the weights to a total of countryWeightTotal,
// rounded half up with a minimum of 1, and checks the limits on the
// integers.
func scaleCountry(recs []record, opt Options) ([]any, error) {
	var total float64
	for _, r := range recs {
		total += r.weight
	}
	weights := make([]int64, len(recs))
	scaled := make([]zones.Member, len(recs))
	for i, r := range recs {
		weights[i] = max(int64(math.Floor(r.weight/total*countryWeightTotal+0.5)), 1)
		scaled[i] = zones.Member{ServerID: r.id, Account: r.account, Weight: float64(weights[i])}
	}
	if err := zones.CheckLimits(scaled, opt.ServerLimit, opt.AccountLimit, limitTolerance); err != nil {
		return nil, err
	}
	out := make([]any, len(recs))
	for i, r := range recs {
		out[i] = []any{r.addr.String(), weights[i]}
	}
	return out, nil
}

// reserved lists the record types static records can't set on a label:
// the ones the builder generates there, and addresses at the apex.
func reserved(label string) []string {
	switch {
	case label == "":
		return []string{"ns", "mx", "a", "aaaa"}
	case label == globalLabel:
		return []string{"a", "aaaa", "mx"}
	case strings.HasPrefix(label, globalLabel+"."):
		return []string{"a", "aaaa", "alias"}
	}
	return nil
}

// mergeStatic adds the static records to labels. Labels and record types
// are lowercased first: GeoDNS lowercases labels as it reads them, and a
// second spelling of a label would replace the first, generated records
// and all.
func mergeStatic(labels labelSet, static map[string]map[string]json.RawMessage) error {
	for _, name := range slices.Sorted(maps.Keys(static)) {
		label := strings.ToLower(name)
		types := static[name]
		for _, t := range slices.Sorted(maps.Keys(types)) {
			lt := strings.ToLower(t)
			if slices.Contains(reserved(label), lt) || labels.add(label, lt, types[t]) != nil {
				return fmt.Errorf("static %s records for label %q conflict with generated or other static records", t, name)
			}
		}
	}
	return nil
}

// WriteFile writes data to dir/<origin>.json by way of a dot-file in the
// same directory (GeoDNS skips dot-files), so a reader never sees a
// partial file. Each call uses its own temporary file, so overlapping
// builds can't write into each other's file. It returns the path.
func WriteFile(dir, origin string, data []byte) (string, error) {
	if err := CheckOrigin(origin); err != nil {
		return "", err
	}
	final := filepath.Join(dir, origin+".json")

	f, err := os.CreateTemp(dir, "."+origin+".json-*")
	if err != nil {
		return "", fmt.Errorf("creating a temporary file for %s: %w", final, err)
	}
	tmp := f.Name()
	// CreateTemp makes the file 0600; GeoDNS may run as another user.
	err = f.Chmod(0o644)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = checkReadable(origin, tmp)
	}
	if err == nil {
		err = os.Rename(tmp, final)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("writing %s: %w", final, err)
	}
	return final, nil
}

// checkReadable reads the zone file at path with GeoDNS's own reader, so a
// file GeoDNS would refuse never replaces the one it serves.
func checkReadable(origin, path string) error {
	zone := gdzones.NewZone(origin)
	defer zone.Close()
	if err := zone.ReadZoneFile(path); err != nil {
		return fmt.Errorf("GeoDNS can't read the zone file: %w", err)
	}
	return nil
}
