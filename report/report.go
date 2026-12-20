// Package report prints the allocation for zonemanager analyze.
package report

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"go.ntppool.org/zonemanager/demand"
	"go.ntppool.org/zonemanager/smallzones"
	"go.ntppool.org/zonemanager/zones"
)

// Report is everything analyze shows about one run.
type Report struct {
	Time time.Time
	Slot int64

	Demand                 demand.Source
	DemandStart, DemandEnd time.Time // zero when the demand data has no dates

	Results []zones.Result

	// Unmatched is demand for codes with no DNS zone (such as "xk"),
	// and Unknown the share not attributed to any listed country.
	Unmatched map[zones.IPVersion]map[string]float64
	Unknown   map[zones.IPVersion]float64

	// SharedDemand is the threshold for shared zones; 0 means they are
	// off. Shared holds the zones and their member countries.
	SharedDemand float64
	Shared       []smallzones.Zone
}

// JSON writes the whole report, including every zone's members.
func JSON(w io.Writer, r Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(r); err != nil {
		return fmt.Errorf("writing report: %w", err)
	}
	return nil
}

// Text writes the report for people.
func Text(w io.Writer, r Report) error {
	var b bytes.Buffer
	writeHeader(&b, r)
	for _, res := range r.Results {
		writeVersion(&b, r, res)
	}
	if _, err := w.Write(b.Bytes()); err != nil {
		return fmt.Errorf("writing report: %w", err)
	}
	return nil
}

func versionName(v zones.IPVersion) string {
	switch v {
	case zones.V4:
		return "IPv4"
	case zones.V6:
		return "IPv6"
	}
	return string(v)
}

func percent(share float64) string {
	return fmt.Sprintf("%.2f%%", share*100)
}

func writeHeader(b *bytes.Buffer, r Report) {
	fmt.Fprintf(b, "Time: %s\n", r.Time.UTC().Format(time.RFC3339))
	fmt.Fprintf(b, "Slot: %d\n", r.Slot)
	fmt.Fprintf(b, "ASN limit: not applied (no ASN data yet)\n")

	fmt.Fprintf(b, "Demand: %s", r.Demand.Origin)
	if r.Demand.Origin == demand.OriginSnapshot {
		fmt.Fprintf(b, " (data-api not used: %s; %s)", r.Demand.Reason, snapshotAge(r))
	}
	if r.DemandStart.IsZero() && r.DemandEnd.IsZero() {
		b.WriteString(", dates unknown")
	} else {
		fmt.Fprintf(b, ", covering %s to %s", r.DemandStart.Format(time.DateOnly), r.DemandEnd.Format(time.DateOnly))
	}
	b.WriteString("\n")

	if r.SharedDemand == 0 {
		b.WriteString("Shared zones: off\n")
		return
	}
	members := 0
	for _, z := range r.Shared {
		members += len(z.Members)
	}
	fmt.Fprintf(b, "Shared zones: demand below %s, %s in %s\n",
		percent(r.SharedDemand), plural(members, "country", "countries"), plural(len(r.Shared), "zone", "zones"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func snapshotAge(r Report) string {
	fetched := r.Demand.FetchedAt
	if fetched.IsZero() {
		return "snapshot age unknown"
	}
	age := r.Time.Sub(fetched)
	if age < 0 {
		return fmt.Sprintf("snapshot fetched %s, after the report time", fetched.UTC().Format(time.RFC3339))
	}
	return "snapshot age " + formatAge(age)
}

func formatAge(d time.Duration) string {
	d = d.Round(time.Minute)
	days := int(d / (24 * time.Hour))
	hours := int(d % (24 * time.Hour) / time.Hour)
	minutes := int(d % time.Hour / time.Minute)
	switch {
	case days > 0:
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	return fmt.Sprintf("%dm", minutes)
}

func loadFactor(z zones.ZoneResult) string {
	t := z.Total()
	if t <= 0 {
		return "inf"
	}
	return fmt.Sprintf("%.1f", z.Target/t)
}

func writeVersion(b *bytes.Buffer, r Report, res zones.Result) {
	name := versionName(res.IPVersion)
	fmt.Fprintf(b, "\n%s: capacity %.1f, servers %d, residual %.1f\n", name, displayWeight(res.Capacity), res.Servers, displayWeight(res.Residual))

	countries := slices.Clone(res.Countries)
	slices.SortFunc(countries, func(a, c zones.ZoneResult) int {
		if d := cmp.Compare(c.Demand, a.Demand); d != 0 {
			return d
		}
		return cmp.Compare(a.Name, c.Name)
	})

	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "zone\tdemand\ttarget\tnative\timported\tlent\tidle\tmembers\tmin\tload\tstatus")
	zoned := make(map[string]bool, len(countries))
	for _, z := range countries {
		zoned[z.Name] = true
		status := "ok"
		if !z.Satisfied {
			status = "short"
		}
		s := res.Supply[z.Name]
		fmt.Fprintf(tw, "%s\t%s\t%.1f\t%.1f\t%.1f\t%.1f\t%.1f\t%d\t%d\t%s\t%s\n",
			z.Name, percent(z.Demand), displayWeight(z.Target), displayWeight(z.Native), displayWeight(z.Imported), displayWeight(s.Lent), displayWeight(s.Idle),
			len(z.Members), z.MinServers, loadFactor(z), status)
	}
	// Countries with servers but no demand only lend or sit idle.
	var supplyOnly []string
	for c := range res.Supply {
		if !zoned[c] {
			supplyOnly = append(supplyOnly, c)
		}
	}
	slices.SortFunc(supplyOnly, func(a, c string) int {
		sa, sc := res.Supply[a], res.Supply[c]
		if d := cmp.Compare(sc.Lent+sc.Idle, sa.Lent+sa.Idle); d != 0 {
			return d
		}
		return cmp.Compare(a, c)
	})
	for _, c := range supplyOnly {
		s := res.Supply[c]
		label := c
		if label == "" {
			label = "(none)"
		}
		fmt.Fprintf(tw, "%s\t%s\t-\t-\t-\t%.1f\t%.1f\t-\t-\t-\t-\n", label, percent(0), displayWeight(s.Lent), displayWeight(s.Idle))
	}
	_ = tw.Flush()
	writeImports(b, name, res)

	fmt.Fprintf(b, "\nImported servers (%s)\n", name)
	found := false
	for _, z := range countries {
		var imported []zones.Member
		for _, m := range z.Members {
			if m.Imported {
				imported = append(imported, m)
			}
		}
		if len(imported) == 0 {
			continue
		}
		found = true
		fmt.Fprintf(b, "  %s:\n", z.Name)
		for _, m := range imported {
			fmt.Fprintf(b, "    server %d  %s  account %s  weight %.1f\n", m.ServerID, m.IP, m.Account, displayWeight(m.Weight))
		}
	}
	if !found {
		b.WriteString("  none\n")
	}

	fmt.Fprintf(b, "\nShort zones (%s)\n", name)
	found = false
	for _, z := range countries {
		if z.Satisfied {
			continue
		}
		found = true
		fmt.Fprintf(b, "  %s: capacity %.1f of target %.1f (%s), %d of %d servers\n",
			z.Name, displayWeight(z.Total()), displayWeight(z.Target), shareOfTarget(z), len(z.Members), z.MinServers)
	}
	if !found {
		b.WriteString("  none\n")
	}

	writeShared(b, r, res, name)

	fmt.Fprintf(b, "\nDemand without a zone (%s)\n", name)
	um := r.Unmatched[res.IPVersion]
	codes := slices.Collect(maps.Keys(um))
	slices.SortFunc(codes, func(a, c string) int {
		if d := cmp.Compare(um[c], um[a]); d != 0 {
			return d
		}
		return cmp.Compare(a, c)
	})
	for _, c := range codes {
		fmt.Fprintf(b, "  %s %s\n", c, percent(um[c]))
	}
	if len(codes) == 0 {
		b.WriteString("  no codes\n")
	}
	fmt.Fprintf(b, "  unknown country %s\n", percent(r.Unknown[res.IPVersion]))
}

// sharedMembersPerLine is how many member countries one line lists.
const sharedMembersPerLine = 8

func writeShared(b *bytes.Buffer, r Report, res zones.Result, name string) {
	fmt.Fprintf(b, "\nShared zones (%s)\n", name)
	if len(r.Shared) == 0 {
		b.WriteString("  none\n")
		return
	}
	for _, z := range r.Shared {
		zr, _ := res.Zone(z.Name)
		fmt.Fprintf(b, "  %s: %s, demand %s, %d members\n",
			z.Name, plural(len(z.Members), "country", "countries"), percent(z.Demand(res.IPVersion)), len(zr.Members))

		members := slices.Clone(z.Members)
		slices.SortFunc(members, func(a, c smallzones.Member) int {
			return cmp.Or(cmp.Compare(c.Demand[res.IPVersion], a.Demand[res.IPVersion]), cmp.Compare(a.Name, c.Name))
		})
		parts := make([]string, len(members))
		for i, m := range members {
			parts[i] = m.Name + " " + percent(m.Demand[res.IPVersion])
		}
		rest := len(parts)
		for line := range slices.Chunk(parts, sharedMembersPerLine) {
			rest -= len(line)
			b.WriteString("    " + strings.Join(line, ", "))
			if rest > 0 {
				b.WriteString(",")
			}
			b.WriteString("\n")
		}
	}
}

func shareOfTarget(z zones.ZoneResult) string {
	if z.Target <= 0 {
		return "no target"
	}
	return fmt.Sprintf("%.0f%%", z.Total()/z.Target*100)
}

func displayWeight(w float64) float64 {
	if math.Abs(w) < 0.05 {
		return 0
	}
	return w
}

func writeImports(b *bytes.Buffer, name string, res zones.Result) {
	type continentImports struct {
		name          string
		total, global float64
		from          map[string]float64
	}
	byContinent := make(map[string]*continentImports)
	for _, z := range res.Countries {
		if z.Imported <= 0 {
			continue
		}
		row := byContinent[z.Continent]
		if row == nil {
			row = &continentImports{name: z.Continent, from: make(map[string]float64)}
			byContinent[z.Continent] = row
		}
		row.total += z.Imported
		for _, share := range z.ImportedFrom {
			row.from[share.Continent] += share.Weight
			if share.Pass == zones.PassGlobal {
				row.global += share.Weight
			}
		}
	}

	fmt.Fprintf(b, "\nImports by source continent (%s), millions\n", name)
	if len(byContinent) == 0 {
		b.WriteString("  none\n")
		return
	}
	rows := slices.SortedFunc(maps.Values(byContinent), func(a, b *continentImports) int {
		return cmp.Or(cmp.Compare(b.total, a.total), cmp.Compare(a.name, b.name))
	})
	sources := append(slices.Sorted(maps.Keys(res.Continents)), zones.NoContinent)
	tw := tabwriter.NewWriter(b, 0, 0, 2, ' ', 0)
	fmt.Fprint(tw, "continent\timported\town\tglobal")
	for _, source := range sources {
		fmt.Fprintf(tw, "\t%s", source)
	}
	fmt.Fprintln(tw)
	for _, row := range rows {
		fmt.Fprintf(tw, "%s\t%.1f\t%.0f%%\t%.0f%%",
			row.name, row.total/1e6, 100*row.from[row.name]/row.total, 100*row.global/row.total)
		for _, source := range sources {
			fmt.Fprintf(tw, "\t%.1f", row.from[source]/1e6)
		}
		fmt.Fprintln(tw)
	}
	_ = tw.Flush()
}
