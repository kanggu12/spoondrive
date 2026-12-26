#!/bin/sh
# Sign in with a real Chromium, without a screen, in a container that is gone after. The browser
# comes with the image, so nothing is installed here.
set -eu
cd "$(dirname "$0")/.."
image=${IMAGE:-mcr.microsoft.com/playwright:v1.66.1-noble}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 go test -c -o "$tmp/signin.test" ./internal/signin
# shellcheck disable=SC2016 # the shell in the container fills these in
tar -c -C "$tmp" signin.test | docker run --rm -i --network none --user pwuser -e SPOONDRIVE_THROWAWAY=1 \
  -e SPOONDRIVE_BROWSER_FLAGS='--headless=new --no-sandbox' "$image" sh -c 'cd /tmp && tar -x &&
    SPOONDRIVE_TEST_BROWSER=$(ls -d /ms-playwright/chromium-*/chrome-linux*/chrome) ./signin.test -test.v'
