#!/bin/sh
# Look that all that names the release names the newest one of CHANGELOG.md: the README, the guides
# whose commands fetch it, the badge, Compose and the Helm chart.
#
#   scripts/versions.sh             with every change
#   scripts/versions.sh vX.Y.Z      and it is that release, with its day: what the release workflow
#                                   asks of a tag before anything else
set -eu
cd "$(dirname "$0")/.."
wrong=0
bad() {
  echo "versions: $*" >&2
  wrong=1
}

version=$(sed -n 's/^## \[\([0-9][^]]*\)\].*/\1/p' CHANGELOG.md | head -n 1)
[ -n "$version" ] || { bad "CHANGELOG.md names no release"; exit 1; }

if [ $# -gt 0 ]; then
  # Nothing with a suffix: the documents and the chart are of releases alone.
  echo "$1" | grep -qxE 'v[0-9]+\.[0-9]+\.[0-9]+' || bad "$1 is not the tag of a release, which is like v1.2.3"
  [ "$1" = "v$version" ] || bad "the tag is $1, and the newest section of CHANGELOG.md is $version"
  grep -qxE "## \[$version\] - [0-9]{4}-[0-9]{2}-[0-9]{2}" CHANGELOG.md || bad "the section of $version in CHANGELOG.md has no day"
fi

# Without its link the heading of the section leads nowhere.
grep -qE "^\[$version\]: https://github\.com/kanggu12/spoondrive/.*v$version\$" CHANGELOG.md || bad "CHANGELOG.md has no link for $version at its end"

# others looks at a file: every number that a pattern finds in it, at %s, has to be this one.
number='[0-9]+\.[0-9]+\.[0-9]+'
others() {
  file=$1
  shift
  for pattern; do
    # shellcheck disable=SC2059 # the pattern has its place for the number
    any=$(printf "$pattern" "$number") this=$(printf "$pattern" "$(echo "$version" | sed 's/\./\\./g')")
    lines=$(grep -noE -e "$any" "$file" || true)
    # A pattern that finds nothing any more would look at nothing without a word.
    [ -n "$lines" ] || bad "$file has nothing like $pattern"
    lines=$(echo "$lines" | grep -vE -e ":$this\$" || true)
    [ -z "$lines" ] || bad "$file is of another release than $version: $lines"
  done
}
others README.md 'releases/download/v%s/' 'spoondrive-%s-' 'kanggu12/spoondrive/v%s/' 'alt="Release v%s"'
others docs/install.md 'releases/download/v%s/' 'spoondrive-%s-' 'kanggu12/spoondrive/v%s/'
others docs/containers.md 'kanggu12/spoondrive/v%s/' 'charts/spoondrive --version %s'
others docs/commands.md 'spoondrive %s'
others docs/api.md '"version": "%s"'
others docs/assets/badges/release.svg 'release: v%s'
others compose.yaml 'SPOONDRIVE_VERSION=%s'
others deploy/helm/spoondrive/Chart.yaml 'version: %s' 'appVersion: "%s"'
[ "$wrong" = 0 ] || exit 1
echo "versions: $version everywhere"
