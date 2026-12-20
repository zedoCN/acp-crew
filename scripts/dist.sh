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
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Ship the license texts of the Go runtime and linked modules, including
# platform-specific dependencies. Do not put local module paths in archives.
for os in darwin linux windows; do
  CGO_ENABLED=0 GOOS="$os" GOARCH=amd64 go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' .
done | LC_ALL=C sort -u > "$tmp/modules"
{
  go env GOVERSION
  root=$(go env GOROOT)
  # Homebrew moves the license one level above libexec.
  if [[ ! -f "$root/LICENSE" && "$root" == */libexec ]]; then root="$root/.."; fi
  cat "$root/LICENSE"
  while read -r module revision dir; do
    printf '\n--- %s %s ---\n' "$module" "$revision"
    cat "$dir/LICENSE"
    if [[ -f "$dir/NOTICE" ]]; then cat "$dir/NOTICE"; fi
  done < "$tmp/modules"
} > "$tmp/THIRD_PARTY_NOTICES.txt"

mkdir "$out"
for os in darwin linux windows; do
  for arch in amd64 arm64; do
    name="acp-crew_${version}_${os}_${arch}"
    bin=acp-crew
    if [[ $os == windows ]]; then bin=acp-crew.exe; fi
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath \
      -ldflags "-s -w -X main.version=$version" -o "$tmp/$bin" .
    docs=(config.example.json README.md README.zh-CN.md LICENSE SECURITY.md)
    if [[ $os == windows ]]; then
      zip -qj "$out/$name.zip" "${docs[@]}" "$tmp/$bin" "$tmp/THIRD_PARTY_NOTICES.txt"
    else
      COPYFILE_DISABLE=1 tar czf "$out/$name.tar.gz" "${docs[@]}" -C "$tmp" "$bin" THIRD_PARTY_NOTICES.txt
    fi
  done
done
cd "$out"
shasum -a 256 ./*.tar.gz ./*.zip > SHA256SUMS
shasum -a 256 -c SHA256SUMS
