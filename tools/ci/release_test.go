package ci

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

const fakeGH = `#!/usr/bin/env bash
set -euo pipefail
state="$FAKE_GH_STATE"
printf '%s\n' "$*" >> "$state/calls.log"
cmd="$1 $2"
case "$cmd" in
  "release view")
    if [[ -f "$state/release.exists" ]]; then
      if [[ " $* " == *" --json body "* ]]; then
        cat "$state/release.body" 2>/dev/null || true
      fi
      exit 0
    fi
    echo "release not found" >&2
    exit 1
    ;;
  "release create")
    if [[ -f "$state/create_race" ]]; then
      rm -f "$state/create_race"
      printf 'Auto-generated notes\n' > "$state/release.body"
      touch "$state/release.exists"
      echo "HTTP 422: Validation Failed (already_exists)" >&2
      exit 1
    fi
    if [[ -f "$state/create_fail_remaining" ]]; then
      n="$(cat "$state/create_fail_remaining")"
      if [[ "$n" -gt 0 ]]; then
        echo $((n - 1)) > "$state/create_fail_remaining"
        echo "HTTP 500: transient" >&2
        exit 1
      fi
    fi
    printf 'Auto-generated notes\n' > "$state/release.body"
    touch "$state/release.exists"
    exit 0
    ;;
  "release edit")
    # gh release edit <tag> --notes-file <file>
    for ((i=1; i<=$#; i++)); do
      if [[ "${!i}" == "--notes-file" ]]; then
        j=$((i+1))
        cp "${!j}" "$state/release.body"
        exit 0
      fi
    done
    echo "missing --notes-file" >&2
    exit 2
    ;;
  "release upload")
    exit 0
    ;;
esac
echo "unexpected gh call: $*" >&2
exit 2
`

type releaseEnv struct {
	t      *testing.T
	root   string
	state  string
	binDir string
}

func newReleaseEnv(t *testing.T) *releaseEnv {
	t.Helper()
	root := repoRoot(t)
	state := t.TempDir()
	binDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(binDir, "gh"), []byte(fakeGH), 0o755); err != nil {
		t.Fatal(err)
	}
	return &releaseEnv{t: t, root: root, state: state, binDir: binDir}
}

func (e *releaseEnv) run(args ...string) (string, error) {
	e.t.Helper()
	cmd := exec.Command("bash", append([]string{filepath.Join(e.root, "scripts", "ci", "release.sh")}, args...)...)
	cmd.Env = append(os.Environ(),
		"PATH="+e.binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_GH_STATE="+e.state,
		"RELEASE_RETRY_DELAY=0",
	)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e *releaseEnv) writeFile(name, content string) string {
	e.t.Helper()
	path := filepath.Join(e.state, name)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	return path
}

func (e *releaseEnv) readFile(name string) string {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.state, name))
	if err != nil {
		return ""
	}
	return string(raw)
}

func TestReleaseEnsureCreatesAndAppendsNotes(t *testing.T) {
	env := newReleaseEnv(t)
	notes := env.writeFile("notes.md", "<!-- marker-desktop -->\nDesktop section\n")
	out, err := env.run("ensure", "v1.0.0", "PikPak 1.0.0", notes, "<!-- marker-desktop -->")
	if err != nil {
		t.Fatalf("ensure failed: %v\n%s", err, out)
	}
	body := env.readFile("release.body")
	if !strings.Contains(body, "Auto-generated notes") || !strings.Contains(body, "<!-- marker-desktop -->") || !strings.Contains(body, "Desktop section") {
		t.Fatalf("body=%q", body)
	}
	if !strings.Contains(env.readFile("calls.log"), "release create v1.0.0 --title PikPak 1.0.0 --generate-notes") {
		t.Fatalf("calls=%q", env.readFile("calls.log"))
	}
}

func TestReleaseEnsurePreservesExistingNotesAndIsIdempotent(t *testing.T) {
	env := newReleaseEnv(t)
	env.writeFile("release.exists", "")
	env.writeFile("release.body", "PikPak for fnOS 1.0.0\n<!-- marker-fpk -->\ninstall notes\n")
	notes := env.writeFile("notes.md", "<!-- marker-desktop -->\nDesktop section\n")
	for i := 0; i < 2; i++ {
		out, err := env.run("ensure", "v1.0.0", "PikPak 1.0.0", notes, "<!-- marker-desktop -->")
		if err != nil {
			t.Fatalf("ensure %d failed: %v\n%s", i, err, out)
		}
	}
	body := env.readFile("release.body")
	if !strings.Contains(body, "install notes") || !strings.Contains(body, "<!-- marker-fpk -->") {
		t.Fatalf("existing notes lost: %q", body)
	}
	if strings.Count(body, "<!-- marker-desktop -->") != 1 || strings.Count(body, "Desktop section") != 1 {
		t.Fatalf("section appended more than once: %q", body)
	}
	if strings.Contains(env.readFile("calls.log"), "release create") {
		t.Fatalf("create called for existing release: %q", env.readFile("calls.log"))
	}
}

func TestReleaseEnsureHandlesConcurrentCreate(t *testing.T) {
	env := newReleaseEnv(t)
	env.writeFile("create_race", "")
	notes := env.writeFile("notes.md", "<!-- marker-desktop -->\nDesktop section\n")
	out, err := env.run("ensure", "v1.0.0", "PikPak 1.0.0", notes, "<!-- marker-desktop -->")
	if err != nil {
		t.Fatalf("ensure failed: %v\n%s", err, out)
	}
	body := env.readFile("release.body")
	if !strings.Contains(body, "Auto-generated notes") || !strings.Contains(body, "Desktop section") {
		t.Fatalf("body=%q", body)
	}
}

func TestReleaseEnsureRetriesTransientCreateFailure(t *testing.T) {
	env := newReleaseEnv(t)
	env.writeFile("create_fail_remaining", "1")
	notes := env.writeFile("notes.md", "<!-- marker-desktop -->\nDesktop section\n")
	out, err := env.run("ensure", "v1.0.0", "PikPak 1.0.0", notes, "<!-- marker-desktop -->")
	if err != nil {
		t.Fatalf("ensure failed: %v\n%s", err, out)
	}
	calls := env.readFile("calls.log")
	if strings.Count(calls, "release create") != 2 {
		t.Fatalf("create attempts=%d calls=%q", strings.Count(calls, "release create"), calls)
	}
}

func TestReleaseUploadClobbers(t *testing.T) {
	env := newReleaseEnv(t)
	out, err := env.run("upload", "v1.0.0", "dist/a.dmg", "dist/b.zip")
	if err != nil {
		t.Fatalf("upload failed: %v\n%s", err, out)
	}
	calls := env.readFile("calls.log")
	if !strings.Contains(calls, "release upload v1.0.0 dist/a.dmg dist/b.zip --clobber") {
		t.Fatalf("calls=%q", calls)
	}
}