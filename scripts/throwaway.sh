#!/bin/sh
# Run a command on a copy of this repository, in a container that is gone after. For everything
# that deletes files or mounts something: a fault then reaches the copy and nothing else.
#
#   scripts/throwaway.sh                         all tests
#   scripts/throwaway.sh go test ./internal/...  any other command
#   ROOT=1 scripts/throwaway.sh                  the same as root; otherwise as an ordinary user
#
# The container gets no folder of this machine, not even to read, and no network. Mounting needs
# /dev/fuse and the right to mount, which reach no further than the container's own files.
# What Go fetched and built stays in the volumes spoondrive-go-mod and spoondrive-go-cache-*. root
# has a cache of its own, because an ordinary user could not read what it leaves there.
set -eu
cd "$(dirname "$0")/.."
version=$(sed -n 's/^toolchain go//p' go.mod)
image=${IMAGE:-spoondrive-test:$version}
# Those of the commands wait for real drives. With four processors they need about 15 minutes, and go test gives up after ten by itself.
[ $# -gt 0 ] || set -- go test -race -count=1 -timeout 35m ./...
if [ -z "${IMAGE-}" ]; then
  # Built once, and found again after that.
  docker build -q -t "$image" - >/dev/null <<EOF
FROM golang:$version-bookworm
RUN apt-get update -qq && apt-get install -y -qq fuse3 man-db file rsync zip unzip >/dev/null && rm -rf /var/lib/apt/lists/*
RUN useradd -m -u 1000 minji && mkdir -p /home/minji/go/pkg/mod /home/minji/.cache && chown -R minji /home/minji
EOF
fi
user=minji
[ -z "${ROOT-}" ] || user=root
home=/home/minji
files=$(mktemp)
trap 'rm -f "$files"' EXIT
# The files as they are now, also those not yet added. What was deleted and not yet committed is
# left out.
git ls-files -co --exclude-standard | while IFS= read -r f; do [ ! -e "$f" ] || printf '%s\n' "$f"; done > "$files"
# The only step with a network. It fetches what go.mod names and runs nothing of this repository.
tar -c go.mod go.sum | docker run --rm -i --user minji -v spoondrive-go-mod:$home/go/pkg/mod -e GOPATH=$home/go "$image" \
  sh -c 'mkdir /tmp/m && cd /tmp/m && tar -x && go mod download'
# Ubuntu 25.04 and later have a rule for fusermount3 that reaches into containers. It lets the program into
# folders of other people by one right only, and Docker does not give that one by itself.
more=
[ ! -e /etc/apparmor.d/fusermount3 ] || more=--cap-add=DAC_READ_SEARCH
# All tests together take up to 9 GB with the race detector. At its limit a container gets less room for what is on
# its way in connections, and tests of slow servers fail then.
tar -c -T "$files" | docker run --rm -i --user "$user" --network none --memory 12g --pids-limit 4096 \
  --cap-add SYS_ADMIN $more --device /dev/fuse --security-opt apparmor=unconfined \
  -v spoondrive-go-mod:$home/go/pkg/mod -v spoondrive-go-cache-$user:$home/.cache \
  -e GOPATH=$home/go -e GOCACHE=$home/.cache/go-build -e GOFLAGS=-buildvcs=false -e SPOONDRIVE_THROWAWAY=1 "$image" \
  sh -c 'mkdir /tmp/src && cd /tmp/src && tar -x && exec "$@"' sh "$@"
