#!/bin/sh
# Write the setup file for Windows: one program for both kinds of processors, with all that it installs behind it.
# goreleaser runs it before a build (.github/goreleaser.yaml), after scripts/windows-resources.sh:
#
#   scripts/setup.sh 0.1.0 1a2b3c4 2027-01-01 build/setup
set -eu
version=$1 commit=$2 day=$3 out=$4
cd "$(dirname "$0")/.."
mkdir -p "$out"
v=github.com/kanggu12/spoondrive/internal/version

# build PROCESSOR COMMAND FLAGS writes COMMAND-PROCESSOR.exe. Go gives the same program for the same flags, so these are the
# ones that goreleaser puts into the archives, and the windows workflow looks that they are.
build() {
  GOOS=windows GOARCH=$1 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w $3" -o "$out/$2-$1.exe" "./cmd/$2"
}
names="-X $v.Version=$version -X $v.Commit=$commit -X $v.Date=$day"
for processor in amd64 arm64; do
  build $processor spoondrive "$names"
  build $processor spoondrivew -H=windowsgui
done
# Windows 11 on ARM runs this one too.
build amd64 spoondrive-setup "$names"

msi=$(ls build/winfsp/winfsp-*.msi)
go run ./internal/setup/pack "$out/spoondrive-setup.exe" "$out/spoondrive-setup-amd64.exe" \
  "x64/spoondrive.exe=$out/spoondrive-amd64.exe" "x64/spoondrivew.exe=$out/spoondrivew-amd64.exe" \
  "arm64/spoondrive.exe=$out/spoondrive-arm64.exe" "arm64/spoondrivew.exe=$out/spoondrivew-arm64.exe" \
  "$(basename "$msi")=$msi" LICENSE=LICENSE THIRD_PARTY_NOTICES.md=docs/THIRD_PARTY_NOTICES.md \
  WinFsp-License.txt=packaging/windows/WinFsp-License.txt uninstall.ps1=scripts/uninstall.ps1
echo "setup: version $version, $(($(wc -c <"$out/spoondrive-setup.exe") / 1000000)) MB"
