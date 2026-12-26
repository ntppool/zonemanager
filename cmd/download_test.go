package cmd

import (
	"compress/gzip"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"go.ntppool.org/common/auth/authmetric"
	"go.ntppool.org/common/auth/downloadtoken/downloadtokentest"
	"go.ntppool.org/common/config/depenv"
)

const (
	testDownloadOrigin = "pool.ntp.dev"
	testDownloadPath   = "/downloads/v1/geodns/pool.ntp.dev.json"
	testDownloadBody   = `{"serial":1800000000}`
	testDownloadETag   = `"pool.ntp.dev-1800000000"`
	testSurrogate      = "max-age=60, stale-while-revalidate=10, stale-if-error=43200"

	// What --deployment-mode devel gives.
	testDownloadIssuer   = "https://dev-api.ntppool.dev"
	testDownloadAudience = testDownloadIssuer + "/downloads/v1/geodns/"
)

// testDownloadAuth returns the middleware of a devel server that trusts
// signer's key.
func testDownloadAuth(t *testing.T, signer *downloadtokentest.Signer) echo.MiddlewareFunc {
	t.Helper()
	return testVerifier(t, depenv.DeployDevel, signer.PublicPEM()).Middleware(authmetric.NewRequests())
}

// bearer returns an Authorization value with a token for the devel server
// that was issued at iat and is valid for an hour.
func bearer(t *testing.T, signer *downloadtokentest.Signer, iat time.Time) string {
	t.Helper()
	return "Bearer " + signer.Token(t, testDownloadIssuer, testDownloadAudience, iat, iat.Add(time.Hour))
}

// Use a real HTTP server so net/http applies HEAD response semantics.
func downloadRequest(t *testing.T, server *httptest.Server, method, target string, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, server.URL+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestDownload(t *testing.T) {
	signer := downloadtokentest.NewSigner(t)
	auth := testDownloadAuth(t, signer)
	authorization := bearer(t, signer, time.Now())
	for _, tc := range []struct {
		name, method, target string
		headers              map[string]string
		unavailable          bool
		status               int
	}{
		{name: "before first build", unavailable: true, status: 503},
		{name: "get", status: 200},
		{name: "head", method: http.MethodHead, status: 200},
		{name: "strong match", headers: map[string]string{"If-None-Match": testDownloadETag}, status: 304},
		{name: "weak match", headers: map[string]string{"If-None-Match": "W/" + testDownloadETag}, status: 304},
		{name: "list match", headers: map[string]string{"If-None-Match": `"other", W/` + testDownloadETag}, status: 304},
		{name: "wildcard match", headers: map[string]string{"If-None-Match": "*"}, status: 304},
		{name: "conditional head", method: http.MethodHead, headers: map[string]string{"If-None-Match": testDownloadETag}, status: 304},
		{name: "different tag", headers: map[string]string{"If-None-Match": `"pool.ntp.dev-1799999999"`}, status: 200},
		{name: "unquoted tag", headers: map[string]string{"If-None-Match": "pool.ntp.dev-1800000000"}, status: 200},
		{name: "missing weak tag", headers: map[string]string{"If-None-Match": "W/"}, status: 200},
		{name: "range ignored", headers: map[string]string{"Range": "bytes=0-3", "If-Range": testDownloadETag}, status: 200},
		{name: "query", target: testDownloadPath + "?x=1", status: 400},
		{name: "bare query", target: testDownloadPath + "?", status: 400},
		{name: "other zone", target: "/downloads/v1/geodns/other.ntp.dev.json", status: 404},
		{name: "directory", target: "/downloads/v1/geodns/", status: 404},
		{name: "encoded origin", target: "/downloads/v1/geodns/pool%2entp.dev.json", status: 404},
		{name: "different case", target: "/downloads/v1/geodns/POOL.ntp.dev.json", status: 404},
		{name: "nested path", target: "/downloads/v1/geodns/sub/pool.ntp.dev.json", status: 404},
		{name: "different directory", target: "/downloads/v1/geodns-x/pool.ntp.dev.json", status: 404},
		{name: "post", method: http.MethodPost, status: 405},
		{name: "delete", method: http.MethodDelete, status: 405},
	} {
		t.Run(tc.name, func(t *testing.T) {
			z := &zoneData{Data: []byte(testDownloadBody), Serial: 1800000000}
			if tc.unavailable {
				z = nil
			}
			e := echo.New()
			registerDownload(e, testDownloadOrigin, func() *zoneData { return z }, auth)
			target := tc.target
			if target == "" {
				target = testDownloadPath
			}
			server := httptest.NewServer(e)
			defer server.Close()
			headers := map[string]string{"Authorization": authorization}
			maps.Copy(headers, tc.headers)
			resp := downloadRequest(t, server, tc.method, target, headers)
			checkDownloadCache(t, resp, tc.status)

			wantHeaders := map[string]string{"Content-Range": ""}
			wantBody := ""
			if tc.status == http.StatusOK {
				wantHeaders["Content-Type"] = "application/json"
				wantHeaders["Content-Length"] = "21"
				if tc.method != http.MethodHead {
					wantBody = testDownloadBody
				}
			}
			if tc.status == http.StatusMethodNotAllowed {
				wantHeaders["Allow"] = "GET, HEAD"
			}
			if tc.status == http.StatusNotModified {
				wantHeaders["Content-Type"] = ""
			}
			for name, want := range wantHeaders {
				if got := resp.Header.Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if got := string(body); got != wantBody {
				t.Errorf("body = %q, want %q", got, wantBody)
			}
		})
	}
}

func checkDownloadCache(t *testing.T, resp *http.Response, status int) {
	t.Helper()
	if resp.StatusCode != status {
		t.Fatalf("status = %d, want %d", resp.StatusCode, status)
	}
	want := map[string]string{
		"Cache-Control": "no-store", "Set-Cookie": "", "ETag": "", "Surrogate-Control": "",
	}
	if status == http.StatusOK || status == http.StatusNotModified {
		want["ETag"], want["Surrogate-Control"] = "W/"+testDownloadETag, testSurrogate
	}
	for name, value := range want {
		if got := resp.Header.Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

func TestDownloadRequiresToken(t *testing.T) {
	signer := downloadtokentest.NewSigner(t)
	auth := testDownloadAuth(t, signer)
	credentials := []struct{ name, authorization string }{
		{"no token", ""},
		{"bad token", "Bearer x"},
		{"expired token", bearer(t, signer, time.Now().Add(-2*time.Hour))},
	}

	for _, tc := range []struct {
		name, method, target string
		ifNoneMatch          string
		unavailable          bool
	}{
		{name: "get"},
		{name: "head", method: http.MethodHead},
		{name: "matching tag", ifNoneMatch: testDownloadETag},
		{name: "before first build", unavailable: true},
		{name: "query", target: testDownloadPath + "?x=1"},
		{name: "other file", target: "/downloads/v1/geodns/other.ntp.dev.json"},
		{name: "other directory", target: "/downloads/"},
		{name: "post", method: http.MethodPost},
		{name: "unknown method", method: "BREW"},
	} {
		z := &zoneData{Data: []byte(testDownloadBody), Serial: 1800000000}
		if tc.unavailable {
			z = nil
		}
		e := echo.New()
		registerDownload(e, testDownloadOrigin, func() *zoneData { return z }, auth)
		server := httptest.NewServer(e)
		defer server.Close()
		target := tc.target
		if target == "" {
			target = testDownloadPath
		}
		for _, cred := range credentials {
			t.Run(tc.name+"/"+cred.name, func(t *testing.T) {
				headers := map[string]string{}
				if cred.authorization != "" {
					headers["Authorization"] = cred.authorization
				}
				if tc.ifNoneMatch != "" {
					headers["If-None-Match"] = tc.ifNoneMatch
				}
				checkUnauthorized(t, downloadRequest(t, server, tc.method, target, headers))
			})
		}
	}
}

// checkUnauthorized checks that resp is the bare 401: these headers, none
// that describe the zone or the reason, and no body.
func checkUnauthorized(t *testing.T, resp *http.Response) {
	t.Helper()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", resp.StatusCode)
	}
	for name, want := range map[string]string{
		"WWW-Authenticate": "Bearer", "Cache-Control": "no-store",
		"Allow": "", "Content-Encoding": "", "Content-Type": "", "ETag": "", "Surrogate-Control": "",
	} {
		if got := strings.Join(resp.Header.Values(name), ","); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if body, err := io.ReadAll(resp.Body); err != nil || len(body) != 0 {
		t.Errorf("expected empty body, got %q, err %v", body, err)
	}
}

func TestDownloadRepeatedIfNoneMatch(t *testing.T) {
	signer := downloadtokentest.NewSigner(t)
	e := echo.New()
	z := &zoneData{Data: []byte(testDownloadBody), Serial: 1800000000}
	registerDownload(e, testDownloadOrigin, func() *zoneData { return z }, testDownloadAuth(t, signer))
	r := httptest.NewRequest(http.MethodGet, testDownloadPath, nil)
	r.Header.Set("Authorization", bearer(t, signer, time.Now()))
	r.Header.Add("If-None-Match", `"other"`)
	r.Header.Add("If-None-Match", testDownloadETag)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, r)
	checkDownloadCache(t, rec.Result(), http.StatusNotModified)
}

func TestEtagMatch(t *testing.T) {
	for _, tc := range []struct {
		header string
		match  bool
	}{
		{testDownloadETag, true},
		{`"other,*,tag"`, false},
		{`"other,tag", W/` + testDownloadETag, true},
		{testDownloadETag + ", unquoted", false},
		{testDownloadETag + `"other"`, false},
		{"W/" + testDownloadETag, true},
		{` "other" ,   W/` + testDownloadETag + " ", true},
		{"*", true},
		{`"pool.ntp.dev-1799999999"`, false},
		{"pool.ntp.dev-1800000000", false},
		{"W/", false},
		{"", false},
	} {
		if got := etagMatch(tc.header, testDownloadETag); got != tc.match {
			t.Errorf("etagMatch(%q) = %v, want %v", tc.header, got, tc.match)
		}
	}
}

func TestDownloadThroughEkko(t *testing.T) {
	data := strings.Repeat(" ", 2048) + testDownloadBody
	z := &zoneData{Data: []byte(data), Serial: 1800000000}
	signer := downloadtokentest.NewSigner(t)
	authorization := bearer(t, signer, time.Now())
	reg := prometheus.NewRegistry()
	ek, err := newDownloadServer(0, reg, testDownloadOrigin,
		func() *zoneData { return z }, testVerifier(t, depenv.DeployDevel, signer.PublicPEM()))
	if err != nil {
		t.Fatal(err)
	}
	e, err := ek.SetupEcho()
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(e)
	defer server.Close()
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		for _, status := range []int{http.StatusOK, http.StatusNotModified} {
			t.Run(method+" "+http.StatusText(status), func(t *testing.T) {
				headers := map[string]string{"Accept-Encoding": "gzip", "Authorization": authorization}
				if status == http.StatusNotModified {
					headers["If-None-Match"] = "W/" + testDownloadETag
				}
				resp := downloadRequest(t, server, method, testDownloadPath, headers)
				checkDownloadCache(t, resp, status)
				vary := strings.Join(resp.Header.Values("Vary"), ",")
				if !strings.EqualFold(strings.TrimSpace(vary), "Accept-Encoding") {
					t.Errorf("Vary = %q, want Accept-Encoding", vary)
				}
				if status == http.StatusOK {
					if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
						t.Errorf("Content-Encoding = %q, want gzip", got)
					}
					if got := resp.Header.Get("Content-Type"); got != "application/json" {
						t.Errorf("Content-Type = %q, want application/json", got)
					}
				}
				if status == http.StatusNotModified || method == http.MethodHead {
					if body, err := io.ReadAll(resp.Body); err != nil || len(body) != 0 {
						t.Errorf("expected empty body, got %q, err %v", body, err)
					}
					return
				}
				reader, err := gzip.NewReader(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				body, err := io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
				if string(body) != data {
					t.Error("gunzipped response differs from the zone data")
				}
			})
		}
	}

	t.Run("no token", func(t *testing.T) {
		checkUnauthorized(t, downloadRequest(t, server, http.MethodGet, testDownloadPath,
			map[string]string{"Accept-Encoding": "gzip"}))
	})

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	registered := map[string]bool{}
	for _, family := range families {
		registered[family.GetName()] = true
	}
	for _, name := range []string{
		"zonemanager_requests_total", "auth_requests_total",
		"download_token_keys", "download_token_key_reload_errors_total",
	} {
		if !registered[name] {
			t.Errorf("%s is missing from the registry", name)
		}
	}
}
