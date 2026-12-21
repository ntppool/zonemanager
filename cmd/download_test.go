package cmd

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	"github.com/prometheus/client_golang/prometheus"
	"go.ntppool.org/common/ekko"
)

const (
	testDownloadOrigin = "pool.ntp.dev"
	testDownloadPath   = "/downloads/v1/geodns/pool.ntp.dev.json"
	testDownloadBody   = `{"serial":1800000000}`
	testDownloadETag   = `"pool.ntp.dev-1800000000"`
	testSurrogate      = "max-age=60, stale-while-revalidate=10, stale-if-error=43200"
)

func TestDownload(t *testing.T) {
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
		{name: "authorization ignored", headers: map[string]string{"Authorization": "Bearer x"}, status: 200},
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
			registerDownload(e, testDownloadOrigin, func() *zoneData { return z })
			target := tc.target
			if target == "" {
				target = testDownloadPath
			}
			r := httptest.NewRequest(tc.method, target, nil)
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, r)
			checkDownloadCache(t, rec, tc.status)

			wantHeaders := map[string]string{"Content-Range": ""}
			wantBody := ""
			if tc.status == http.StatusOK {
				wantHeaders["Content-Type"] = "application/json"
				wantHeaders["Content-Length"] = "21"
				if r.Method == http.MethodGet {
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
				if got := rec.Header().Get(name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if got := rec.Body.String(); got != wantBody {
				t.Errorf("body = %q, want %q", got, wantBody)
			}
		})
	}
}

func checkDownloadCache(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d", rec.Code, status)
	}
	want := map[string]string{
		"Cache-Control": "no-store", "Set-Cookie": "", "ETag": "", "Surrogate-Control": "",
	}
	if status == http.StatusOK || status == http.StatusNotModified {
		want["ETag"], want["Surrogate-Control"] = testDownloadETag, testSurrogate
	}
	for name, value := range want {
		if got := rec.Header().Get(name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
	}
}

func TestDownloadRepeatedIfNoneMatch(t *testing.T) {
	e := echo.New()
	z := &zoneData{Data: []byte(testDownloadBody), Serial: 1800000000}
	registerDownload(e, testDownloadOrigin, func() *zoneData { return z })
	r := httptest.NewRequest(http.MethodGet, testDownloadPath, nil)
	r.Header.Add("If-None-Match", `"other"`)
	r.Header.Add("If-None-Match", testDownloadETag)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, r)
	checkDownloadCache(t, rec, http.StatusNotModified)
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
	reg := prometheus.NewRegistry()
	ek, err := ekko.New("zonemanager", ekko.WithPrometheus(reg),
		ekko.WithEchoSetup(func(e *echo.Echo) error {
			registerDownload(e, testDownloadOrigin, func() *zoneData { return z })
			return nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	e, err := ek.SetupEcho()
	if err != nil {
		t.Fatal(err)
	}

	for _, status := range []int{http.StatusOK, http.StatusNotModified} {
		r := httptest.NewRequest(http.MethodGet, testDownloadPath, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		if status == http.StatusNotModified {
			r.Header.Set("If-None-Match", testDownloadETag)
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		checkDownloadCache(t, rec, status)
		vary := strings.Join(rec.Header().Values("Vary"), ",")
		if !strings.EqualFold(strings.TrimSpace(vary), "Accept-Encoding") {
			t.Errorf("Vary = %q, want Accept-Encoding", vary)
		}
		if status == http.StatusNotModified {
			if rec.Body.Len() != 0 {
				t.Errorf("304 has a body: %q", rec.Body.String())
			}
			continue
		}
		if got := rec.Header().Get("Content-Encoding"); got != "gzip" {
			t.Fatalf("Content-Encoding = %q, want gzip", got)
		}
		reader, err := gzip.NewReader(rec.Body)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != data {
			t.Error("gunzipped response differs from the zone data")
		}
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() == "zonemanager_requests_total" {
			return
		}
	}
	t.Error("zonemanager_requests_total is missing from the registry")
}
