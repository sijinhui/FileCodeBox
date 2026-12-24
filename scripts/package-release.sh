#!/usr/bin/env bash
# Run from the repository root after building the three Vue themes.
set -euo pipefail
version=$(tr -d '[:space:]' < VERSION)
[[ "$version" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
make check-themes
out=${1:-dist/release}
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -r -- "$work"' EXIT
go mod download
go mod verify
go list -m -f '{{if not .Main}}{{.Path}} {{.Dir}}{{end}}' all >"$work/modules"

# Include notices from the modules in go.mod and the matching OpenDAL library.
for target in linux-amd64 linux-arm64 darwin-arm64 windows-amd64; do
  os=${target%-*}
  arch=${target#*-}
  name="FileCodeBox-v${version}-$target"
  dir="$work/$name"
  mkdir "$dir"
  exe=filecodebox
  if [[ "$os" == windows ]]; then exe=filecodebox.exe; fi
  echo "Building $name"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags="-s -w" -o "$dir/$exe" ./cmd/server
  cp LICENSE GO-MIGRATION.md MEMORY.md readme.md readme_en.md "$dir/"
  mkdir "$dir/configs"
  cp configs/config.example.yaml "$dir/configs/"
  while read -r module path; do
    [[ -n "$path" ]] || continue
    if [[ "$module" == opendal.apache.org/go/artifacts/* && "$module" != */"$target" ]]; then continue; fi
    for notice in "$path"/LICENSE* "$path"/NOTICE* "$path"/COPYING* "$path"/THIRD_PARTY_LICENSES; do
      [[ -f "$notice" ]] || continue
      mkdir -p "$dir/licenses/$module"
      cp "$notice" "$dir/licenses/$module/"
    done
  done <"$work/modules"
  if [[ "$os" == windows ]]; then
    (cd "$work" && zip -qr "$out/$name.zip" "$name")
  else
    tar -czf "$out/$name.tar.gz" -C "$work" "$name"
  fi
done
(cd "$out" && shasum -a 256 FileCodeBox-*.tar.gz FileCodeBox-*.zip >SHA256SUMS && shasum -a 256 -c SHA256SUMS)
