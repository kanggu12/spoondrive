#!/bin/sh
# What the build for Windows needs beside the code: the icon and the version that Windows shows for the programs, and the
# driver that the archive carries. goreleaser runs it before a build:
#
#   scripts/windows-resources.sh 0.5.0
set -eu

version=${1#v}
cd "$(dirname "$0")/.."

# The driver as its author signed it. The archive carries this file and no other.
name=winfsp-2.2.26323.msi
sum=36ce01f9eedbbe6842b7fb4bedc79d7d4f71983e8aceb6877b46a07b331c7e19
mkdir -p build/winfsp
if ! echo "$sum  build/winfsp/$name" | sha256sum -c --status 2>/dev/null; then
  curl --proto '=https' --tlsv1.2 -fsSL --retry 3 "https://github.com/winfsp/winfsp/releases/download/v2.2/$name" -o "build/winfsp/$name"
  echo "$sum  build/winfsp/$name" | sha256sum -c --status || { echo "windows-resources: $name is not the file it should be" >&2; exit 1; }
fi

# Windows takes four numbers and nothing else.
numbers=$(echo "$version" | sed 's/[^0-9.].*//').0
# The names of the icons in there count from the folder of the file.
trap 'rm -f packaging/windows/.winres.json' EXIT
for program in spoondrive spoondrivew spoondrive-setup; do
  about=spoondrive
  [ "$program" != spoondrive-setup ] || about='spoondrive setup'
  sed "s/\"FileDescription\": \".*\"/\"FileDescription\": \"$about\"/" packaging/windows/winres.json >packaging/windows/.winres.json
  go run github.com/tc-hib/go-winres@v0.3.3 make --in packaging/windows/.winres.json --out "cmd/$program/rsrc" \
    --arch amd64,arm64 --file-version "$numbers" --product-version "$version"
done
echo "windows-resources: version $numbers, $name"
