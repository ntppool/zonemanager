// Package report prints the allocation for zonemanager analyze.
package report

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"text/tabwriter"
	"time"

	"go.ntppool.org/zonemanager/demand"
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
	fmt.Fprintf(b, "\n%s: capacity %.1f, servers %d, residual %.1f\n", name, res.Capacity, res.Servers, res.Residual)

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
			z.Name, percent(z.Demand), z.Target, z.Native, z.Imported, s.Lent, s.Idle,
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
		fmt.Fprintf(tw, "%s\t%s\t-\t-\t-\t%.1f\t%.1f\t-\t-\t-\t-\n", label, percent(0), s.Lent, s.Idle)
	}
	_ = tw.Flush()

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
			fmt.Fprintf(b, "    server %d  %s  account %s  weight %.1f\n", m.ServerID, m.IP, m.Account, m.Weight)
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
			z.Name, z.Total(), z.Target, shareOfTarget(z), len(z.Members), z.MinServers)
	}
	if !found {
		b.WriteString("  none\n")
	}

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

func shareOfTarget(z zones.ZoneResult) string {
	if z.Target <= 0 {
		return "no target"
	}
	return fmt.Sprintf("%.0f%%", z.Total()/z.Target*100)
}
