#!/bin/sh
# Sign in with a real Chromium, without a screen, in a container that is gone after: with the
# program itself, with the tool that an MCP client calls, and with the script for another computer.
# The browser comes with the image, so nothing is installed here.
set -eu
cd "$(dirname "$0")/.."
image=${IMAGE:-mcr.microsoft.com/playwright:v1.66.1-noble}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 go test -c -o "$tmp/signin.test" ./internal/signin
CGO_ENABLED=0 go build -o "$tmp/fakepoint" ./internal/fakepoint/run
CGO_ENABLED=0 go build -o "$tmp/spoondrive" ./cmd/spoondrive
cp scripts/signin.sh "$tmp/"
cat > "$tmp/run.sh" <<'END'
set -eu
SPOONDRIVE_TEST_BROWSER=$(ls -d /ms-playwright/chromium-*/chrome-linux*/chrome)
export SPOONDRIVE_TEST_BROWSER
./signin.test -test.v
./fakepoint 127.0.0.1:8900 >/dev/null &
sleep 1

# The first call does not wait for the person, and the second does.
mkdir bin
ln -s "$SPOONDRIVE_TEST_BROWSER" bin/chromium
# A client may hand on nothing about the screen, and systemd knows it.
printf '#!/bin/sh\n[ "$2" = show-environment ] && echo DISPLAY=:9\n' > bin/systemctl
chmod +x bin/systemctl
sign_in() {
  printf '{"jsonrpc":"2.0","id":%s,"method":"tools/call","params":{"name":"sign_in","arguments":{"address":"http://127.0.0.1:8900","wait_seconds":%s}}}\n' "$1" "$2"
}
{ sign_in 1 0; sleep 1; sign_in 2 60; } | PATH="$PWD/bin:$PATH" ./spoondrive mcp >said
grep '"id":1' said | grep -q waiting
grep '"id":2' said | grep -q minji@
./spoondrive status --json | grep -q '"state": "ok"'
echo "ok: the tool sign_in signs in"

bash signin.sh --print --browser "$SPOONDRIVE_TEST_BROWSER" http://127.0.0.1:8900 | cat >code
curl -fsS -H "Cookie: $(cut -d' ' -f2- code)" http://127.0.0.1:8900/_api/web/currentuser | grep -q Minji
echo "ok: what signin.sh handed on signs in"
END
tar -c -C "$tmp" signin.test fakepoint spoondrive signin.sh run.sh | docker run --rm -i --network none --user pwuser \
  -e SPOONDRIVE_THROWAWAY=1 -e SPOONDRIVE_BROWSER_FLAGS='--headless=new --no-sandbox' "$image" \
  sh -c 'mkdir /tmp/w && cd /tmp/w && tar -x && sh run.sh'
