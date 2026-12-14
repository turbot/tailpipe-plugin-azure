#!/usr/bin/env bash
# Checks the plugin binaries a goreleaser build left in a dist folder, so a change that would ship a release the wrong way
# fails before it merges:
#   - every binary reports the Go version go.mod's `toolchain` line pins, never one the toolchain picked from the `go` line;
#   - every binary was built with cgo off;
#   - the Linux binaries (amd64 and arm64, both required) are statically linked, so they run on any Linux whatever its glibc.
# With --newest it also fails when the pinned version is not the newest patch of its Go line today. That check depends on
# go.dev's answer, so only the release gate runs it: a Go patch release must never turn an unrelated pull request red.
#
# Usage: check-release-build.sh [--newest] [dist-dir]     (run from the repo root; dist-dir defaults to dist)
set -euo pipefail

newest=0
if [ "${1:-}" = "--newest" ]; then newest=1; shift; fi
dist="${1:-dist}"
# GO_DL_URL is overridable so the check can be tried against a made-up answer.
dl_url="${GO_DL_URL:-https://go.dev/dl/?mode=json&include=all}"

fail=0
bad() { echo "FAIL: $*" >&2; fail=1; }

pinned="$(go mod edit -json | jq -r '.Toolchain // empty')"
if [ -z "$pinned" ]; then
  echo "FAIL: go.mod has no toolchain line, so the Go version of a release is not pinned" >&2
  exit 1
fi
echo "go.mod pins $pinned"

if [ "$newest" = 1 ]; then
  line="$(printf '%s' "$pinned" | sed -E 's/^(go[0-9]+\.[0-9]+)\..*$/\1/')"
  versions="$(curl -fsSL --retry 3 "$dl_url" | jq -r '.[].version')" || { echo "FAIL: could not read the Go releases from $dl_url" >&2; exit 1; }
  latest="$(printf '%s\n' "$versions" | grep -E "^${line//./\\.}\.[0-9]+$" | sort -V | tail -1 || true)"
  if [ -z "$latest" ]; then
    echo "FAIL: found no $line.x release at $dl_url" >&2
    exit 1
  fi
  echo "newest patch of $line is $latest"
  [ "$pinned" = "$latest" ] || bad "go.mod pins $pinned, but the newest patch of $line is $latest: update the toolchain line"
fi

bins=()
while IFS= read -r f; do bins+=("$f"); done < <(find "$dist" -type f -name '*.plugin' | sort)
if [ "${#bins[@]}" -eq 0 ]; then
  echo "FAIL: found no *.plugin binary under $dist" >&2
  exit 1
fi

seen=""
for bin in "${bins[@]}"; do
  info="$(go version -m "$bin")"
  goos="$(printf '%s\n' "$info" | awk '$1 == "build" && $2 ~ /^GOOS=/ { sub("GOOS=", "", $2); print $2 }')"
  goarch="$(printf '%s\n' "$info" | awk '$1 == "build" && $2 ~ /^GOARCH=/ { sub("GOARCH=", "", $2); print $2 }')"
  built="$(printf '%s\n' "$info" | head -1 | sed -E 's/^.*: (go[^ ]*)$/\1/')"
  cgo="$(printf '%s\n' "$info" | awk '$1 == "build" && $2 ~ /^CGO_ENABLED=/ { sub("CGO_ENABLED=", "", $2); print $2 }')"
  echo "$bin: $goos/$goarch, $built, CGO_ENABLED=$cgo"
  seen="$seen $goos/$goarch"
  [ "$built" = "$pinned" ] || bad "$bin was built with $built, not the pinned $pinned"
  [ "$cgo" = "0" ] || bad "$bin was built with CGO_ENABLED=${cgo:-unset}, not 0"
  if [ "$goos" = "linux" ]; then
    kind="$(file -b "$bin")"
    case "$kind" in
      *"statically linked"*|*"static-pie linked"*) ;;
      *) bad "$bin is not statically linked ($kind)" ;;
    esac
  fi
done

for want in linux/amd64 linux/arm64; do
  case " $seen " in *" $want "*) ;; *) bad "no $want binary under $dist" ;; esac
done

if [ "$fail" = 0 ]; then echo "OK: the release binaries are static, pure Go, and built with $pinned"; fi
exit "$fail"
