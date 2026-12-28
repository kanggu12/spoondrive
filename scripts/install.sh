#!/bin/sh
# Install spoondrive on Linux from a GitHub release. Each release carries this script with the
# release written in here and below, and installs that release for the machine it runs on:
#
#   curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/vX.Y.Z/spoondrive-X.Y.Z-linux-installer.sh | sh
#
# Settings, all optional:
#   SPOONDRIVE_VERSION   release to install (default: the one this script came with; this copy in
#                        the repository installs the latest)
#   SPOONDRIVE_BIN_DIR   where the program goes (default: ~/.local/bin)
#   SPOONDRIVE_BASE_URL  where releases are downloaded from (mirrors, tests)
#   SPOONDRIVE_SETUP     "no" ends after the installation, and does not go on with the sign-in
set -eu

# The release this script installs. scripts/installers.sh writes it into the copy each release
# carries; empty here, so a run from the repository installs the latest.
release=""

repo=kanggu12/spoondrive
base=${SPOONDRIVE_BASE_URL:-https://github.com/$repo/releases/download}
# From GitHub, HTTPS only, redirects too, and TLS 1.2 or newer: a downgrade on the way cannot hand
# over another program with its own checksums. A mirror named in SPOONDRIVE_BASE_URL is taken as given.
secure="--proto =https --proto-redir =https --tlsv1.2"
[ -n "${SPOONDRIVE_BASE_URL:-}" ] && from="" || from=$secure

say() { printf '%s\n' "$*"; }
# At a terminal the lines stand where those of the program do, and what is done has a mark.
in="" mark=""
if [ -t 1 ] && [ "${TERM:-dumb}" != dumb ]; then
  case "${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in
    *[Uu][Tt][Ff]*) mark=✓ ;;
    *) mark=+ ;;
  esac
  [ -n "${NO_COLOR:-}" ] || mark=$(printf '\033[32m%s\033[0m' "$mark")
  in="  " mark="  $mark "
fi
fail() {
  printf 'spoondrive install: %s\n' "$*" >&2
  exit 1
}
[ -n "${HOME:-}" ] || fail "HOME is not set"
bin_dir=${SPOONDRIVE_BIN_DIR:-$HOME/.local/bin}
share=${XDG_DATA_HOME:-$HOME/.local/share}

# The words are those of the release's file names: x64 for what uname -m calls x86_64.
[ "$(uname -s)" = Linux ] || fail "there is no release for $(uname -s) yet"
case "$(uname -m)" in
  x86_64 | amd64) arch=x64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) fail "there is no release for $(uname -m)" ;;
esac
command -v curl >/dev/null 2>&1 || fail "curl is needed"
command -v tar >/dev/null 2>&1 || fail "tar is needed"

# The release asked for, else the one this script came with, else the latest.
version=${SPOONDRIVE_VERSION:-$release}
if [ -z "$version" ]; then
  # shellcheck disable=SC2086 # the options are words of their own
  url=$(curl $secure -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
    fail "could not find the latest release"
  # A release redirects to its tag. With none published yet, GitHub lands on the list instead.
  case "$url" in
    */releases/tag/?*) version=${url##*/} ;;
    *) fail "no release is published yet" ;;
  esac
fi
case "$version" in
  v*) ;;
  *) version=v$version ;;
esac

name="spoondrive-${version#v}-linux-$arch"
archive="$name.tar.gz"
sums="spoondrive-${version#v}-checksums.txt"
tmp=$(mktemp -d)
# The new program is written under this name first, beside the one it replaces.
new="$bin_dir/.spoondrive.$$"
# The download goes away however the script ends, and a program that is not whole.
trap 'rm -rf "$tmp"; rm -f "$new"' EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

say "${in}Downloading $archive"
# shellcheck disable=SC2086 # the options are words of their own
curl $from -fsSL "$base/$version/$archive" -o "$tmp/$archive" || fail "could not download $archive"
# shellcheck disable=SC2086
curl $from -fsSL "$base/$version/$sums" -o "$tmp/$sums" || fail "could not download $sums"

# Refuse a download whose checksum does not match the release's list.
want=$(grep " $archive\$" "$tmp/$sums" | cut -d' ' -f1)
[ -n "$want" ] || fail "$archive is not in $sums"
[ "$(sha256sum "$tmp/$archive" | cut -d' ' -f1)" = "$want" ] || fail "checksum mismatch for $archive"

tar -xzf "$tmp/$archive" -C "$tmp"
mkdir -p "$bin_dir"
# mv would put it into a folder of that name, and say nothing.
[ ! -d "$bin_dir/spoondrive" ] || fail "$bin_dir/spoondrive is a folder; set SPOONDRIVE_BIN_DIR to install somewhere else"
# On a full disk this fails, and the program that is there stays.
install -m 0755 "$tmp/$name/spoondrive" "$new" || fail "could not write to $bin_dir"
mv -f "$new" "$bin_dir/spoondrive" || fail "could not write $bin_dir/spoondrive"

# The manual page and the completions, where a person's own ones are looked for. The program works
# without them, so they stop nothing.
put() { mkdir -p "$2" && install -m 0644 "$tmp/$name/share/$1" "$2/$3"; }
put spoondrive.1.gz "$share/man/man1" spoondrive.1.gz || :
put spoondrive.bash "$share/bash-completion/completions" spoondrive || :
put spoondrive.fish "$share/fish/vendor_completions.d" spoondrive.fish || :
short=$bin_dir/spoondrive
# With ~, as people write it.
case "$short" in
  "$HOME"/*) short="~${short#"$HOME"}" ;;
esac
say "${mark}Installed $short, version ${version#v}"

# The command that installs a package here, or nothing.
get() {
  for m in "apt-get:apt-get install" "dnf:dnf install" "zypper:zypper install" "pacman:pacman -S" "apk:apk add"; do
    if command -v "${m%%:*}" >/dev/null 2>&1; then
      echo "sudo ${m#*:} $1"
      return
    fi
  done
}
# any says whether one of these programs is there.
any() {
  for c in "$@"; do
    command -v "$c" >/dev/null 2>&1 && return
  done
  return 1
}

# in_path says whether this terminal finds the program by its name.
in_path() { case ":$PATH:" in *":$bin_dir:"*) ;; *) return 1 ;; esac }
by_name() {
  folder=$(printf %s "$bin_dir" | sed "s|^$HOME/|\$HOME/|")
  # Not set in cron, for example.
  shell=${SHELL:-}
  # The file that this shell reads at each start, so that it stays found.
  case "${shell##*/}" in
    bash) start=.bashrc ;;
    zsh) start=.zshrc ;;
    fish)
      say "  fish_add_path \"$folder\""
      return
      ;;
    *) start=.profile ;;
  esac
  say "  echo 'export PATH=\"$folder:\$PATH\"' >> ~/$start && . ~/$start"
}

# At a terminal it goes on by itself: the program signs in, and says what is missing. This script came
# through a pipe, so the keyboard is at /dev/tty.
if [ "${SPOONDRIVE_SETUP:-}" != no ] && [ -t 1 ] && (: </dev/tty) 2>/dev/null; then
  echo
  # Ctrl-C there ends the program, and not this script, which still has something to say.
  trap : INT
  "$bin_dir/spoondrive" </dev/tty || :
  if ! in_path; then
    echo
    say "To run spoondrive by its name, here and in every new terminal, run this once:"
    by_name
  fi
  exit
fi

# Without this helper only root can mount.
if ! any fusermount3 fusermount && [ "$(id -u)" != 0 ]; then
  say "It needs one more package: $(get fuse3)"
fi
# The sign-in opens a window of one of these. Windows has one always, and a server has no screen.
if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] && [ ! -e /proc/sys/fs/binfmt_misc/WSLInterop ] && [ ! -e /proc/sys/fs/binfmt_misc/WSLInterop-late ] &&
  ! any google-chrome-stable google-chrome microsoft-edge-stable microsoft-edge chromium chromium-browser brave-browser-stable brave-browser brave vivaldi-stable vivaldi; then
  browser=$(get chromium)
  # Ubuntu has it as a snap alone.
  grep -qs '^ID=ubuntu' /etc/os-release && browser="sudo snap install chromium"
  say "The sign-in needs Chrome, Edge, Chromium, Brave or Vivaldi: $browser"
fi
echo
if in_path; then
  say "Next: spoondrive"
else
  say "To run spoondrive by its name, here and in every new terminal, run this once:"
  by_name
  echo
  say "Next: $short"
fi
