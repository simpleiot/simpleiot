package api

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/simpleiot/simpleiot/ui"
)

// TestUIScriptHashes checks the policy the Svelte UI is served with allows
// the inline script that starts the app, since a browser refuses the
// script, and with it the whole UI, when the hash does not match.
func TestUIScriptHashes(t *testing.T) {
	build, err := fs.Sub(ui.Content, "build")
	if err != nil {
		t.Fatal(err)
	}
	page, err := fs.ReadFile(build, "index.html")
	if err != nil {
		t.Fatal(err)
	}

	// SvelteKit's fallback page has one inline script; any other would
	// also have to be allowed
	if n := len(regexp.MustCompile(`<script(?:\s[^>]*)?>`).FindAll(page, -1)); n != 1 {
		t.Fatalf("index.html has %v script tags, want the one that starts the app", n)
	}
	hashes := uiScriptHashes(page)
	if len(hashes) != 1 {
		t.Fatalf("found %v inline scripts, want 1", len(hashes))
	}

	rec := httptest.NewRecorder()
	newUIHandler(build, false).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self' "+hashes[0]+";") {
		t.Fatalf("policy %q does not allow %v", csp, hashes[0])
	}
}

func TestUIFallback(t *testing.T) {
	page := "<html><script>start()</script></html>"
	fsys := fstest.MapFS{
		"index.html":                {Data: []byte(page)},
		"siot-logo.svg":             {Data: []byte("<svg/>")},
		"_app/version.json":         {Data: []byte("{}")},
		"_app/immutable/entry/a.js": {Data: []byte("a()")},
	}
	app := &App{UIHandler: newUIHandler(fsys, false)}

	for _, c := range []struct {
		path   string
		status int
		body   string
		cache  string
	}{
		{"/", http.StatusOK, page, "no-cache"},
		{"/sign-in", http.StatusOK, page, "no-cache"},
		{"/nodes/abc-123", http.StatusOK, page, "no-cache"},
		{"/siot-logo.svg", http.StatusOK, "<svg/>", ""},
		{"/_app/version.json", http.StatusOK, "{}", ""},
		{"/_app/immutable/entry/a.js", http.StatusOK, "a()", "public, max-age=31536000, immutable"},
		{"/_app/immutable/entry/missing.js", http.StatusNotFound, "", ""},
	} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.path, nil))
		if rec.Code != c.status {
			t.Errorf("%v: status %v, want %v", c.path, rec.Code, c.status)
			continue
		}
		if c.body != "" && rec.Body.String() != c.body {
			t.Errorf("%v: body %q, want %q", c.path, rec.Body.String(), c.body)
		}
		if got := rec.Header().Get("Cache-Control"); got != c.cache {
			t.Errorf("%v: Cache-Control %q, want %q", c.path, got, c.cache)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, uiScriptHashes([]byte(page))[0]) {
			t.Errorf("%v: policy %q does not allow the page script", c.path, csp)
		}
	}

}

// TestUIManifest checks the built UI can be installed as an app: the page
// links its manifest, and the manifest and each icon it names are served as
// files of the right type rather than as the app's fallback page.
func TestUIManifest(t *testing.T) {
	build, err := fs.Sub(ui.Content, "build")
	if err != nil {
		t.Fatal(err)
	}
	h := newUIHandler(build, false)
	get := func(p string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		return rec
	}

	if !strings.Contains(get("/").Body.String(), `<link rel="manifest" href="/manifest.json"`) {
		t.Fatal("index.html does not link the manifest")
	}

	rec := get("/manifest.json")
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("manifest served as %q", ct)
	}
	var m struct {
		Display string `json:"display"`
		Icons   []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.Display != "standalone" {
		t.Errorf("display is %q, want standalone", m.Display)
	}

	// Chrome installs an app only with 192 and 512 pixel icons
	sizes := map[string]bool{}
	for _, i := range m.Icons {
		sizes[i.Sizes] = true
		icon := get(i.Src)
		if icon.Code != http.StatusOK || icon.Header().Get("Content-Type") != i.Type {
			t.Errorf("%v: status %v, type %q, want %v", i.Src, icon.Code,
				icon.Header().Get("Content-Type"), i.Type)
		}
	}
	for _, s := range []string{"192x192", "512x512"} {
		if !sizes[s] {
			t.Errorf("no %v icon", s)
		}
	}
}
