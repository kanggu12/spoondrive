#!/bin/sh
# Install the packages of a release build, each on the systems that it is for, start the drive, and
# remove them again. Every system is a container that is gone after.
#
#   scripts/packages.sh dist
set -eu
dir=${1:?usage: scripts/packages.sh FOLDER}
cd "$dir"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
case "$(uname -m)" in
  aarch64 | arm64) machine=arm64 ;;
  *) machine=x64 ;;
esac

# See throwaway.sh. Fedora makes home folders that only their owner can enter.
more=
[ ! -e /etc/apparmor.d/fusermount3 ] || more=--cap-add=DAC_READ_SEARCH

# try IMAGE ENDING INSTALL REMOVE
try() {
  file=$(ls spoondrive-*-linux-"$machine"."$2")
  said=$work/$(echo "$1" | tr / -)
  if tar -c "$file" | docker run --rm -i --device /dev/fuse --cap-add SYS_ADMIN $more --security-opt apparmor=unconfined "$1" sh -c '
    set -eu
    cd /tmp && tar -x
    eval "$1" >/tmp/said 2>&1 || { tail -20 /tmp/said; exit 1; }
    spoondrive version
    command -v fusermount3 >/dev/null
    # The manual page is not looked for, because small images leave all of them out.
    [ -s /usr/share/fish/vendor_completions.d/spoondrive.fish ]
    ls /usr/share/zsh/*/_spoondrive >/dev/null
    # An ordinary user, whom fusermount3 lets mount.
    (useradd -m minji || adduser -D minji) >/dev/null 2>&1
    su minji -c "spoondrive up && spoondrive status --up && spoondrive down"
    eval "$2" >/tmp/said 2>&1 || { tail -20 /tmp/said; exit 1; }
    if ls /usr/bin/spoondrive 2>/dev/null; then echo "it is still there"; exit 1; fi
  ' sh "$3 ./$file" "$4" >"$said" 2>&1; then
    echo "ok      $1"
  else
    echo "FAILED  $1"
    sed 's/^/  /' "$said"
    return 1
  fi
}

pids=
for one in \
  "debian:13|deb|apt-get update -qq && apt-get install -y|apt-get remove -y spoondrive" \
  "ubuntu:24.04|deb|apt-get update -qq && apt-get install -y|apt-get remove -y spoondrive" \
  "fedora:43|rpm|dnf install -y util-linux|dnf remove -y spoondrive" \
  "rockylinux/rockylinux:10|rpm|dnf install -y|dnf remove -y spoondrive" \
  "opensuse/tumbleweed|rpm|zypper -n install --allow-unsigned-rpm|zypper -n remove spoondrive" \
  "alpine:3.23|apk|apk add --allow-untrusted|apk del spoondrive" \
  "archlinux:latest|pkg.tar.zst|pacman -Sy --noconfirm fuse3 \&\& pacman -U --noconfirm|pacman -R --noconfirm spoondrive"; do
  # There is no image of Arch for arm64.
  case "$machine $one" in "arm64 archlinux"*) continue ;; esac
  image=${one%%|*} rest=${one#*|}
  ending=${rest%%|*} rest=${rest#*|}
  try "$image" "$ending" "$(echo "${rest%%|*}" | sed 's/\\&/\&/g')" "${rest#*|}" &
  pids="$pids $!"
done
bad=0
for pid in $pids; do wait "$pid" || bad=1; done
exit $bad
