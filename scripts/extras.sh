#!/bin/sh
# Write the manual page and the completions, as the program itself has them. goreleaser runs it
# before a build (.github/goreleaser.yaml):
#
#   scripts/extras.sh 0.1.0 2027-01-01T00:00:00Z build/extras
set -eu
cd "$(dirname "$0")/.."
version=$1
day=$(printf %.10s "$2")
out=$3
v=github.com/kanggu12/spoondrive/internal/version
mkdir -p "$out"
CGO_ENABLED=0 go build -ldflags "-X $v.Version=$version -X $v.Date=$day" -o "$out/.program" ./cmd/spoondrive
trap 'rm -f "$out/.program"' EXIT
# Without a time in it the same source gives the same file.
"$out/.program" __man | gzip -9n >"$out/spoondrive.1.gz"
"$out/.program" completion bash >"$out/spoondrive.bash"
"$out/.program" completion fish >"$out/spoondrive.fish"
# zsh finds a completion by the name of its file.
"$out/.program" completion zsh >"$out/_spoondrive"
