package cmd

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/labstack/echo/v5"
)

const downloadPrefix = "/downloads/v1/geodns/"

// registerDownload serves the last successful build for origin.
func registerDownload(e *echo.Echo, origin string, current func() *zoneData) {
	path := downloadPrefix + origin + ".json"
	e.Any("/downloads/*", func(c *echo.Context) error {
		r := c.Request()
		h := c.Response().Header()
		h.Set("Cache-Control", "no-store")

		switch {
		case r.URL.RawQuery != "" || r.URL.ForceQuery:
			return c.NoContent(http.StatusBadRequest)
		case r.URL.EscapedPath() != path:
			return c.NoContent(http.StatusNotFound)
		case r.Method != http.MethodGet && r.Method != http.MethodHead:
			h.Set("Allow", "GET, HEAD")
			return c.NoContent(http.StatusMethodNotAllowed)
		}

		z := current()
		if z == nil {
			return c.NoContent(http.StatusServiceUnavailable)
		}

		etag := `"` + origin + "-" + strconv.FormatInt(z.Serial, 10) + `"`
		// Gzip and identity share a serial but have different bytes.
		h.Set("ETag", "W/"+etag)
		h.Set("Surrogate-Control", "max-age=60, stale-while-revalidate=10, stale-if-error=43200")
		if etagMatch(strings.Join(r.Header.Values("If-None-Match"), ","), etag) {
			return c.NoContent(http.StatusNotModified)
		}

		h.Set("Content-Length", strconv.Itoa(len(z.Data)))
		// Let gzip select the same encoding for HEAD as for GET.
		// net/http suppresses the HEAD body on the wire.
		return c.Blob(http.StatusOK, "application/json", z.Data)
	})
}

// etagMatch compares If-None-Match values to a strong, quoted tag.
func etagMatch(header, etag string) bool {
	header = strings.Trim(header, " \t")
	if header == "*" {
		return true
	}

	matched := false
	for header != "" {
		// HTTP lists allow empty members. Commas inside a quoted tag
		// belong to the tag itself.
		if rest, ok := strings.CutPrefix(header, ","); ok {
			header = strings.TrimLeft(rest, " \t")
			continue
		}
		tag := strings.TrimPrefix(header, "W/")
		if !strings.HasPrefix(tag, `"`) {
			return false
		}
		opaque, rest, ok := strings.Cut(tag[1:], `"`)
		if !ok || strings.IndexFunc(opaque, func(r rune) bool {
			return r <= ' ' || r == 0x7f
		}) >= 0 {
			return false
		}
		matched = matched || tag[:len(opaque)+2] == etag
		header = strings.TrimLeft(rest, " \t")
		if header != "" && header[0] != ',' {
			return false
		}
	}
	return matched
}
