# Internals

## The parts

| Package | What it does |
|:---|:---|
| `internal/sharepoint` | talks to a server: listings, parts of files, the search for libraries. It can send `GET` and `PROPFIND` and nothing else |
| `internal/drive` | listings, parts in memory and on the disk, versions. It knows neither SharePoint nor the system |
| `internal/mount` | shows libraries as folders, with FUSE |
| `internal/signin` | opens the browser window and takes the cookies of the sign-in |
| `internal/service` | the part that keeps running, and how commands talk to it |
| `internal/cli` | the commands |
| `internal/config`, `internal/place` | the settings, and where everything is kept |
| `internal/fakepoint` | a SharePoint for tests |

A command reads and writes the settings itself. The service only reads them, when a command tells it to. The two talk HTTP over
a Unix socket in a folder that only its owner can enter.

## The sign-in

spoondrive starts the browser with a profile of its own and `--remote-debugging-pipe`. The browser then answers questions on two
pipes that only the process that started it has. No port is opened. Every half second spoondrive asks for the cookies, and when
there is a `FedAuth` for the server, it asks SharePoint with it who is signed in. A cookie from long ago fails there, and the
window stays.

On WSL the browser runs on Windows, and a Linux program shares only the standard input and output with it. A few lines of
PowerShell start the browser with two pipes of Windows and carry what goes through them.

The profile stays, so that Microsoft knows the browser the next time.

`scripts/signin.sh` and `scripts/signin.ps1` do the same on a computer without spoondrive, over the same two pipes. There the page
itself asks SharePoint who is signed in, so that the question goes the way of the browser. What they hand on is one line: the server
and its two cookies, as `login --print` writes it. A company can turn remote debugging off, in the policy `RemoteDebuggingAllowed`.
The browser then opens its window and answers nothing, and spoondrive says so and goes on without a window.

SharePoint answers with 403 both when a sign-in ran out and when a folder is closed to you. After a refusal spoondrive asks one
question that everyone who is signed in gets an answer to. When that is refused too, the sign-in is over, and nothing more goes out
with it until there is a new one, but for that question: it is asked again after a minute, because servers also refuse for a moment.

## Reading

| What | How |
|:---|:---|
| A folder | one `PROPFIND` for all in it. Used again for 30 seconds. Up to 10 minutes it is shown at once while a new one is fetched, and after that when the server does not answer in 2 seconds |
| A file | pieces of 2 MB. When a file is read in order, the next 3 are fetched ahead. A piece that several programs want is fetched once |
| Many small files | when a program has gone through 3 in the order of the folder, the next ones are fetched, 4 at a time and at most 16 ahead. The same goes for folders |
| At the same time | 6 requests for each server, 5 of them for files, so that a folder still opens while films are read |
| A pause that the server asks for (429, 503) | all requests to it wait |
| A broken connection, or an answer 408, 500, 502 or 504 | asked for again, 3 times |
| A server that says nothing | given up after 60 seconds. A slow line that still brings something is not |
| No network, or signed out | a read waits up to 2 minutes, counted from when the server was lost, and then fails. A folder that was not seen before fails after a few seconds, and after about 10 when the network swallows what is sent |
| A signal to a program that waits | it waits on, unless the signal ends it |

SharePoint sends names with `[`, `]` and letters outside ASCII as they are, against the standard, and strict readers drop them
without a word. spoondrive reads the listing as text and keeps them.

Every library has a folder `Forms` with its own pages. The server marks it as hidden, the web does not show it, and neither does
spoondrive.

## Versions

A file that changes on SharePoint gets another inode number, as if it had been replaced here. A program that has the old one open
keeps its size, and gets an error for parts that it had not read yet. The parts of two versions never meet: each is
kept under the file's ETag, size and time, and each answer has to carry the ETag of the one before, whichever program asked.

A folder is listed again when a file in it is opened and the listing is older than 30 seconds, so what opens is never older than
that.

## Copies

Each piece is a file in `~/.cache/spoondrive/copies`, with a checksum. One that was damaged is fetched again. They are written
after the program has its data, so a slow disk costs no time. When the disk is full, half of them are deleted.

## Errors

What programs show when something cannot be read:

| Message | What happened |
|:---|:---|
| Key has expired | the sign-in ran out: `spoondrive login` |
| Connection timed out | SharePoint did not answer |
| Permission denied | this account has no access |
| Stale file handle | the file changed while it was read; open it again |
| Read-only file system | something tried to change a file |
| Transport endpoint is not connected | the drive crashed, and nothing restarts it here: `spoondrive up` |
| Input/output error | anything else. From Linux 6.19 on also the first four, when a file was open already. `spoondrive log` says which |

## The service

systemd starts it with `Type=notify` and hears from it every 2 seconds. A service that is silent for a minute is restarted, and so
is one that crashes, up to 5 times in a minute. Without systemd it runs in the background until the computer is turned off.

The new one takes the folder of the old one off the system first, which no program could use any more. Only one service runs for each
person: it holds a lock that is gone with it, however it ends. The lock file says where its socket is, for shells with other
variables than the one that started it.

`spoondrive run` is the same service in the foreground, with a small part beside it that signs in from a file and turns on what the
command names. It asks the server every 10 minutes whether the sign-in still holds, so that `spoondrive status --ready` knows also
when nobody reads. In a container the libraries are in a folder below the volume and not on it. What a container that was killed
leaves there would otherwise be in the way of Docker and Kubernetes, which look at the volume before they start the next one.

## Where everything is

| Path | What is in it |
|:---|:---|
| `~/SharePoint` | the folder |
| `~/.config/spoondrive/config.json` | the settings: the folder, the limit of the copies, the accounts, what is on |
| `~/.config/systemd/user/spoondrive.service` | how systemd starts it, while the drive is up |
| `~/.local/state/spoondrive/sessions.json` | the cookies |
| `~/.local/state/spoondrive/browser` | the browser profile. On WSL it is `%LOCALAPPDATA%\spoondrive\browser` on Windows, and for the Chromium of Ubuntu `~/snap/chromium/common/spoondrive` |
| `~/.local/state/spoondrive/libraries.json` | the libraries that were found last |
| `~/.local/state/spoondrive/given` | a sum of what `run --sign-in` took last, and the server it was for |
| `~/.local/state/spoondrive/log` | the log, 2 MB of it at the most |
| `~/.local/state/spoondrive/*lock` | keep two commands from writing at once, and two services from running |
| `$XDG_RUNTIME_DIR/spoondrive/` | the socket on which the service listens. Without that folder it is beside the log |
| `~/.cache/spoondrive/copies` | the copies |

`XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `XDG_CACHE_HOME` move them, and `SPOONDRIVE_FOLDER` names another folder for a drive that
has no settings yet. In the image all of it is in `/data/spoondrive`, and the folder is `/mnt/SharePoint`. Everything is for its owner
alone.

## Tests

The tests mount folders, delete copies and kill services, so all of them run on a copy of the repository in a container that is
gone after. It gets no folder of the machine and no network:

| Command | What it runs |
|:---|:---|
| `make test` | all tests as an ordinary user, and those of the mount as root as well |
| `make window` | the sign-in with a real Chromium |
| `make check` | formatting, `go vet`, staticcheck and shellcheck, and then `make test` |
| `make chart` | the Helm chart: `helm lint`, the schemas of Kubernetes, and the values that it must refuse |
| `make packages` | the packages of `make snapshot`, installed and removed on seven distributions |

The fake SharePoint has the oddities of the real one, refuses what it refuses, and breaks on demand: slow answers, pauses, dropped
connections, a sign-in page in place of a file. To try spoondrive with it:

```sh
go run ./internal/fakepoint/run 127.0.0.1:8900
spoondrive login http://127.0.0.1:8900
```
