#!/bin/sh
# Write docs/THIRD_PARTY_NOTICES.md: the license of every module compiled into
# spoondrive and of Go itself. The release archives and packages carry it. Run
# it after changing dependencies:
#
#   make notices
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

# Only what is linked into the binary is distributed with it, not every module
# go.mod names, so the list comes from the binary itself.
for os in linux windows; do
  CGO_ENABLED=0 GOOS=$os GOARCH=amd64 go build -trimpath -o "$tmp/$os" ./cmd/spoondrive
  go version -m "$tmp/$os"
done | awk '$1 == "dep" { print $2, $3 }' | sort -u >"$tmp/deps"

# license_file prints the license file of the module in directory $1.
license_file() {
  for name in LICENSE LICENSE.txt LICENSE.md COPYING LICENCE; do
    if [ -f "$1/$name" ]; then
      echo "$1/$name"
      return 0
    fi
  done
  return 1
}

# kind names the license in file $1 from words every copy of it carries.
kind() {
  if grep -q "Apache License" "$1"; then
    echo "Apache-2.0"
  elif grep -q "Permission is hereby granted, free of charge" "$1"; then
    echo "MIT"
  elif grep -q "Neither the name" "$1"; then
    echo "BSD-3-Clause"
  elif grep -q "Redistribution and use in source and binary forms" "$1"; then
    echo "BSD-2-Clause"
  else
    echo "see the text below"
  fi
}

# The Go that the releases are built with, from go.mod's toolchain line, not the
# one this machine has: the file must read the same wherever it is generated. The
# build checks that its Go is not older.
gover=$(awk '$1 == "toolchain" { sub(/^go/, "", $2); print $2 }' go.mod)
gover=${gover:-$(awk '$1 == "go" { print $2 }' go.mod)}

out="$tmp/notices.md"
{
  echo "# Third-party notices"
  echo
  echo "spoondrive's own code is under the MIT License ([LICENSE](../LICENSE)). The program is built from the Go modules and"
  echo "the Go standard library below. Their licenses follow. \`scripts/third-party-notices.sh\` writes this file from what the"
  echo "program is built from (\`make notices\`)."
  echo
  echo "| Component | Version | License | Source |"
  echo "|:---|:---:|:---:|:---|"
  while read -r mod ver; do
    dir=$(go list -m -f '{{.Dir}}' "$mod")
    # A module without a license file must not go unnoticed.
    file=$(license_file "$dir") || { echo "no license file in $mod" >&2; exit 1; }
    echo "| \`$mod\` | $ver | $(kind "$file") | https://pkg.go.dev/$mod |"
  done <"$tmp/deps"
  # Beside the program in the archives for Windows, as its author built it.
  echo "| WinFsp - Windows File System Proxy, Copyright (C) Bill Zissimopoulos | $(sed -n 's/^name=winfsp-\(.*\)\.msi$/\1/p' scripts/windows-resources.sh) | GPL-3.0 with an exception for free software: [the text](../packaging/windows/WinFsp-License.txt) | https://github.com/winfsp/winfsp |"
  echo "| Go standard library | $gover | $(kind "$(go env GOROOT)/LICENSE") | https://go.dev |"
  while read -r mod ver; do
    dir=$(go list -m -f '{{.Dir}}' "$mod")
    file=$(license_file "$dir")
    echo
    echo "## $mod $ver"
    echo
    echo '```text'
    cat "$file"
    echo '```'
  done <"$tmp/deps"
  echo
  echo "## Go standard library"
  echo
  echo '```text'
  cat "$(go env GOROOT)/LICENSE"
  echo '```'
} >"$out"
mv "$out" docs/THIRD_PARTY_NOTICES.md
echo "wrote docs/THIRD_PARTY_NOTICES.md ($(wc -l <"$tmp/deps" | tr -d ' ') modules)"
