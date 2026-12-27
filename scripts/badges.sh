#!/bin/sh
# Put the newest release of CHANGELOG.md into all that names one: the README's badge, the commands of
# the guides that fetch it, Compose and the Helm chart. Run it once the release has its section there:
#
#   make badges
#
# scripts/versions.sh looks at the same places, and the release workflow asks it.
set -eu
cd "$(dirname "$0")/.."

# "## [Unreleased]" has no digit after its bracket.
version=$(sed -n 's/^## \[\([0-9][^]]*\)\].*/\1/p' CHANGELOG.md | head -n 1)
[ -n "$version" ] || { echo "CHANGELOG.md names no release" >&2; exit 1; }
n='[0-9]+\.[0-9]+\.[0-9]+'

# The addresses have a v before the number and the names of the files do not.
sed -i -E \
  -e "s#releases/download/v$n/#releases/download/v$version/#g" \
  -e "s#spoondrive-$n-#spoondrive-$version-#g" \
  -e "s#kanggu12/spoondrive/v$n/#kanggu12/spoondrive/v$version/#g" \
  -e "s#(charts/spoondrive --version )$n#\1$version#g" \
  -e "s#^spoondrive $n(\$|  )#spoondrive $version\1#" \
  -e "s#such as \`v$n\`#such as \`v$version\`#" \
  -e "s#alt=\"Release v$n\"#alt=\"Release v$version\"#" \
  -e "s#\"version\": \"$n\"#\"version\": \"$version\"#" \
  README.md docs/install.md docs/containers.md docs/commands.md docs/api.md
sed -i -E "s#(SPOONDRIVE_VERSION=)$n#\1$version#" compose.yaml
sed -i -E -e "s#^version: $n#version: $version#" -e "s#^appVersion: \"$n\"#appVersion: \"$version\"#" deploy/helm/spoondrive/Chart.yaml

# The badge is a file of the repository: GitHub shows a picture from another site through a proxy that
# gives up after some seconds, and the picture is then broken. Its letters are of one width here, near
# enough for a number.
chars=$(printf 'v%s' "$version" | wc -c)
wide=$((chars * 16 / 3))
right=$((wide + 10)) all=$((wide + 58))
middle=$((475 + right * 5))
{
  printf '<svg xmlns="http://www.w3.org/2000/svg" width="%s" height="20" role="img" aria-label="release: v%s"><title>release: v%s</title>' "$all" "$version" "$version"
  printf '<linearGradient id="release-s" x2="0" y2="100%%"><stop offset="0" stop-color="#bbb" stop-opacity=".1"/><stop offset="1" stop-opacity=".1"/></linearGradient>'
  printf '<clipPath id="release-r"><rect width="%s" height="20" rx="3"/></clipPath><g clip-path="url(#release-r)">' "$all"
  printf '<rect width="48" height="20" fill="#555"/><rect x="48" width="%s" height="20" fill="#b0532f"/><rect width="%s" height="20" fill="url(#release-s)"/></g>' "$right" "$all"
  printf '<g fill="#fff" text-anchor="middle" font-family="Verdana,Geneva,DejaVu Sans,sans-serif" text-rendering="geometricPrecision" font-size="110">'
  for part in "245 380 release" "$middle $((wide * 10)) v$version"; do
    # shellcheck disable=SC2086 # three words
    set -- $part
    printf '<g transform="scale(.1)"><g aria-hidden="true" fill="#010101"><text x="%s" y="150" fill-opacity=".3" textLength="%s">%s</text></g><text x="%s" y="140" textLength="%s">%s</text></g>' "$1" "$2" "$3" "$1" "$2" "$3"
  done
  printf '</g></svg>\n'
} > docs/assets/badges/release.svg
echo "badges: v$version"
