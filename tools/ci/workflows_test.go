package ci

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func readRepoFile(t *testing.T, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(raw)
}

func TestWorkflowActionsArePinnedToSHAs(t *testing.T) {
	usesRE := regexp.MustCompile(`(?m)^\s*-?\s*uses:\s+(\S+)`)
	pinRE := regexp.MustCompile(`^[^@\s]+@[0-9a-f]{40}$`)
	for _, rel := range []string{".github/workflows/build-desktop.yml", ".github/workflows/build-fpk.yml"} {
		text := readRepoFile(t, rel)
		matches := usesRE.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			t.Fatalf("%s: no uses: entries found", rel)
		}
		for _, line := range strings.Split(text, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.Contains(trimmed, "uses:") {
				continue
			}
			if !strings.Contains(trimmed, "# v") {
				t.Errorf("%s: action line missing version comment: %s", rel, trimmed)
			}
			idx := strings.Index(trimmed, "uses:")
			ref := strings.Fields(trimmed[idx+len("uses:"):])[0]
			if !pinRE.MatchString(ref) {
				t.Errorf("%s: action not pinned to a 40-char SHA: %s", rel, ref)
			}
		}
	}
}

func TestWorkflowHardeningAndReleaseProtection(t *testing.T) {
	desktop := readRepoFile(t, ".github/workflows/build-desktop.yml")
	fpk := readRepoFile(t, ".github/workflows/build-fpk.yml")

	for name, text := range map[string]string{"build-desktop.yml": desktop, "build-fpk.yml": fpk} {
		if strings.Contains(text, "WAILS_VERSION") {
			t.Errorf("%s: unused WAILS_VERSION still present", name)
		}
		if !strings.Contains(text, "group: release-${{ github.ref_name }}") ||
			!strings.Contains(text, "cancel-in-progress: false") {
			t.Errorf("%s: missing shared release concurrency group", name)
		}
		if !strings.Contains(text, "scripts/ci/release.sh ensure") ||
			!strings.Contains(text, "scripts/ci/release.sh upload") {
			t.Errorf("%s: release steps must use scripts/ci/release.sh", name)
		}
		if strings.Contains(text, "gh release create") || strings.Contains(text, "gh release upload") {
			t.Errorf("%s: inline gh release commands bypass the idempotent helper", name)
		}
	}
	if strings.Contains(fpk, "softprops/action-gh-release") {
		t.Error("build-fpk.yml: softprops release action can overwrite release notes")
	}
	if !strings.Contains(desktop, "INPUT_VERSION: ${{ inputs.version }}") {
		t.Error("build-desktop.yml: workflow_dispatch version must be passed via env")
	}
	if strings.Contains(desktop, `"${{ inputs.version }}"`) {
		t.Error("build-desktop.yml: inputs.version must not be interpolated directly into shell")
	}
	if !strings.Contains(desktop, "pikpak-desktop-assets") || !strings.Contains(fpk, "pikpak-fnos-fpk") {
		t.Error("workflows must carry distinct release notes markers")
	}
	if strings.Contains(desktop, "macos-14") || !strings.Contains(desktop, "runs-on: macos-15") {
		t.Error("build-desktop.yml: GitHub retired macos-14; desktop-macos must use a supported runner label (macos-15)")
	}
	for _, want := range []string{
		"MACOSX_DEPLOYMENT_TARGET=13.0",
		`CGO_CFLAGS="-mmacosx-version-min=13.0"`,
		`CGO_LDFLAGS="-mmacosx-version-min=13.0"`,
		`[[ "$min_os" == "13.0" ]]`,
		`cp desktop/build/darwin/icons.icns "$stage/PikPak.app/Contents/Resources/icons.icns"`,
		`[[ -f "$stage/PikPak.app/Contents/Resources/icons.icns" ]]`,
	} {
		if !strings.Contains(desktop, want) {
			t.Errorf("build-desktop.yml: missing %q", want)
		}
	}
}

func TestDesktopMacOSMetadataAndIcon(t *testing.T) {
	plist := readRepoFile(t, "desktop/build/darwin/Info.plist")
	for _, want := range []string{
		"<key>CFBundleIdentifier</key>\n\t<string>top.hypnos.pikpak</string>",
		"<key>CFBundleIconFile</key>\n\t<string>icons</string>",
		"<key>LSMinimumSystemVersion</key>\n\t<string>13.0</string>",
		"<key>NSAllowsLocalNetworking</key>\n\t\t<true/>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("Info.plist missing %q", want)
		}
	}

	raw, err := os.ReadFile(filepath.Join(repoRoot(t), "desktop/build/darwin/icons.icns"))
	if err != nil {
		t.Fatalf("read icons.icns: %v", err)
	}
	if len(raw) < 8 || string(raw[:4]) != "icns" {
		t.Fatalf("icons.icns: bad magic")
	}
	if got := int(binary.BigEndian.Uint32(raw[4:8])); got != len(raw) {
		t.Fatalf("icons.icns: total length %d != file size %d", got, len(raw))
	}
	text := string(raw)
	for _, typ := range []string{"ic04", "ic05", "ic07", "ic09"} {
		if !strings.Contains(text, typ) {
			t.Errorf("icons.icns missing chunk %s", typ)
		}
	}
	if strings.Contains(text, "icp4") || strings.Contains(text, "icp5") {
		t.Error("icons.icns uses legacy PNG icp4/icp5 slots; macOS decodes 16/32px as raw ARGB (ic04/ic05)")
	}
	if !strings.Contains(text, "ARGB") {
		t.Error("icons.icns is missing the raw ARGB payload for 16/32px chunks")
	}
}

func TestDocsUseActualMinimumMacOSAndBuildFlow(t *testing.T) {
	docs := []string{
		"README.md",
		"desktop/README.md",
		"docs/desktop-client.md",
		"docs/cs-acceptance.md",
		"docs/cs-spike-report.md",
		"docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md",
		"docs/superpowers/plans/2026-12-17-cs-mode-desktop-client.md",
	}
	bad := regexp.MustCompile(`macOS 11|最低 macOS 11\.0|最低系统 11\.0|LSMinimumSystemVersion=11\.0|MACOSX_DEPLOYMENT_TARGET=11\.0|mmacosx-version-min=11\.0`)
	for _, rel := range docs {
		text := readRepoFile(t, rel)
		if bad.MatchString(text) {
			t.Errorf("%s still advertises macOS 11 compatibility", rel)
		}
	}
	for _, rel := range []string{
		"README.md",
		"desktop/README.md",
		"docs/desktop-client.md",
		"docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md",
	} {
		if !strings.Contains(readRepoFile(t, rel), "macOS 13") {
			t.Errorf("%s does not state the actual minimum macOS 13", rel)
		}
	}
	spec := readRepoFile(t, "docs/superpowers/specs/2026-12-17-cs-mode-desktop-client-design.md")
	for _, forbid := range []string{"安装 Wails v3 CLI", "gh release view || gh release create"} {
		if strings.Contains(spec, forbid) {
			t.Errorf("spec still describes outdated flow %q", forbid)
		}
	}
	for _, want := range []string{"scripts/ci/release.sh", "go build -tags production", "13.0"} {
		if !strings.Contains(spec, want) {
			t.Errorf("spec missing updated build/release detail %q", want)
		}
	}
}
