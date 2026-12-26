package cmd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/kong"

	"go.ntppool.org/zonemanager/zones"
)

// parseCLI parses args into a new CLI.
func parseCLI(t *testing.T, args ...string) (*CLI, error) {
	t.Helper()
	var cli CLI
	parser, err := kong.New(&cli, kong.Exit(func(int) { t.Fatal("kong exited") }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = parser.Parse(args)
	return &cli, err
}

func parse(t *testing.T, args ...string) *CLI {
	t.Helper()
	cli, err := parseCLI(t, args...)
	if err != nil {
		t.Fatalf("parse %v: %s", args, err)
	}
	return cli
}

func TestDefaultsMatchZonesDefaultConfig(t *testing.T) {
	cli := parse(t, "analyze", "--demand-snapshot", "snap.json")
	if got, want := cli.Analyze.Config(), zones.DefaultConfig(); got != want {
		t.Errorf("flag defaults %+v, want %+v", got, want)
	}
	if !cli.Analyze.Time.IsZero() {
		t.Errorf("--time default %v, want zero (resolved to now at run time)", cli.Analyze.Time)
	}
}

func TestConfigFromFlags(t *testing.T) {
	cli := parse(t, "analyze", "--demand-snapshot", "snap.json",
		"--coverage", "0.8", "--keep", "0.5", "--min-servers", "7",
		"--min-servers-factor", "0.25", "--server-limit", "0.1",
		"--account-limit", "0.3", "--slot", "30m",
		"--time", "2026-12-09T10:20:30Z")
	want := zones.Config{
		Coverage:         0.8,
		Keep:             0.5,
		MinServersFloor:  7,
		MinServersFactor: 0.25,
		ServerLimit:      0.1,
		AccountLimit:     0.3,
		SlotLength:       30 * time.Minute,
	}
	if got := cli.Analyze.Config(); got != want {
		t.Errorf("config %+v, want %+v", got, want)
	}
	if want := time.Date(2026, 12, 9, 10, 20, 30, 0, time.UTC); !cli.Analyze.Time.Equal(want) {
		t.Errorf("time %v, want %v", cli.Analyze.Time, want)
	}
}

func TestSnapshotRequired(t *testing.T) {
	if _, err := parseCLI(t, "analyze"); err == nil {
		t.Error("analyze without --demand-snapshot parsed")
	}
}

func TestBuildRequiredFlags(t *testing.T) {
	if _, err := parseCLI(t, "build", "--demand-snapshot", "s.json", "--origin", "example.org", "--out-dir", "out"); err == nil {
		t.Error("build without --ns parsed")
	}

	b := parse(t, "build", "--demand-snapshot", "s.json", "--origin", "example.org",
		"--out-dir", "out", "--ns", "ns1.example.org.", "--ns", "ns2.example.org.")
	if got := b.Build.NS; len(got) != 2 || got[1] != "ns2.example.org." {
		t.Errorf("ns %v", got)
	}
	if b.Build.Static != "" {
		t.Errorf("static %q, want empty", b.Build.Static)
	}
}

func TestLoadStatic(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	got, err := loadStatic("")
	if err != nil || got != nil {
		t.Errorf("empty path: %v, %v", got, err)
	}

	got, err = loadStatic(write("ok.json", `{"www": {"a": [{"ip": "192.0.2.10"}]}, "": {"txt": [{"txt": "x"}]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || string(got["www"]["a"]) != `[{"ip": "192.0.2.10"}]` {
		t.Errorf("parsed %v", got)
	}

	for name, body := range map[string]string{
		"syntax":   `{"www": `,
		"shape":    `{"www": ["a"]}`,
		"trailing": `{"www": {"a": []}} {}`,
		"array":    `[]`,
	} {
		if _, err := loadStatic(write(name+".json", body)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := loadStatic(filepath.Join(dir, "missing.json")); err == nil {
		t.Error("missing file: no error")
	}
}

func TestSharedZoneDemandDefault(t *testing.T) {
	cli := parse(t, "analyze", "--demand-snapshot", "snap.json")
	if got := cli.Analyze.SharedZoneDemand; got != 0.0005 {
		t.Errorf("--shared-zone-demand default %g, want 0.0005", got)
	}
}

func TestSharedZoneDemandFlag(t *testing.T) {
	cli := parse(t, "analyze", "--demand-snapshot", "snap.json", "--shared-zone-demand", "0")
	if got := cli.Analyze.SharedZoneDemand; got != 0 {
		t.Errorf("--shared-zone-demand %g, want 0", got)
	}
	if _, err := cli.Analyze.validConfig(); err != nil {
		t.Errorf("validConfig with 0: %v", err)
	}
}

func TestSharedZoneDemandRejected(t *testing.T) {
	for _, val := range []string{"-0.1", "1", "1.5", "NaN"} {
		cli, err := parseCLI(t, "analyze", "--demand-snapshot", "snap.json", "--shared-zone-demand="+val)
		if err != nil {
			t.Errorf("%s: parse: %s", val, err)
			continue
		}
		_, err = cli.Analyze.validConfig()
		if err == nil || !strings.Contains(err.Error(), "shared-zone-demand") {
			t.Errorf("%s: validConfig error = %v, want one mentioning shared-zone-demand", val, err)
		}
	}
}

func TestBuildRejectsSharedZoneDemandBeforeStatic(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.json")
	check := func(name string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), "shared-zone-demand") {
			t.Errorf("%s: err = %v, want one mentioning shared-zone-demand", name, err)
		}
	}

	cli := parse(t, "build", "--demand-snapshot", "s.json", "--origin", "example.org",
		"--out-dir", "out", "--ns", "ns1.example.org.", "--static", missing, "--shared-zone-demand", "2")
	check("build", cli.Build.Run(context.Background()))

	cli = parse(t, "server", "--demand-snapshot", "s.json", "--origin", "example.org",
		"--out-dir", "out", "--ns", "ns1.example.org.", "--static", missing, "--shared-zone-demand", "2",
		"--deployment-mode", "devel", "--download-keys-file", "trusted.pem")
	check("server", cli.Server.Run(context.Background()))
}
