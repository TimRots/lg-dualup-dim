#!/usr/bin/env bash
# Build the release files into dist/ from a clean, tagged checkout:
# static Linux binaries, the GNOME extension zip and SHA256SUMS.
set -euo pipefail
cd "$(dirname "$0")/.."

ext=gnome-extension/lgdim@lgdim.local
die() { echo "dist: $*" >&2; exit 1; }

[[ -z "$(git status --porcelain)" ]] || die "the working tree has uncommitted changes"
tag="$(git describe --tags --exact-match 2>/dev/null)" || die "HEAD has no tag"
name="$(sed -n 's/.*"version-name": *"\([^"]*\)".*/\1/p' "$ext/metadata.json")"
[[ "$tag" == "v$name" ]] || die "tag $tag does not match version-name $name in metadata.json"

out="$PWD/dist"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
mkdir -p "$out"
rm -f "$out"/lgdim_* "$out/SHA256SUMS"
mtime="$(git log -1 --format=%cI)"

# Both licenses require their text to go along with a binary.
{
  for mod in github.com/godbus/dbus/v5 golang.org/x/sys; do
    printf '%s\n\n' "==== $mod ===="
    cat "$(go list -m -f '{{.Dir}}' "$mod")/LICENSE"
    echo
  done
  printf '%s\n\n' "==== Go standard library and runtime ===="
  cat "$(go env GOROOT)/LICENSE"
} > "$work/THIRD_PARTY_LICENSES"

build() {
  local arch="$1" dir="lgdim_${tag}_linux_$1"
  mkdir "$work/$dir"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go build -trimpath \
    -ldflags "-s -w -X main.version=$tag" -o "$work/$dir/lgdim" ./cmd/lgdim
  install -m644 LICENSE README.md contrib/70-lgdim.rules "$work/THIRD_PARTY_LICENSES" "$work/$dir/"
  tar -C "$work" --sort=name --owner=0 --group=0 --numeric-owner --mtime="$mtime" \
    -czf "$out/$dir.tar.gz" "$dir"
}
build amd64 & amd64=$!
build arm64 & arm64=$!
wait "$amd64"
wait "$arm64"

gnome-extensions pack --force --out-dir="$work" \
  --extra-source=stylesheet-dark.css --extra-source=stylesheet-light.css "$ext"
mv "$work/lgdim@lgdim.local.shell-extension.zip" "$out/lgdim_${tag}_gnome-extension.zip"

(cd "$out" && sha256sum lgdim_* > SHA256SUMS && cat SHA256SUMS)
