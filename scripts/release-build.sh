#!/usr/bin/env bash
# Builds boxctl's release archives into dist/, for both the rolling edge
# build (.github/workflows/edge.yml) and tagged releases (release.yml), so
# the two can't drift apart. get.sh and get-edge.sh depend on what it
# makes; keep it the same:
#
#   dist/boxctl-<os>-<arch>.tar.gz   LICENSE, README.md, boxctl
#   dist/boxctl-windows-<arch>.zip   LICENSE, README.md, boxctl.exe
#   dist/checksums.txt              sha256sum's format, one line per archive
#
# for linux, darwin and windows, amd64 and arm64. The binary's `boxctl
# version` is v<version>-<commit>, built at the build's UTC time:
#
#   scripts/release-build.sh v0.6.1    a tagged release: v0.6.1-0dd521f
#   scripts/release-build.sh edge      the next patch after the latest
#                                      vX.Y.Z tag on HEAD: v0.6.1-edge-0dd521f
#
# Signing and publishing are the workflows' (gpg, gh release).
set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

targets="linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64"
out=dist

case "${1:-}" in
edge)
  latest=$(git tag --merged HEAD --list 'v*' --sort=-v:refname | grep -E '^v[0-9]+\.[0-9]+\.[0-9]+$' | head -1 || true)
  [[ "$latest" =~ ^v([0-9]+)\.([0-9]+)\.([0-9]+)$ ]] || { echo "no vX.Y.Z tag on HEAD to build edge from (fetch tags?)" >&2; exit 1; }
  version="v${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] + 1))-edge"
  ;;
v[0-9]*)
  version=$1
  ;;
*)
  echo "usage: $0 vX.Y.Z | edge" >&2
  exit 2
  ;;
esac
commit=$(git rev-parse HEAD | cut -c1-7)
built=$(date -u +%Y-%m-%dT%H:%M:%SZ)
ldflags="-w -s -X 'github.com/boxctl-io/boxctl-cli/cmd.Version=${version}-${commit}' -X 'github.com/boxctl-io/boxctl-cli/cmd.BuildTime=${built}'"
echo "building boxctl ${version}-${commit}"

rm -rf "$out"
mkdir -p "$out"
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

for target in $targets; do
  os=${target%/*} arch=${target#*/}
  name="boxctl-${os}-${arch}"
  bin=boxctl
  [ "$os" = windows ] && bin=boxctl.exe
  dir="$stage/$name"
  mkdir -p "$dir"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -ldflags "$ldflags" -o "$dir/$bin" .
  cp LICENSE README.md "$dir/"
  if [ "$os" = windows ]; then
    (cd "$dir" && zip -q -X "$OLDPWD/$out/$name.zip" LICENSE README.md "$bin")
  else
    tar -czf "$out/$name.tar.gz" -C "$dir" LICENSE README.md "$bin"
  fi
  echo "  $out/$name"
done

sha256() { if command -v sha256sum >/dev/null; then sha256sum "$@"; else shasum -a 256 "$@"; fi; }
(cd "$out" && sha256 ./*.tar.gz ./*.zip | sed 's|  \./|  |' > checksums.txt)
cat "$out/checksums.txt"
