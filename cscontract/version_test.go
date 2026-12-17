package cscontract

import "testing"

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.8.0", "2.8.0", 0},
		{"v2.8.0", "2.8.0", 0},
		{"2.8.0-1", "2.8.0", 0},
		{"2.8.1", "2.8.0", 1},
		{"2.10.0", "2.9.9", 1},
		{"2.7.1", "2.8.0", -1},
		{"2.8", "2.8.0", 0},
		{"2.8.0", "2.8.0-2", 0},
	}
	for _, c := range cases {
		got, ok := CompareVersions(c.a, c.b)
		if !ok || got != c.want {
			t.Fatalf("CompareVersions(%q,%q) = %d,%v want %d,true", c.a, c.b, got, ok, c.want)
		}
	}
	for _, bad := range []string{"", "dev", "2", "2.x.0", "2.8.0.x"} {
		if _, ok := CompareVersions(bad, "2.8.0"); ok {
			t.Fatalf("CompareVersions(%q) should be invalid", bad)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	if !VersionAtLeast("2.8.0", "2.8.0") || !VersionAtLeast("v2.9.1", "2.8.0") {
		t.Fatal("expected true")
	}
	if VersionAtLeast("2.7.9", "2.8.0") || VersionAtLeast("", "2.8.0") || VersionAtLeast("dev", "2.8.0") {
		t.Fatal("expected false")
	}
}