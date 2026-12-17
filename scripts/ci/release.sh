#!/usr/bin/env bash
# Idempotent GitHub Release helpers shared by build-fpk.yml and
# build-desktop.yml.
#
# Both workflows run for the same tag and may create a release concurrently.
# Each workflow owns a notes section identified by an HTML-comment marker:
#   - ensure: retries release creation; a 422 "already exists" race is treated
#     as success; the notes section is appended only when its marker is absent,
#     so neither workflow overwrites existing release notes or appends twice.
#   - upload: uploads assets, replacing same-named files only.
#
# The workflows share a release-<tag> concurrency group, so the read-modify-
# write of the notes body is serialized.
set -euo pipefail

usage() {
  cat >&2 <<'EOF'
usage: release.sh ensure <tag> <title> <notes-file> <marker>
       release.sh upload <tag> <file>...
EOF
}

cmd="${1:-}"
shift || true

case "$cmd" in
  ensure)
    if [[ $# -ne 4 ]]; then usage; exit 2; fi
    tag=$1
    title=$2
    notes_file=$3
    marker=$4
    if [[ ! -f "$notes_file" ]]; then
      echo "error: notes file not found: $notes_file" >&2
      exit 1
    fi
    if ! grep -qF -- "$marker" "$notes_file"; then
      echo "error: notes file $notes_file is missing marker $marker" >&2
      exit 1
    fi

    release_exists() {
      gh release view "$1" >/dev/null 2>&1
    }

    if ! release_exists "$tag"; then
      created=0
      for attempt in 1 2 3 4 5; do
        if gh release create "$tag" --title "$title" --generate-notes >/dev/null 2>&1; then
          created=1
          break
        fi
        # Another workflow may have created the release between view and create.
        if release_exists "$tag"; then
          echo "release $tag was created concurrently"
          created=1
          break
        fi
        echo "release create attempt $attempt for $tag failed; retrying" >&2
        sleep "${RELEASE_RETRY_DELAY:-$((attempt * 2))}"
      done
      if [[ $created -ne 1 ]] || ! release_exists "$tag"; then
        echo "error: could not create release $tag" >&2
        exit 1
      fi
    fi

    body="$(gh release view "$tag" --json body --jq .body 2>/dev/null || true)"
    if [[ "$body" != *"$marker"* ]]; then
      tmp="$(mktemp)"
      trap 'rm -f "$tmp"' EXIT
      if [[ -n "$body" ]]; then
        printf '%s\n\n' "$body" > "$tmp"
      fi
      cat "$notes_file" >> "$tmp"
      gh release edit "$tag" --notes-file "$tmp" >/dev/null
      rm -f "$tmp"
      trap - EXIT
      echo "appended release notes section ($marker) to $tag"
    else
      echo "release $tag notes already include $marker"
    fi
    ;;
  upload)
    if [[ $# -lt 2 ]]; then usage; exit 2; fi
    tag=$1
    shift
    gh release upload "$tag" "$@" --clobber
    ;;
  *)
    usage
    exit 2
    ;;
esac