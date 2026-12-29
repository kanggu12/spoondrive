#!/bin/bash
# Sign in to SharePoint in a browser window on macOS or Linux, for a spoondrive on another computer.
# Nothing is installed.
#
#   curl -fsSL https://raw.githubusercontent.com/kanggu12/spoondrive/main/scripts/signin.sh | bash
#
# A window of Chrome, Edge, Brave, Vivaldi or Chromium opens. Once you are signed in, a code is on
# the clipboard: paste it where spoondrive login waits. The window says so and stays until you close
# it, and this ends with it. The password stays in the browser. The code is as good as the password
# until it runs out.
#
#   ... | bash -s -- contoso                 for this SharePoint, and not the one of your company
#   ... | bash -s -- --print | ssh server spoondrive login --stdin
#                                            to a pipe or a file, and not to the clipboard
#   ... | bash -s -- --browser PATH          with this browser
#
# It keeps to what the bash 3.2 of macOS can do.

# A download that breaks off halfway has no last line, and then nothing of this runs.
main() {
  set -u
  # The profile of the browser holds a sign-in.
  umask 077
  local address='' browser='' print=''
  while [ $# -gt 0 ]; do
    case $1 in
      --print) print=1 ;;
      --browser) [ $# -gt 1 ] || fail '--browser needs a path after it'; browser=$2; shift ;;
      -*) fail "there is no option $1" ;;
      *) address=$1 ;;
    esac
    shift
  done
  if [ -n "$print" ] && [ -t 1 ]; then
    fail 'the code is as good as a password, and it would show here. Send it to a program or a file'
  fi
  # want is the server, and start the page that leads to the sign-in.
  want='' start=https://www.office.com/launch/sharepoint
  if [ -n "$address" ]; then
    server "$address"
    start=$want/_layouts/15/sharepoint.aspx
  fi
  # All that can be missing comes before the window, so that nobody signs in for nothing.
  [ -n "$browser" ] || find_browser
  [ -n "$print" ] || clipboard

  tmp=$(mktemp -d) || fail 'there is no room for temporary files'
  # deaf is set for a browser that does not listen.
  pid='' deaf=''
  trap 'finish' EXIT
  trap 'exit 130' INT TERM HUP
  # A browser that is gone shows as a failed write, and not as the end of this script.
  trap '' PIPE
  open_window
  say Window "opened $(basename "$browser")"
  say Sign-in 'waiting for you in the window'
  wait_for_it
  if [ -n "$print" ]; then
    # A file made by the shell is open to everybody, and this is as good as a password.
    [ ! -f /dev/stdout ] || chmod 600 /dev/stdout 2>/dev/null || :
    printf '%s %s\n' "$origin" "$cookie" 2>/dev/null || fail 'the code could not be written'
    say 'Handed on' "$who"
    # Whoever reads it need not wait for the window.
    exec >/dev/null
    goodbye 'Then go on in the terminal.'
  else
    printf '%s %s' "$origin" "$cookie" | copy || fail 'the clipboard did not take the code'
    say Copied "$who"
    printf 'Next: paste it where spoondrive login waits\n' >&2
    goodbye 'The code is copied. Paste it where spoondrive login waits.'
  fi
}

say() { printf '  %-9s  %s\n' "$1" "$2" >&2; }

fail() {
  printf 'signin: %s\n' "$1" >&2
  exit 1
}

# no_window is for all that keeps a window from opening. Any browser has a way without this script.
no_window() {
  printf 'signin: %s\n' "$1" >&2
  cat >&2 <<EOF

It works with nothing but your browser, too:

  1. Open $start and sign in.
  2. Press F12 (Cmd-Option-I on a Mac), choose Network, and load the page again.
  3. Right-click the first line of the list, and choose Copy, Copy as cURL.

Paste that where spoondrive login waits.
EOF
  exit 1
}

# server turns what somebody typed into the address of a server.
server() {
  local at=$1 scheme=https
  case $at in
    *@*) fail "$at is an e-mail address. You type it in the window" ;;
    http://127.0.0.1:* | http://localhost:*) scheme=http ;;
    http://*) fail 'the address must start with https://' ;;
  esac
  at=${at#*://}
  at=$(printf '%s' "${at%%[/?#]*}" | LC_ALL=C tr '[:upper:]' '[:lower:]')
  case $at in
    '' | *[!a-z0-9.:-]*) fail 'the address names no server' ;;
    # The name alone is what people call their SharePoint.
    *.* | *:*) ;;
    *) at=$at.sharepoint.com ;;
  esac
  want=$scheme://$at
}

# clipboard finds what puts a text on the clipboard.
clipboard() {
  if command -v pbcopy >/dev/null; then
    copy() { pbcopy; }
  elif [ -n "${WAYLAND_DISPLAY-}" ] && command -v wl-copy >/dev/null; then
    # It stays behind to hand the text out, and must not hold on to this terminal.
    copy() { wl-copy >/dev/null 2>&1; }
  elif [ -n "${DISPLAY-}" ] && command -v xclip >/dev/null; then
    copy() { xclip -selection clipboard >/dev/null 2>&1; }
  elif [ -n "${DISPLAY-}" ] && command -v xsel >/dev/null; then
    copy() { xsel --clipboard --input >/dev/null 2>&1; }
  else
    fail 'the clipboard needs wl-clipboard or xclip. Install one of them, or send the code on: bash -s -- --print | ssh server spoondrive login --stdin'
  fi
}

# find_browser takes the first one that has what this needs. Firefox and Safari do not.
find_browser() {
  local one root
  if [ "$(uname)" = Darwin ]; then
    for one in 'Google Chrome' 'Microsoft Edge' 'Brave Browser' Vivaldi Chromium; do
      for root in /Applications "$HOME/Applications"; do
        browser="$root/$one.app/Contents/MacOS/$one"
        [ ! -x "$browser" ] || return 0
      done
    done
  else
    [ -n "${DISPLAY-}${WAYLAND_DISPLAY-}" ] || no_window 'this computer has no screen for a browser window'
    for one in google-chrome-stable google-chrome microsoft-edge-stable microsoft-edge brave-browser brave vivaldi-stable vivaldi chromium chromium-browser; do
      browser=$(command -v "$one") && return 0
    done
  fi
  no_window 'the window needs Chrome, Edge, Brave, Vivaldi or Chromium, and none of them is installed'
}

# open_window starts the browser with two pipes. They are the only way in: no port is opened, which
# any program on this computer could use.
open_window() {
  local base profiles round other
  if [ "$(uname)" = Darwin ]; then
    base="$HOME/Library/Application Support/spoondrive"
  else
    # Where spoondrive has it, so that its logout forgets this one too.
    base=${XDG_STATE_HOME:-$HOME/.local/state}/spoondrive
    # A snap may not look into hidden folders. It has this one.
    case $(readlink -f "$browser" 2>/dev/null) in /snap/* | */snap) base=$HOME/snap/chromium/common/spoondrive ;; esac
  fi
  profiles=$base/browser
  [ "$base" != "$HOME/snap/chromium/common/spoondrive" ] || profiles=$base
  if ! mkdir -p "$profiles/$(basename "$browser")" || ! : >"$profiles/.spoondrive"; then
    fail "cannot write to $profiles"
  fi
  # A browser serves its profile to one window at a time. The name of this link ends in the number of the one that has it.
  other=$(readlink "$profiles/$(basename "$browser")/SingletonLock" 2>/dev/null)
  # After a crash it stays, and another program can have that number by now.
  if [ "${other%-*}" = "$(uname -n)" ]; then
    case $(ps -ww -o command= -p "${other##*-}" 2>/dev/null) in
      *"--user-data-dir=$profiles/"*) fail 'the window of an earlier sign-in is still open. Close it, and run this again' ;;
    esac
  fi
  mkfifo "$tmp/to" "$tmp/from" || fail 'cannot make a pipe'
  # It reads questions from its file 3 and writes answers to its file 4.
  # shellcheck disable=SC2086 # the flags of a test are several words
  "$browser" "--user-data-dir=$profiles/$(basename "$browser")" --remote-debugging-pipe --no-first-run \
    --no-default-browser-check --disable-sync --disable-background-mode --disable-features=msEdgeFirstRunExperience \
    --new-window --window-size=560,760 ${SPOONDRIVE_BROWSER_FLAGS-} "$start" \
    </dev/null 3<"$tmp/to" 4>"$tmp/from" >/dev/null 2>"$tmp/said" &
  pid=$!
  exec 7>"$tmp/to" 8<"$tmp/from"
  last=0
  round=0
  while [ "$round" -lt 20 ]; do
    round=$((round + 1))
    ask Browser.getVersion '' 2 && return 0
    deaf=1
    # A company can turn off what this needs. The browser says so, and never answers.
    if grep -q 'disallowed by the system admin' "$tmp/said"; then
      no_window "whoever runs this computer has turned off what the window needs in $(basename "$browser")"
    fi
    kill -0 "$pid" 2>/dev/null || break
    deaf=''
  done
  deaf=1
  # The last line of what it said is most often the reason.
  local why
  why=$(LC_ALL=C tr -d '\000-\011\013-\037\177' <"$tmp/said" | sed -n -e '/./h' -e '${' -e x -e p -e '}' | cut -c 1-200)
  no_window "$(basename "$browser") did not start${why:+. It says: $why}"
}

# ask asks the browser something: the method, more of the question, and how many seconds it may
# take. Questions and answers end with a zero byte. The answer is in $answer.
ask() {
  last=$((last + 1))
  printf '{"id":%d,"method":"%s"%s}\0' "$last" "$1" "${2:+,$2}" 2>/dev/null >&7 || return 1
  while IFS= read -r -d '' -t "${3:-10}" answer <&8; do
    # What it tells without being asked has no number.
    case $answer in "{\"id\":$last,"*) return 0 ;; esac
  done
  return 1
}

# parts puts every object that begins with this name on a line of its own, without its beginning. A
# title or an address may have any sign in it, but never one that looks like this: a quote inside a
# text has a backslash before it.
parts() { printf '%s\n' "$answer" | LC_ALL=C sed "s/{\"$1\":\"/\\
/g"; }

# wait_for_it waits until a page of SharePoint is open that knows who is there.
wait_for_it() {
  local pages id url host found ends=$((SECONDS + 600))
  # The page itself asks. It goes the way of the browser, through whatever proxy a company has. The
  # second question is for a person who may not open the first site.
  # shellcheck disable=SC2016 # JavaScript, and nothing for this shell
  local question='(async()=>{for(const q of [`/_api/web/currentuser?$select=Title,Email`,`/_api/search/query?querytext=%27a%27&rowlimit=1`]){const r=await fetch(q,{headers:{Accept:`application/json;odata=nometadata`},redirect:`manual`});if(r.ok){const p=await r.json();return location.origin+` `+encodeURIComponent([p.Title,p.Email,location.host].filter(x=>x).join(`, `))}}return ``})()'
  while [ "$SECONDS" -lt "$ends" ]; do
    ask Target.getTargets || fail 'the window was closed before the sign-in was done'
    # A page without a title has not loaded anything yet. Vivaldi never loads one that is asked before.
    pages=$(parts targetId | LC_ALL=C sed -n -E 's/^([^"]*)","type":"page","title":"([^"\\]|\\.)+","url":"(([^"\\]|\\.)*)".*/\1 \3/p')
    # Whoever closes the last window leaves the browser running for a while, without a page.
    case $answer in *'"type":"page"'*) ;; *) fail 'the window was closed before the sign-in was done' ;; esac
    while read -r id url; do
      host=${url#*://}
      host=${host%%[/?#]*}
      origin=${url%%://*}://$host
      if [ -n "$want" ]; then
        [ "$origin" = "$want" ] || continue
      else
        # OneDrive and the administration have servers of their own.
        case $host in *-my.* | *-admin.*) continue ;; *.sharepoint.com) ;; *) continue ;; esac
      fi
      ask Target.attachToTarget "\"params\":{\"targetId\":\"$id\",\"flatten\":true}" || continue
      session=$(printf '%s' "$answer" | sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p')
      found=''
      if ask Runtime.evaluate "\"sessionId\":\"$session\",\"params\":{\"expression\":\"$question\",\"awaitPromise\":true,\"returnByValue\":true}" 20; then
        found=$(printf '%s' "$answer" | LC_ALL=C sed -n 's/.*"type":"string","value":"\(http[^"\\]*\).*/\1/p')
      fi
      page=$id
      ask Target.detachFromTarget "\"params\":{\"sessionId\":\"$session\"}"
      if [ -n "$found" ] && [ "${found%% *}" = "$origin" ]; then
        name=${found#* }
        who=$name
        who=$(printf '%b' "${who//%/\\x}" | LC_ALL=C tr -d '\000-\037\177')
        take_cookies "${host%%:*}" && return 0
      fi
    done < <(printf '%s\n' "$pages")
    sleep 0.5
  done
  fail 'nobody signed in for 10 minutes'
}

# take_cookies puts the two cookies of the sign-in to a server into $cookie.
take_cookies() {
  local host=$1 name at value fed='' root=''
  ask Storage.getCookies || return 1
  while read -r name at value; do
    at=${at#.}
    case $name in
      FedAuth) [ "$at" != "$host" ] || fed=$value ;;
      # This one counts for all servers of the company, and stands one level up.
      rtFa) case $host in "$at" | *."$at") root=$value ;; esac ;;
    esac
  # From a pipe: an old bash would write a text that stands here into a file for a moment.
  done < <(parts name | LC_ALL=C sed -n -E 's/^(FedAuth|rtFa)","value":"([^" ]*)","domain":"([^" ]*)".*/\1 \3 \2/p')
  [ -n "$fed" ] || return 1
  cookie="FedAuth=$fed${root:+; rtFa=$root}"
}

# goodbye says in the window that the sign-in is done and what comes next, and waits until the person
# closes it. The browser would close with this script, and nobody would have read it.
goodbye() {
  local text
  # The same page is in signin.ps1. It has no double quote, backslash, dollar or backtick.
  IFS= read -r -d '' text <<'END'
<!doctype html>
<html lang=en>
<title>You are signed in</title>
<style>
:root { color-scheme: light dark; --back: #f4f2ee; --text: #17181b; --quiet: #62636a; --line: #17181b1f; --ink: #1c1b1a }
@media (prefers-color-scheme: dark) { :root { --back: #111214; --text: #f1ece3; --quiet: #a3a3a8; --line: #f1ece324; --ink: #f1ece3 } }
* { box-sizing: border-box; margin: 0 }
html { height: 100%; background: var(--back) }
body { min-height: 100%; display: grid; place-items: center; padding: 40px 32px; color: var(--text); font: 15px/1.5 'Segoe UI Variable Text', 'Segoe UI', system-ui, sans-serif }
main { width: 100%; max-width: 340px; text-align: center }
svg { width: 104px; display: block; margin: 0 auto 34px; overflow: visible }
h1 { font-size: 30px; font-weight: 600; line-height: 1.15; letter-spacing: -.022em }
#who { margin-top: 12px; overflow-wrap: anywhere }
b { display: block; margin-top: 28px; padding-top: 26px; border-top: 1px solid var(--line); font-weight: 600 }
#next { margin-top: 2px; color: var(--quiet); font-size: 14px }
#who, #next { text-wrap: balance }
</style>
<main>
<svg viewBox='0 -19 91 93'><path fill='var(--ink)' d='M0 3.6C0 1.61 1.61 0 3.6 0H28.16C31.36 0 32.64 1.32 34.88 5.5C37.12 9.68 38.4 11 42.24 11H62.19L56.95 17.78C47.81 29.63 37.78 22.9 27.33 35.35C21.03 42.86 20.67 52.6 26.5 57.5C32.33 62.4 41.87 60.34 48.17 52.84C58.61 40.39 50.25 31.67 60.32 20.61L69.08 11H82.4C84.39 11 86 12.61 86 14.6V70.4C86 72.39 84.39 74 82.4 74H3.6C1.61 74 0 72.39 0 70.4Z'/><path fill='#de8566' d='M62.19 11 83.86 -17.08C85.21 -18.83 87.8 -18.99 89.49 -17.57C91.19 -16.15 91.48 -13.57 89.99 -11.94L69.08 11H62.19Z'/></svg>
<h1>You are signed in</h1><p id=who></p><b>You can close this window</b><p id=next></p>
</main>
END
  # shellcheck disable=SC2016 # JavaScript, and nothing for this shell
  text='((who,next)=>{document.open();document.write(`'${text//$'\n'/ }'`);document.close();for(const[id,say]of Object.entries({who,next}))document.getElementById(id).textContent=decodeURIComponent(say)})(`'"$name"'`,`'"$1"'`)'
  # An empty page, so that no address stands above the text. Without all of this the page of SharePoint stays.
  ask Target.attachToTarget "\"params\":{\"targetId\":\"$page\",\"flatten\":true}" &&
    session=$(printf '%s' "$answer" | sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p') &&
    ask Page.navigate "\"sessionId\":\"$session\",\"params\":{\"url\":\"about:blank\"}" &&
    ask Runtime.evaluate "\"sessionId\":\"$session\",\"params\":{\"expression\":\"$text\"}"
  say Window 'yours to close, and this ends with it'
  # A browser that is gone takes no question. It can have opened another page by itself, and that one is nobody's.
  while kill -0 "$pid" 2>/dev/null; do
    if ask Target.getTargets; then
      case $answer in *"\"targetId\":\"$page\""*) ;; *) break ;; esac
    fi
    sleep 1
  done
}

# finish closes the window and leaves nothing behind but the profile, with which Microsoft knows
# the browser again the next time.
finish() {
  local round
  # Ctrl-C a second time leaves nothing half done.
  trap '' INT TERM HUP
  if [ -n "$pid" ]; then
    if [ -n "$deaf" ]; then
      kill "$pid" 2>/dev/null
    else
      ask Browser.close '' 5
    fi
    exec 7>&- 8<&-
    for round in 1 2 3 4 5 6 7 8 9 10; do
      kill -0 "$pid" 2>/dev/null || break
      sleep 0.5
      # It hangs. This is the process that was started here, and no other.
      [ "$round" -lt 10 ] || kill -9 "$pid" 2>/dev/null
    done
  fi
  rm -f "$tmp/to" "$tmp/from" "$tmp/said"
  rmdir "$tmp"
}

main "$@"
