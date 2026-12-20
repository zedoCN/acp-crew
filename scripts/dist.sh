#!/usr/bin/env bash
# Run from a clean checkout of the release tag on macOS or Linux.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(git describe --tags --exact-match HEAD)
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1
if [[ -n $(git status --porcelain) ]]; then
  echo 'Release requires a clean checkout' >&2
  exit 1
fi

out="$PWD/dist/$version"
mkdir -p dist
mkdir "$out"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
for os in darwin linux windows; do
  for arch in amd64 arm64; do
    name="acp-crew_${version}_${os}_${arch}"
    bin=acp-crew
    if [[ $os == windows ]]; then bin=acp-crew.exe; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -X main.version=$version" -o "$tmp/$bin" .
    files=("$tmp/$bin" README.md README.zh-CN.md LICENSE SECURITY.md)
    if [[ $os == windows ]]; then
      zip -qj "$out/$name.zip" "${files[@]}"
    else
      COPYFILE_DISABLE=1 tar czf "$out/$name.tar.gz" "${files[@]:1}" -C "$tmp" "$bin"
    fi
  done
done
cd "$out"
shasum -a 256 ./*.tar.gz ./*.zip > SHA256SUMS
shasum -a 256 -c SHA256SUMS
