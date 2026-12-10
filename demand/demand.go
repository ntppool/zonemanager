// Package demand reads each country's share of DNS queries from the
// data-api. Demand is best-effort: a failed fetch or a response that fails
// the checks falls back to the last-good snapshot.
package demand

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

const (
	fetchTimeout    = 30 * time.Second
	maxResponseSize = 16 << 20

	minListed      = 90.0
	maxListed      = 100.01
	totalTolerance = 0.01
	minCountries   = 50
)

// Source.Origin values.
const (
	OriginDataAPI  = "data-api"
	OriginSnapshot = "snapshot"
)

// Shares is each country's share of queries, as fractions (0 to 1). Keys
// are pool zone names (lowercase, "gb" becomes "uk").
type Shares struct {
	Start, End           time.Time // zero when the response has no dates
	V4, V6               map[string]float64
	UnknownV4, UnknownV6 float64 // queries not attributed to a listed country
}

// Age returns how long before t the demand data ends. ok is false when
// the response had no dates, so the age is unknown.
func (s Shares) Age(t time.Time) (age time.Duration, ok bool) {
	if s.End.IsZero() {
		return 0, false
	}
	return t.Sub(s.End), true
}

// Source says where the shares came from.
type Source struct {
	Origin    string // OriginDataAPI or OriginSnapshot
	Reason    string // why the snapshot was used
	FetchedAt time.Time
}

type response struct {
	Start       string
	End         string
	Unknown     *ipShares
	UserCountry []struct {
		CC   string
		IPv4 float64
		IPv6 float64
	}
}

type ipShares struct {
	IPv4 float64
	IPv6 float64
}

// Parse reads and checks a /api/usercc response.
func Parse(r io.Reader) (Shares, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return Shares{}, fmt.Errorf("reading demand response: %w", err)
	}
	var resp response
	if err := json.Unmarshal(b, &resp); err != nil {
		return Shares{}, fmt.Errorf("decoding demand response: %w", err)
	}

	s := Shares{V4: map[string]float64{}, V6: map[string]float64{}}
	if s.Start, err = parseDate(resp.Start); err != nil {
		return Shares{}, fmt.Errorf("demand response Start: %w", err)
	}
	if s.End, err = parseDate(resp.End); err != nil {
		return Shares{}, fmt.Errorf("demand response End: %w", err)
	}

	var listed4, listed6 float64
	for _, c := range resp.UserCountry {
		cc := strings.ToLower(strings.TrimSpace(c.CC))
		if cc == "" {
			return Shares{}, errors.New("demand response has an empty country code")
		}
		if cc == "gb" {
			cc = "uk"
		}
		if _, dup := s.V4[cc]; dup {
			return Shares{}, fmt.Errorf("country code %q appears twice (gb is mapped to uk)", cc)
		}
		for _, v := range []struct {
			name  string
			share float64
		}{{"IPv4", c.IPv4}, {"IPv6", c.IPv6}} {
			if v.share < 0 || v.share > 100 {
				return Shares{}, fmt.Errorf("country %s: %s share %v is outside 0 to 100", cc, v.name, v.share)
			}
		}
		s.V4[cc] = c.IPv4 / 100
		s.V6[cc] = c.IPv6 / 100
		listed4 += c.IPv4
		listed6 += c.IPv6
	}

	var given4, given6 *float64
	if resp.Unknown != nil {
		given4, given6 = &resp.Unknown.IPv4, &resp.Unknown.IPv6
	}
	unknown4, err := checkVersion("IPv4", listed4, s.V4, given4)
	if err != nil {
		return Shares{}, err
	}
	unknown6, err := checkVersion("IPv6", listed6, s.V6, given6)
	if err != nil {
		return Shares{}, err
	}
	s.UnknownV4 = unknown4 / 100
	s.UnknownV6 = unknown6 / 100
	return s, nil
}

// checkVersion checks one IP version's listed total and the unknown share
// (given is nil when the response has none) and returns the unknown share
// in percent: given, or what the listed countries leave of 100.
func checkVersion(name string, listed float64, shares map[string]float64, given *float64) (float64, error) {
	if listed < minListed || listed > maxListed {
		return 0, fmt.Errorf("%s listed shares sum to %.4g, want between %g and %g", name, listed, minListed, maxListed)
	}
	unknown := 100 - listed
	if given != nil {
		u := *given
		if u < 0 || u > 100 {
			return 0, fmt.Errorf("%s unknown share %v is outside 0 to 100", name, u)
		}
		if total := listed + u; total < 100-totalTolerance || total > 100+totalTolerance {
			return 0, fmt.Errorf("%s listed (%.4g) plus unknown (%.4g) is %.4g, want 100", name, listed, u, total)
		}
		unknown = u
	}
	positive := 0
	for _, share := range shares {
		if share > 0 {
			positive++
		}
	}
	if positive < minCountries {
		return 0, fmt.Errorf("only %d countries have a positive %s share, want at least %d", positive, name, minCountries)
	}
	return unknown, nil
}

func parseDate(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(time.DateOnly, s); err == nil {
		return t, nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a date", s)
	}
	return t, nil
}

// Load fetches the shares from url with client and checks them. The fetch,
// including reading the body, is limited to 30 seconds. When save is true a
// response that passes the checks is also written to the snapshot file. On
// any fetch or check failure it reads the snapshot instead, logging a
// warning; it fails only when both fail.
func Load(ctx context.Context, client *http.Client, url, snapshotPath string, save bool) (Shares, Source, error) {
	body, shares, fetchErr := fetch(ctx, client, url)
	if fetchErr == nil {
		now := time.Now().UTC()
		if save {
			if err := writeSnapshot(snapshotPath, body, now); err != nil {
				return Shares{}, Source{}, fmt.Errorf("saving demand snapshot: %w", err)
			}
		}
		return shares, Source{Origin: OriginDataAPI, FetchedAt: now}, nil
	}
	if ctx.Err() != nil {
		return Shares{}, Source{}, fmt.Errorf("loading demand: %w", fetchErr)
	}

	shares, fetchedAt, err := readSnapshot(snapshotPath)
	if err != nil {
		return Shares{}, Source{}, fmt.Errorf("no usable demand data: fetching: %w; snapshot: %v", fetchErr, err)
	}
	slog.WarnContext(ctx, "using demand snapshot",
		"reason", fetchErr.Error(),
		"snapshot_fetched_at", fetchedAt,
		"snapshot_age", time.Since(fetchedAt).Round(time.Second).String(),
	)
	return shares, Source{Origin: OriginSnapshot, Reason: fetchErr.Error(), FetchedAt: fetchedAt}, nil
}

func fetch(ctx context.Context, client *http.Client, url string) ([]byte, Shares, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, Shares{}, fmt.Errorf("building demand request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, Shares{}, fmt.Errorf("fetching demand: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, Shares{}, fmt.Errorf("fetching demand: status %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseSize))
	if err != nil {
		return nil, Shares{}, fmt.Errorf("reading demand response: %w", err)
	}
	shares, err := Parse(bytes.NewReader(body))
	if err != nil {
		return nil, Shares{}, err
	}
	return body, shares, nil
}
