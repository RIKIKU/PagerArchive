package acceptance

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/RIKIKU/PagerArchive/internal/server"
	"github.com/RIKIKU/PagerArchive/internal/stations"
)

// A185 (R35k, ADR 0062), the API's half, with made-up stations: the map's
// Stations layer gets every station, with its name, from
// GET /api/v1/map/stations, kept and checked as an areas layer's outlines
// are; only for those signed in; and with no stations file there's no such
// layer. The browser's half is in web/tests/e2e.spec.ts.
func TestA185StationsLayer(t *testing.T) {
	e := setup(t)
	get := func(path string, header map[string]string, signedIn bool) (*http.Response, []byte) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, e.url+path, nil)
		if signedIn {
			req.AddCookie(e.user.cookie)
		}
		for k, v := range header {
			req.Header.Set(k, v)
		}
		// The transport would gunzip it itself, and hide the header.
		resp, err := (&http.Transport{DisableCompression: true}).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp, body
	}

	// No stations: meta names none, and there's no layer to ask for.
	var meta server.Meta
	e.user.call(http.MethodGet, "/api/v1/meta", nil, &meta)
	if meta.Stations != nil {
		t.Fatalf("no stations: meta %+v", meta.Stations)
	}
	if resp, _ := get("/api/v1/map/stations", nil, true); resp.StatusCode != http.StatusNotFound {
		t.Errorf("no stations: %d, want 404", resp.StatusCode)
	}

	f := &stations.File{Stations: []stations.Station{{Name: "Example Hill", Lon: -140.87, Lat: -34.834}, {Name: "Vale & Ridge", Lon: -140.855, Lat: -34.829}}}
	e.srv.Stations = stations.NewMatcher(f, nil, "Example stations, made up")
	e.user.call(http.MethodGet, "/api/v1/meta", nil, &meta)
	if meta.Stations == nil || meta.Stations.Count != 2 || len(meta.Stations.Version) != 16 {
		t.Fatalf("meta: %+v", meta.Stations)
	}
	path := "/api/v1/map/stations"
	resp, body := get(path+"?v="+meta.Stations.Version, map[string]string{"Accept-Encoding": "gzip"}, true)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "gzip" || resp.Header.Get("Cache-Control") != "private, max-age=31536000, immutable" ||
		resp.Header.Get("Content-Type") != "application/geo+json" {
		t.Fatalf("the stations: %d, headers %v", resp.StatusCode, resp.Header)
	}
	zr, err := gzip.NewReader(strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var fc struct {
		Type     string `json:"type"`
		Features []struct {
			Properties struct {
				Name string `json:"name"`
			} `json:"properties"`
			Geometry struct {
				Type        string    `json:"type"`
				Coordinates []float64 `json:"coordinates"`
			} `json:"geometry"`
		} `json:"features"`
	}
	if err := json.Unmarshal(plain, &fc); err != nil {
		t.Fatal(err)
	}
	if fc.Type != "FeatureCollection" || len(fc.Features) != 2 {
		t.Fatalf("the stations: %s", plain)
	}
	for i, s := range f.Stations {
		g := fc.Features[i]
		if g.Properties.Name != s.Name || g.Geometry.Type != "Point" || len(g.Geometry.Coordinates) != 2 || g.Geometry.Coordinates[0] != s.Lon || g.Geometry.Coordinates[1] != s.Lat {
			t.Errorf("station %d: %+v, want %+v", i, g, s)
		}
	}
	if resp, _ := get(path+"?v="+meta.Stations.Version, map[string]string{"If-None-Match": resp.Header.Get("ETag")}, true); resp.StatusCode != http.StatusNotModified {
		t.Errorf("asked again with its ETag: %d, want 304", resp.StatusCode)
	}
	if resp, body := get(path, nil, true); resp.StatusCode != http.StatusOK || resp.Header.Get("Cache-Control") != "private, no-cache" || resp.Header.Get("Content-Encoding") != "" || string(body) != string(plain) {
		t.Errorf("without its version: %d %q %q", resp.StatusCode, resp.Header.Get("Cache-Control"), resp.Header.Get("Content-Encoding"))
	}
	// Only for those signed in, like the rest of the map.
	if resp, _ := get(path, nil, false); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("signed out: %d, want 401", resp.StatusCode)
	}
	// R70: the log names no station.
	if strings.Contains(e.logs.String(), "Example Hill") || strings.Contains(e.logs.String(), "Vale & Ridge") {
		t.Error("the log names a station")
	}
}
