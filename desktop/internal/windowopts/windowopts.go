// Package windowopts selects per-platform window chrome without importing the
// Wails application package, so the choice can be unit-tested on any OS.
package windowopts

// Titlebar names the macOS title-bar preset the desktop window uses.
type Titlebar int

const (
	// TitlebarDefault keeps the native macOS title bar.
	TitlebarDefault Titlebar = iota
	// TitlebarHiddenInsetUnified hides the title bar, extends content under it,
	// and keeps the native traffic lights inset at the top-left.
	TitlebarHiddenInsetUnified
)

// MacTitlebarFor returns the title-bar preset for a build's GOOS. macOS hides
// the title bar so the React shell can draw the unified top bar beside the
// traffic lights; Windows keeps the standard system title bar.
func MacTitlebarFor(goos string) Titlebar {
	if goos == "darwin" {
		return TitlebarHiddenInsetUnified
	}
	return TitlebarDefault
}
