package localserver

import "testing"

func TestNormalizeServerURL(t *testing.T) {
	ok := map[string]string{
		"http://192.168.1.10:8788":    "http://192.168.1.10:8788",
		"https://pikpak.example.com/": "https://pikpak.example.com",
		" http://nas:8788/pk/ ":       "http://nas:8788/pk",
		"https://nas.example.com/a/b": "https://nas.example.com/a/b",
	}
	for in, want := range ok {
		got, err := normalizeServerURL(in)
		if err != nil || got != want {
			t.Fatalf("normalize(%q)=%q,%v want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "ftp://nas:8788", "http://u:p@nas:8788", "http://nas:8788?x=1", "http://nas:8788/#/files", "http://nas:8788/a/../b", "nas:8788"} {
		if _, err := normalizeServerURL(bad); err == nil {
			t.Fatalf("normalize(%q) should fail", bad)
		}
	}
}
