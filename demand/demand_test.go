package demand

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type ccShare struct {
	CC   string
	IPv4 float64
	IPv6 float64
}

// codes returns n distinct two-letter codes, none of which is "us", "gb",
// "uk" or "de".
func codes(n int) []string {
	var out []string
	for a := 'a'; a <= 'z' && len(out) < n; a++ {
		for b := 'a'; b <= 'z' && len(out) < n; b++ {
			c := string([]rune{a, b})
			switch c {
			case "us", "gb", "uk", "de":
				continue
			}
			out = append(out, c)
		}
	}
	return out
}

// spread returns n countries that share total between them, v4 and v6 given
// separately.
func spread(n int, total4, total6 float64) []ccShare {
	var out []ccShare
	for _, c := range codes(n) {
		out = append(out, ccShare{c, total4 / float64(n), total6 / float64(n)})
	}
	return out
}

func body(t *testing.T, list []ccShare, extra map[string]any) []byte {
	t.Helper()
	m := map[string]any{"UserCountry": list}
	maps.Copy(m, extra)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParse(t *testing.T) {
	s, err := Parse(bytes.NewReader(readTestdata(t, "usercc.json")))
	if err != nil {
		t.Fatal(err)
	}
	if !near(s.V4["us"], 0.5) || !near(s.V6["us"], 0.5) {
		t.Errorf("us = %v / %v, want 0.5", s.V4["us"], s.V6["us"])
	}
	if !near(s.V4["uk"], 0.29) {
		t.Errorf("uk = %v, want 0.29", s.V4["uk"])
	}
	if _, ok := s.V4["gb"]; ok {
		t.Error("gb was not mapped to uk")
	}
	if !near(s.UnknownV4, 0.01) || !near(s.UnknownV6, 0.01) {
		t.Errorf("unknown = %v / %v, want 0.01", s.UnknownV4, s.UnknownV6)
	}
	if !s.Start.IsZero() || !s.End.IsZero() {
		t.Errorf("Start/End = %v / %v, want zero", s.Start, s.End)
	}
	if len(s.V4) != 53 {
		t.Errorf("%d countries, want 53", len(s.V4))
	}
}

func TestParseDated(t *testing.T) {
	s, err := Parse(bytes.NewReader(readTestdata(t, "usercc-dated.json")))
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC); !s.Start.Equal(want) {
		t.Errorf("Start = %v, want %v", s.Start, want)
	}
	if want := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC); !s.End.Equal(want) {
		t.Errorf("End = %v, want %v", s.End, want)
	}
	if !near(s.UnknownV4, 0.01) || !near(s.UnknownV6, 0.01) {
		t.Errorf("unknown = %v / %v, want 0.01", s.UnknownV4, s.UnknownV6)
	}
}

func TestParseRejects(t *testing.T) {
	good := func() []ccShare { return spread(50, 99, 99) }
	tests := []struct {
		name  string
		list  []ccShare
		extra map[string]any
		want  string // substring of the error
	}{
		{"listed IPv6 sum 122.6", spread(50, 99, 122.6), nil, "IPv6"},
		{"listed sum 20", []ccShare{{"us", 10, 10}, {"gb", 6, 6}, {"de", 4, 4}}, nil, "sum"},
		{"all IPv6 zero", spread(50, 99, 0), nil, "IPv6"},
		{"listed plus unknown 98", spread(50, 97, 97), map[string]any{"Unknown": map[string]float64{"IPv4": 1, "IPv6": 1}}, "unknown"},
		{"listed plus unknown over 100", good(), map[string]any{"Unknown": map[string]float64{"IPv4": 1, "IPv6": 3}}, "unknown"},
		{"negative share", append(good(), ccShare{"us", -1, 0}), nil, "share"},
		{"share over 100", []ccShare{{"us", 101, 0}}, nil, "share"},
		{"gb and uk both", append(good(), ccShare{"gb", 0, 0}, ccShare{"uk", 0, 0}), nil, "uk"},
		{"49 countries", spread(49, 99, 99), nil, "countries"},
		{"no countries", nil, nil, "sum"},
		{"empty code", append(good(), ccShare{"", 0, 0}), nil, "code"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse(bytes.NewReader(body(t, tt.list, tt.extra)))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q does not mention %q", err, tt.want)
			}
		})
	}

	for name, in := range map[string]string{
		"not json":  "<html>",
		"bad date":  `{"Start":"yesterday","UserCountry":[]}`,
		"trailing":  string(body(t, good(), nil)) + "{}",
		"no fields": `{}`,
	} {
		if _, err := Parse(strings.NewReader(in)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// fakeAPI is a test server answering with the current status and body.
type fakeAPI struct {
	*httptest.Server
	status atomic.Int32
	body   atomic.Value // []byte
	calls  atomic.Int32
}

func newFakeAPI(t *testing.T, status int, b []byte) *fakeAPI {
	t.Helper()
	f := &fakeAPI{}
	f.status.Store(int32(status))
	f.body.Store(b)
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.calls.Add(1)
		w.WriteHeader(int(f.status.Load()))
		_, _ = w.Write(f.body.Load().([]byte))
	}))
	t.Cleanup(f.Close)
	return f
}

func TestLoadSavesSnapshot(t *testing.T) {
	api := newFakeAPI(t, 200, readTestdata(t, "usercc.json"))
	path := filepath.Join(t.TempDir(), "usercc-snapshot.json")

	before := time.Now()
	shares, src, err := Load(context.Background(), api.Client(), api.URL, path, true)
	if err != nil {
		t.Fatal(err)
	}
	if src.Origin != "data-api" || src.Reason != "" {
		t.Errorf("source = %+v", src)
	}
	if src.FetchedAt.Before(before) || src.FetchedAt.After(time.Now()) {
		t.Errorf("FetchedAt = %v", src.FetchedAt)
	}
	if !near(shares.V4["us"], 0.5) {
		t.Errorf("us = %v", shares.V4["us"])
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("snapshot not written: %v", err)
	}
	var snap struct {
		FetchedAt time.Time       `json:"fetched_at"`
		Body      json.RawMessage `json:"body"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("snapshot is not the documented JSON: %v", err)
	}
	if _, err := Parse(bytes.NewReader(snap.Body)); err != nil {
		t.Errorf("snapshot body doesn't parse: %v", err)
	}
	if !snap.FetchedAt.Equal(src.FetchedAt) {
		t.Errorf("snapshot fetched_at %v != source %v", snap.FetchedAt, src.FetchedAt)
	}

	// No temp files left behind.
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("directory has %d entries, want only the snapshot", len(entries))
	}
}

func TestLoadFallsBackOnError(t *testing.T) {
	api := newFakeAPI(t, 200, readTestdata(t, "usercc.json"))
	path := filepath.Join(t.TempDir(), "snapshot.json")
	first, firstSrc, err := Load(context.Background(), api.Client(), api.URL, path, true)
	if err != nil {
		t.Fatal(err)
	}

	api.status.Store(500)
	api.body.Store([]byte("boom"))
	shares, src, err := Load(context.Background(), api.Client(), api.URL, path, true)
	if err != nil {
		t.Fatal(err)
	}
	if src.Origin != "snapshot" {
		t.Errorf("Origin = %q, want snapshot", src.Origin)
	}
	if !strings.Contains(src.Reason, "500") {
		t.Errorf("Reason %q doesn't mention 500", src.Reason)
	}
	if !src.FetchedAt.Equal(firstSrc.FetchedAt) {
		t.Errorf("FetchedAt = %v, want the snapshot's %v", src.FetchedAt, firstSrc.FetchedAt)
	}
	if !near(shares.V4["us"], first.V4["us"]) || len(shares.V4) != len(first.V4) {
		t.Errorf("snapshot shares differ from the saved ones")
	}
}

func TestLoadFallsBackOnBadData(t *testing.T) {
	good := readTestdata(t, "usercc.json")
	api := newFakeAPI(t, 200, good)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if _, _, err := Load(context.Background(), api.Client(), api.URL, path, true); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	api.body.Store(body(t, spread(50, 99, 122.6), nil))
	shares, src, err := Load(context.Background(), api.Client(), api.URL, path, true)
	if err != nil {
		t.Fatal(err)
	}
	if src.Origin != "snapshot" {
		t.Errorf("Origin = %q, want snapshot", src.Origin)
	}
	if !strings.Contains(src.Reason, "IPv6") || !strings.Contains(src.Reason, "sum") {
		t.Errorf("Reason %q doesn't name the check", src.Reason)
	}
	if !near(shares.V4["us"], 0.5) {
		t.Errorf("shares are not the snapshot's")
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, after) {
		t.Error("a response that failed the checks replaced the snapshot")
	}
}

func TestLoadNoSnapshotFails(t *testing.T) {
	api := newFakeAPI(t, 200, nil)
	url := api.URL
	api.Close() // unreachable
	path := filepath.Join(t.TempDir(), "missing.json")

	_, _, err := Load(context.Background(), http.DefaultClient, url, path, true)
	if err == nil {
		t.Fatal("expected an error")
	}
	if _, statErr := os.Stat(path); statErr == nil {
		t.Error("a snapshot appeared")
	}
}

func TestLoadBadSnapshotFails(t *testing.T) {
	api := newFakeAPI(t, 500, []byte("boom"))
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(context.Background(), api.Client(), api.URL, path, false); err == nil {
		t.Fatal("expected an error")
	}
}

func TestLoadNoSaveLeavesSnapshot(t *testing.T) {
	api := newFakeAPI(t, 200, readTestdata(t, "usercc.json"))
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if _, _, err := Load(context.Background(), api.Client(), api.URL, path, true); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// A different good response; with save=false the snapshot stays.
	api.body.Store(readTestdata(t, "usercc-dated.json"))
	_, src, err := Load(context.Background(), api.Client(), api.URL, path, false)
	if err != nil {
		t.Fatal(err)
	}
	if src.Origin != "data-api" {
		t.Errorf("Origin = %q, want data-api", src.Origin)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, after) {
		t.Error("save=false changed the snapshot")
	}

	// And with no snapshot at all, save=false creates none.
	other := filepath.Join(t.TempDir(), "none.json")
	if _, _, err := Load(context.Background(), api.Client(), api.URL, other, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(other); err == nil {
		t.Error("save=false created a snapshot")
	}
}

func TestLoadCanceledContextFails(t *testing.T) {
	api := newFakeAPI(t, 200, readTestdata(t, "usercc.json"))
	path := filepath.Join(t.TempDir(), "snapshot.json")
	if _, _, err := Load(context.Background(), api.Client(), api.URL, path, true); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Load(ctx, api.Client(), api.URL, path, true); err == nil {
		t.Fatal("a canceled context fell back to the snapshot")
	}
}

func TestSharesAge(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	if _, ok := (Shares{}).Age(now); ok {
		t.Error("undated shares: Age reports an age, want unknown")
	}
	s := Shares{End: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}
	if age, ok := s.Age(now); !ok || age != 60*time.Hour {
		t.Errorf("Age = %v, %v; want 60h, true", age, ok)
	}
}
