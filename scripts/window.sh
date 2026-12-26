#!/bin/sh
# Sign in with a real Chromium, without a screen, in a container that is gone after: with the
# program itself, and with the script for another computer. The browser comes with the image, so
# nothing is installed here.
set -eu
cd "$(dirname "$0")/.."
image=${IMAGE:-mcr.microsoft.com/playwright:v1.66.1-noble}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 go test -c -o "$tmp/signin.test" ./internal/signin
CGO_ENABLED=0 go build -o "$tmp/fakepoint" ./internal/fakepoint/run
cp scripts/signin.sh "$tmp/"
# shellcheck disable=SC2016 # the shell in the container fills these in
tar -c -C "$tmp" signin.test fakepoint signin.sh | docker run --rm -i --network none --user pwuser -e SPOONDRIVE_THROWAWAY=1 \
  -e SPOONDRIVE_BROWSER_FLAGS='--headless=new --no-sandbox' "$image" sh -c 'cd /tmp && tar -x &&
    export SPOONDRIVE_TEST_BROWSER=$(ls -d /ms-playwright/chromium-*/chrome-linux*/chrome) && ./signin.test -test.v &&
    { ./fakepoint 127.0.0.1:8900 >/dev/null & } && sleep 1 &&
    bash signin.sh --print --browser "$SPOONDRIVE_TEST_BROWSER" http://127.0.0.1:8900 | cat >code &&
    curl -fsS -H "Cookie: $(cut -d" " -f2- code)" http://127.0.0.1:8900/_api/web/currentuser | grep -q Minji &&
    echo "ok: what signin.sh handed on signs in"'
