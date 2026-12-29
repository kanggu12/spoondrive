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

# The script for another computer. Through a port of its own, this looks at the window as a person does, and closes it.
export SPOONDRIVE_BROWSER_FLAGS="$SPOONDRIVE_BROWSER_FLAGS --remote-debugging-port=9333"
soon() { n=0; until "$@"; do n=$((n + 1)); [ $n -lt 100 ] || { echo "never: $*" >&2; cat told >&2; exit 1; }; sleep .3; done; }
page() { curl -fsS http://127.0.0.1:9333/json/list 2>/dev/null | awk -F'"' '$2 == "id" { id = $4 } $2 == "title" && $4 == "You are signed in" { print id }'; }
goodbye() { [ -n "$(page)" ]; }
# In bash, because sh holds on to the pipe itself.
bash -c 'bash signin.sh --print --browser "$SPOONDRIVE_TEST_BROWSER" http://127.0.0.1:8900 2>told | { cat >code; : >all; }; echo "${PIPESTATUS[0]}" >ended' &
soon goodbye
# What a person reads there.
node - >page <<'JS'
const [tab] = (await (await fetch("http://127.0.0.1:9333/json/list")).json()).filter(x => x.title == "You are signed in")
const to = new WebSocket(tab.webSocketDebuggerUrl)
to.onopen = () => to.send(JSON.stringify({ id: 1, method: "Runtime.evaluate", params: { expression: "document.body.innerText" } }))
to.onmessage = m => { console.log(JSON.parse(m.data).result.result.value); to.close() }
JS
for text in 'You are signed in' 'Minji Kim, minji@contoso.com' 'You can close this window' 'go on in the terminal'; do
  grep -q "$text" page || { echo "the window does not say: $text" >&2; cat page >&2; exit 1; }
done
# The window is open, and whoever reads the code has all of it already.
soon test -e all
curl -fsS -H "Cookie: $(cut -d' ' -f2- code)" http://127.0.0.1:8900/_api/web/currentuser | grep -q Minji
[ ! -e ended ]
if bash signin.sh --print --browser "$SPOONDRIVE_TEST_BROWSER" http://127.0.0.1:8900 2>again | grep .; then
  echo "two windows with one profile" >&2
  exit 1
fi
grep -q 'still open' again
goodbye
# Another page is there, as after an update of the browser. That one is not what the script waits for.
curl -fsS -X PUT http://127.0.0.1:9333/json/new?about:blank >/dev/null
curl -fsS "http://127.0.0.1:9333/json/close/$(page)" >/dev/null
soon test -e ended
[ "$(cat ended)" = 0 ]
echo "ok: what signin.sh handed on signs in, and its window stays until somebody closes it"
# A browser that was cut off leaves its lock behind, with a number that another program has by now.
profile=${XDG_STATE_HOME:-$HOME/.local/state}/spoondrive/browser/$(basename "$SPOONDRIVE_TEST_BROWSER")
[ -e "$profile/Local State" ]
ln -sfn "$(uname -n)-$$" "$profile/SingletonLock"
rm -f ended
bash -c 'bash signin.sh --print --browser "$SPOONDRIVE_TEST_BROWSER" http://127.0.0.1:8900 2>told >code; echo "$?" >ended' &
soon goodbye
curl -fsS "http://127.0.0.1:9333/json/close/$(page)" >/dev/null
soon test -e ended
[ "$(cat ended)" = 0 ]
echo "ok: a lock that a browser left behind is no window"
END
tar -c -C "$tmp" signin.test fakepoint spoondrive signin.sh run.sh | docker run --rm -i --network none --user pwuser \
  -e SPOONDRIVE_THROWAWAY=1 -e SPOONDRIVE_BROWSER_FLAGS='--headless=new --no-sandbox' "$image" \
  sh -c 'mkdir /tmp/w && cd /tmp/w && tar -x && sh run.sh'
