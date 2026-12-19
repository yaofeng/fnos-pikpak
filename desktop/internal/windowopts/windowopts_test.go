package windowopts

import "testing"

func TestMacTitlebarFor(t *testing.T) {
	if got := MacTitlebarFor("darwin"); got != TitlebarHiddenInsetUnified {
		t.Fatalf("darwin titlebar = %v, want hidden-inset-unified", got)
	}
	for _, goos := range []string{"windows", "linux"} {
		if got := MacTitlebarFor(goos); got != TitlebarDefault {
			t.Fatalf("%s titlebar = %v, want system default", goos, got)
		}
	}
}
