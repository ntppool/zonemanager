package cmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.ntppool.org/common/auth/downloadtoken"
	"go.ntppool.org/common/auth/downloadtoken/downloadtokentest"
	"go.ntppool.org/common/config/depenv"

	"go.ntppool.org/zonemanager/demand"
)

var serverArgs = []string{
	"server", "--demand-snapshot", "s.json", "--origin", "pool.ntp.dev",
	"--ns", "ns1.example.com.", "--download-keys-file", "trusted.pem",
	"--deployment-mode", "devel",
}

func TestServerDefaults(t *testing.T) {
	s := parse(t, serverArgs...).Server
	if s.Interval != 3*time.Minute {
		t.Errorf("interval %s, want 3m", s.Interval)
	}
	if s.DemandInterval != time.Hour {
		t.Errorf("demand interval %s, want 1h", s.DemandInterval)
	}
	if s.MetricsPort != 9000 {
		t.Errorf("metrics port %d, want 9000", s.MetricsPort)
	}
	if s.HTTPPort != 8000 {
		t.Errorf("HTTP port %d, want 8000", s.HTTPPort)
	}
	if s.HealthPort != 8080 {
		t.Errorf("health port %d, want 8080", s.HealthPort)
	}
}

func TestServerRejectsTime(t *testing.T) {
	_, err := parseCLI(t, append(serverArgs, "--time", "2026-12-09T10:00:00Z")...)
	if err == nil || !strings.Contains(err.Error(), "--time") {
		t.Errorf("err = %v, want one mentioning --time", err)
	}
}

func TestServerRejectsZeroInterval(t *testing.T) {
	for _, flag := range []string{"--interval", "--demand-interval"} {
		if _, err := parseCLI(t, append(serverArgs, flag, "0s")...); err == nil {
			t.Errorf("%s 0s parsed", flag)
		}
	}
}

// fakeLoad returns a demandCache load function that counts its calls and
// returns origin and err.
func fakeLoad(calls *int, origin string, err error) func(context.Context) (demand.Shares, demand.Source, error) {
	return func(context.Context) (demand.Shares, demand.Source, error) {
		*calls++
		if err != nil {
			return demand.Shares{}, demand.Source{}, err
		}
		return demand.Shares{}, demand.Source{Origin: origin}, nil
	}
}

func TestDemandCache(t *testing.T) {
	calls := 0
	c := &demandCache{load: fakeLoad(&calls, demand.OriginDataAPI, nil), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	for _, at := range []time.Duration{0, 59 * time.Minute} {
		if _, src, err := c.get(ctx, t0.Add(at)); err != nil || src.Origin != demand.OriginDataAPI {
			t.Fatalf("get at +%s: %v, %v", at, src, err)
		}
	}
	if calls != 1 {
		t.Errorf("loads after +59m = %d, want 1", calls)
	}
	if _, _, err := c.get(ctx, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Errorf("loads after +60m = %d, want 2", calls)
	}
}

func TestDemandCacheRetriesAfterSnapshot(t *testing.T) {
	calls := 0
	c := &demandCache{load: fakeLoad(&calls, demand.OriginSnapshot, nil), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	for _, at := range []time.Duration{0, 3 * time.Minute} {
		if _, _, err := c.get(ctx, t0.Add(at)); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 {
		t.Errorf("loads = %d, want 2", calls)
	}
}

func TestDemandCacheError(t *testing.T) {
	calls := 0
	fail := errors.New("no data-api and no snapshot")
	c := &demandCache{load: fakeLoad(&calls, "", fail), interval: time.Hour}
	t0 := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	ctx := context.Background()

	if _, _, err := c.get(ctx, t0); !errors.Is(err, fail) {
		t.Errorf("get err = %v, want %v", err, fail)
	}
	if _, _, err := c.get(ctx, t0.Add(3*time.Minute)); !errors.Is(err, fail) {
		t.Errorf("second get err = %v, want %v", err, fail)
	}
	if calls != 2 {
		t.Errorf("loads = %d, want 2", calls)
	}
}

// The zone serial is in seconds, so builds less than a second apart
// would write different zones with the same serial.
func TestServerRejectsSubSecondInterval(t *testing.T) {
	if _, err := parseCLI(t, append(serverArgs, "--interval", "500ms")...); err == nil {
		t.Error("--interval 500ms parsed")
	}
	if _, err := parseCLI(t, append(serverArgs, "--interval", "1s")...); err != nil {
		t.Errorf("--interval 1s: %v", err)
	}
}

func TestServerWithoutOutDir(t *testing.T) {
	if got := parse(t, serverArgs...).Server.OutDir; got != "" {
		t.Errorf("out-dir = %q, want empty", got)
	}
}

func TestBuildRequiresOutDir(t *testing.T) {
	args := []string{
		"build", "--demand-snapshot", "s.json", "--origin", "pool.ntp.dev",
		"--ns", "ns1.example.com.",
	}
	if _, err := parseCLI(t, args...); err == nil || !strings.Contains(err.Error(), "--out-dir") {
		t.Errorf("err = %v, want one mentioning --out-dir", err)
	}
}

func TestServerDeploymentMode(t *testing.T) {
	// serverArgs without the mode, which is last.
	args := serverArgs[:len(serverArgs)-2]
	t.Setenv("DEPLOYMENT_MODE", "") // restores the variable after the test
	os.Unsetenv("DEPLOYMENT_MODE")
	if _, err := parseCLI(t, args...); err == nil || !strings.Contains(err.Error(), "--deployment-mode") {
		t.Errorf("missing: err = %v, want one mentioning --deployment-mode", err)
	}
	t.Setenv("DEPLOYMENT_MODE", "staging")
	if _, err := parseCLI(t, args...); err == nil || !strings.Contains(err.Error(), "--deployment-mode") {
		t.Errorf("staging: err = %v, want one mentioning --deployment-mode", err)
	}
	t.Setenv("DEPLOYMENT_MODE", "prod")
	if got := parse(t, args...).Server.DeploymentMode; got != depenv.DeployProd {
		t.Errorf("mode from DEPLOYMENT_MODE = %d, want prod", got)
	}
}

// Kong and depenv accept an empty mode. It has no API, so there is no
// issuer to trust.
func TestDownloadVerifierEmptyMode(t *testing.T) {
	t.Setenv("API_HOST", "")
	t.Setenv("DEPLOYMENT_MODE", "")
	s := parse(t, serverArgs[:len(serverArgs)-2]...).Server
	s.DownloadKeysFile = writeKeys(t, downloadtokentest.NewSigner(t).PublicPEM())
	if _, err := s.downloadVerifier(t.Context()); err == nil || !strings.Contains(err.Error(), "issuer") {
		t.Errorf("err = %v, want one about the issuer", err)
	}
}

func TestServerDownloadKeysFile(t *testing.T) {
	args := slices.DeleteFunc(slices.Clone(serverArgs), func(arg string) bool {
		return arg == "--download-keys-file" || arg == "trusted.pem"
	})
	t.Setenv("DOWNLOAD_KEYS_FILE", "") // restores the variable after the test
	os.Unsetenv("DOWNLOAD_KEYS_FILE")
	if _, err := parseCLI(t, args...); err == nil || !strings.Contains(err.Error(), "--download-keys-file") {
		t.Errorf("missing: err = %v, want one mentioning --download-keys-file", err)
	}
	t.Setenv("DOWNLOAD_KEYS_FILE", "trusted.pem")
	if got := parse(t, args...).Server.DownloadKeysFile; got != "trusted.pem" {
		t.Errorf("key file from DOWNLOAD_KEYS_FILE = %q, want trusted.pem", got)
	}
}

// writeKeys writes a key file and returns its path.
func writeKeys(t *testing.T, keys []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "trusted.pem")
	if err := os.WriteFile(path, keys, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// testVerifier returns the verifier of a server in mode that trusts keys,
// without an API_HOST.
func testVerifier(t *testing.T, mode depenv.DeploymentEnvironment, keys []byte) *downloadtoken.Verifier {
	t.Helper()
	t.Setenv("API_HOST", "")
	c := &ServerCmd{DeploymentMode: mode, DownloadKeysFile: writeKeys(t, keys)}
	v, err := c.downloadVerifier(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// rejection returns the reason err refuses a token, or "" for no error.
func rejection(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	rejected, ok := errors.AsType[*downloadtoken.RejectedError](err)
	if !ok {
		t.Fatalf("err = %v, want a RejectedError", err)
	}
	return rejected.Reason
}

func TestDownloadVerifier(t *testing.T) {
	signer := downloadtokentest.NewSigner(t)
	now := time.Now()
	token := func(issuer string) string {
		return signer.Token(t, issuer, issuer+"/downloads/v1/geodns/", now, now.Add(time.Hour))
	}
	issuers := map[depenv.DeploymentEnvironment]string{
		depenv.DeployDevel: "https://dev-api.ntppool.dev",
		depenv.DeployTest:  "https://beta-api.ntppool.dev",
		depenv.DeployProd:  "https://api.ntppool.dev",
	}
	for mode := range issuers {
		v := testVerifier(t, mode, signer.PublicPEM())
		for tokenMode, issuer := range issuers {
			want := downloadtoken.ReasonIssuer
			if tokenMode == mode {
				want = ""
			}
			if got := rejection(t, v.Verify(token(issuer), now)); got != want {
				t.Errorf("%s server, %s token: refused for %q, want %q", mode, tokenMode, got, want)
			}
		}
	}

	t.Run("API_HOST", func(t *testing.T) {
		t.Setenv("API_HOST", "http://localhost:8080")
		c := &ServerCmd{DeploymentMode: depenv.DeployDevel, DownloadKeysFile: writeKeys(t, signer.PublicPEM())}
		v, err := c.downloadVerifier(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if got := rejection(t, v.Verify(token("http://localhost:8080"), now)); got != "" {
			t.Errorf("API_HOST token refused for %q", got)
		}
		if got := rejection(t, v.Verify(token(issuers[depenv.DeployDevel]), now)); got != downloadtoken.ReasonIssuer {
			t.Errorf("devel token refused for %q, want %q", got, downloadtoken.ReasonIssuer)
		}
	})
}

func TestDownloadVerifierNeedsKeys(t *testing.T) {
	t.Setenv("API_HOST", "")
	for name, path := range map[string]string{
		"unset":   "",
		"missing": filepath.Join(t.TempDir(), "trusted.pem"),
		"empty":   writeKeys(t, nil),
	} {
		c := &ServerCmd{DeploymentMode: depenv.DeployDevel, DownloadKeysFile: path}
		if _, err := c.downloadVerifier(t.Context()); err == nil || !strings.Contains(err.Error(), "--download-keys-file") {
			t.Errorf("%s: err = %v, want one mentioning --download-keys-file", name, err)
		}
	}
}

// A bad key file stops the server before it opens the database, which
// would fail here too.
func TestServerRejectsBadKeyFile(t *testing.T) {
	t.Setenv("API_HOST", "")
	t.Setenv("DATABASE_URI", "postgres://%")
	path := writeKeys(t, []byte("not a key\n"))
	s := parse(t, append(serverArgs[:len(serverArgs):len(serverArgs)], "--download-keys-file", path)...).Server
	if err := s.Run(t.Context()); err == nil || !strings.Contains(err.Error(), path) {
		t.Errorf("err = %v, want one naming %s", err, path)
	}
}
