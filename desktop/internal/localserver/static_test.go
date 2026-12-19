package localserver

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestStaticSPAFallbackAndMissingAsset404(t *testing.T) {
	srv := startTestServer(t, Options{})
	get := func(path string) (int, string, http.Header) {
		t.Helper()
		res, err := http.Get(srv.URL() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body), res.Header
	}

	if status, body, _ := get("assets/app.js"); status != 200 || !strings.Contains(body, "console.log('pikpak')") {
		t.Fatalf("asset status=%d body=%q", status, body)
	}
	if status, _, _ := get("missing.js"); status != http.StatusNotFound {
		t.Fatalf("missing asset status=%d", status)
	}
	status, body, hdr := get("files")
	if status != 200 || !strings.Contains(body, "__PIKPAK_DESKTOP__") || !strings.Contains(body, "2.8.0") || !strings.Contains(body, "<div id=\"root\">") {
		t.Fatalf("spa status=%d body=%q", status, body)
	}
	if hdr.Get("Content-Type") != "text/html; charset=utf-8" || hdr.Get("Cache-Control") != "no-store" {
		t.Fatalf("spa headers=%v", hdr)
	}
	if status, _, _ := get("__client/unknown"); status != http.StatusNotFound {
		t.Fatalf("unknown client endpoint status=%d", status)
	}
}

func TestStaticIndexInjectsDesktopPlatform(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		srv := startTestServer(t, Options{Platform: platform})
		res, err := http.Get(srv.URL())
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		want := `window.__PIKPAK_PLATFORM__="` + platform + `";`
		if res.StatusCode != 200 || !strings.Contains(string(body), want) {
			t.Fatalf("platform=%s status=%d body=%q", platform, res.StatusCode, body)
		}
	}
}
