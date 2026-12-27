# Internals

- [The parts](#the-parts)
- [The sign-in](#the-sign-in)
- [Reading](#reading)
- [Speed](#speed)
- [Versions](#versions)
- [Copies](#copies)
- [Errors](#errors)
- [Names, words and search](#names-words-and-search)
- [The service](#the-service)
- [Where everything is](#where-everything-is)
- [Tests](#tests)

## The parts

| Package | What it does |
|:---|:---|
| `internal/sharepoint` | talks to a server: listings, pieces of files, the search for libraries. It can send `GET` and `PROPFIND`, and nothing else |
| `internal/drive` | keeps listings, pieces in memory and on disk, and versions. It knows nothing about SharePoint or the system |
| `internal/text` | takes the words out of documents: Office files, PDFs and plain text, and finds the passages about something |
| `internal/mount` | shows libraries as folders, with FUSE on Linux and WinFsp on Windows |
| `internal/signin` | opens the browser window and takes the cookies of the sign-in |
| `internal/service` | keeps running in the background, and answers the commands |
| `internal/cli` | the commands, and the list of what programs can ask for |
| `internal/mcp` | speaks MCP over standard input and output. It knows nothing about what the tools do |
| `internal/config`, `internal/place` | the settings, and the paths of all files |
| `internal/system` | what Linux and Windows do in different ways: locks, processes, terminals |
| `internal/fakepoint` | a fake SharePoint for tests |

Commands read and write the settings themselves. The service only reads them, when a command tells it to. The two talk
HTTP over a Unix socket, in a folder that only its owner can enter.

[Agents](mcp.md) and [other programs](api.md) go through the same commands. A tool or a request becomes the command line
that a person would type, and its answer is what `--json` prints. The list in `internal/cli/programs.go` has all of them,
and tests compare it with the commands and with the tables of the guides.

## The sign-in

spoondrive starts the browser with a profile of its own and `--remote-debugging-pipe`. The browser then takes requests
through two pipes that only the process that started it has, so no port is opened. Four times a second, spoondrive asks
for the cookies. As soon as there is a `FedAuth` cookie for the server, it asks SharePoint with it who is signed in. If
an old cookie is refused there, the window stays open.

On Windows it is the same with two pipes of Windows. On WSL, the browser runs on Windows, and a Linux program can share
only standard input and output with it. A few lines of PowerShell start the browser with two Windows pipes, and pass on
what goes through them.

The profile is kept, so Microsoft recognizes the browser the next time.

The browser ends with the pipes, and a command is done long before a person has read that the sign-in worked. So
spoondrive hands the two pipes to a small process of its own, `spoondrive hold`, and goes on. That process shows the
last page and ends when the person closes the window. The page has an address of its own,
`spoondrive.localhost/signed-in`, which no network ever sees: the process answers the browser's request for it through
the pipe. While the window is open, it listens on the socket `window.socket` in the folder that has the sign-in. Whoever
needs the profile next, for a new sign-in or to delete it, connects there, and the window closes. If the process cannot
start, the window closes right after the sign-in.

### When it ends

A request that comes back as [signed out](#when-a-sign-in-has-ended) makes the service renew the sign-in, unless
[`spoondrive renew`](commands.md#spoondrive-renew) says otherwise. It starts the same browser with the same profile and
`--headless=new`, and opens SharePoint. As long as Microsoft remembers the person, that alone leads to new cookies. If
the browser stops at a page of another server for 10 seconds, that page waits for a person, and the browser is closed.
Other than that it has 40 seconds.

Then the service shows a notification. On Linux that is `notify-send`. On Windows and WSL a few lines of C#, compiled in memory by
the PowerShell of Windows, show one of Windows and wait for a press. Windows shows the name and the picture of a program
only if it knows both, so spoondrive has an entry for them in the registry of the user, below
`HKCU\Software\Classes\AppUserModelId`. `spoondrive reset` takes it away again.

There is one try without a window for each sign-in that has ended, and no more than 6 in a day. After two in a row that
came to a page for a person there is none for a week, because such a page can send a request to a phone. A person is
asked 3 times, 10 minutes apart, and then again after 4 hours. All of this happens only while a program waits for a file
or a folder. The limits hold after a restart too.

A new sign-in replaces only the one that has ended. If somebody signed out or signed in meanwhile, it is thrown away. The
browser starts with an empty page and is led to SharePoint through the pipe, because the address has the email in it, and
other people on the computer can read command lines.

A lock keeps the service and a `spoondrive login` from opening the same profile at the same time.

`scripts/signin.sh` and `scripts/signin.ps1` do the same on a computer without spoondrive. There, the page itself asks
SharePoint who is signed in, so the request takes the same way through the network as the browser. The result is one
line with the server and its two cookies, the same as from `login --print`. A company can forbid this with the browser
policy `RemoteDebuggingAllowed`. The browser then opens its window but answers nothing, and spoondrive continues without
a window.

### When a sign-in has ended

SharePoint answers with 403 in two cases: when a sign-in expired, and when you have no access to a folder. After a 403,
spoondrive therefore sends one request that every signed-in user may make. If that is refused too, the sign-in has
expired, and nothing else is sent with it until there is a new one. Because servers sometimes refuse for a moment,
spoondrive repeats this one request every minute.

## Reading

| What | How |
|:---|:---|
| A folder | one `PROPFIND` for everything in it. The listing is used for 30 seconds. After that, for up to 10 minutes, it is shown at once while a new one is fetched. An older one is shown only if the server does not answer within 2 seconds |
| A file | pieces of 2 MB. If a program reads a file in order, the next 3 are fetched ahead. If several programs want the same piece, it is fetched once |
| A long file from start to end | after 16 MB in order, one request brings 4 pieces, and two such requests are ahead of the program |
| Many small files | once a program has read 3 files in the order of the folder, the next ones are fetched ahead: 4 at a time, and at most 16 in total. The same goes for folders |
| Requests at the same time | 6 for each server. 5 of them are for files, so a folder still opens quickly while large files are read, and one of the 5 is kept free of the requests with several pieces, for small files |
| Requests in 5 minutes | at most 2,400 for each server. Microsoft takes 3,000 from one person, and slows down or blocks whoever sends more. The first 1,200 go out as fast as they can, and then 4 each second. Folders go before the contents of files. The count goes on after a restart |
| A pause that the server asks for (429, 503) | all requests to this server wait |
| A broken connection, or an answer 408, 500, 502 or 504 | the request is repeated, 3 times |
| A server that sends nothing | the request ends after 60 seconds. A slow connection that still delivers data is not cut off |
| No network, or signed out | a read waits for up to 2 minutes, counted from when the server was lost, and then fails. Without a network, a folder that was not opened before comes from the [index of names](#names-words-and-search), and without one fails after a few seconds, or after about 10 if the network swallows the requests. When signed out, it waits for [the new sign-in](#when-it-ends). `spoondrive read` and the tool `read_file` answer a question, and wait less: some seconds for the network, and 20 for a sign-in |
| A signal to a program that waits | the program keeps waiting, unless the signal ends it |

SharePoint sends names with `[`, `]` and non-ASCII letters unescaped, which the standard does not allow. Strict readers
silently drop such files. spoondrive reads the listing as text and keeps them.

Every library has a hidden folder `Forms` with its own pages. The web does not show it, and neither does spoondrive.

## Speed

Measured on the fake SharePoint, which delays each answer by the time at the top of the column. How long the real one
takes depends on the distance and on the folder. In a test with SharePoint Online, new listings took 0.3 to 1.2 seconds.

| | no delay | 20 ms | 150 ms |
|:---|---:|---:|---:|
| `ls` of a folder with 5,000 files | 0.14 s | 0.17 s | 0.44 s |
| the same again | 0.03 s | 0.03 s | 0.03 s |
| `find` over 10,000 files in 110 folders | 0.22 s | 0.80 s | 4.9 s |
| `cp -r` of 200 files of 40 KB | 0.14 s | 0.99 s | 6.8 s |
| `grep -r` over 1,000 files of 3 KB | 0.48 s | 4.7 s | 32 s |
| 1 GB from start to end | 1.3 s | 3.6 s | 21 s |
| the same again, from the copies | 0.7 s | 0.7 s | 1.2 s |
| 4 KB from a random place in 1 GB | 3 ms | 23 ms | 154 ms |

spoondrive 0.1.1, with 8 cores of an AMD Ryzen 9 9950X. All rows except the two with "again" start without copies. With
one request at a time, the 1,000 small files in the last column would take at least 150 seconds. Fetching ahead brings
that down to 32.

Since 0.6.0, a long file takes a quarter of the requests, and comes faster. With 330 ms before each answer, as far away
as SharePoint Online was in our tests, the fake one sent 3 GB in order at 62 to 72 MB/s. Before, it was 24 to 28.

## Versions

When a file changes on SharePoint, it gets a new inode number, as if it had been replaced on this computer. A program
that has the old version open still sees the old size, and gets an error for pieces that it had not read yet. Pieces of
two versions are never mixed: each is stored under the ETag, size and date of its file, and each answer has to carry the
same ETag as the one before, no matter which program asked.

If a listing is older than 30 seconds when a program opens a file in it, the folder is listed again first. What a
program opens is therefore never older than that.

## Copies

Each piece is a file in `~/.cache/spoondrive/copies`, with a checksum. A damaged one is fetched again. Copies are
written after the program has received its data, so a slow disk does not slow down reading. If the disk is full, half of
the copies are deleted.

When the limit is reached, those that were read only once leave first, in the order in which they came. What was read
again stays, and so does what is wanted again soon after it left. (The method is S3-FIFO, by Yang and others, 2023.) We
replayed 90 days of made-up use of a library with 3,600 files, 20 files a day, with a program that reads all documents
once a week. With 5 GB of copies, 44% of what people opened was still on the disk. It was 38% when the ones used longest
ago left first, as before 0.6.0. With a program that reads everything every two weeks, it was 37%, and 28% before.

The lists of folders are among them, each with the time at which SharePoint gave it. After a restart, a list that is not
older than 30 seconds is used as it is, and one of up to 10 minutes is shown at once while a new one is on its way. For an
older one the drive waits up to 2 seconds for SharePoint, and then shows what it has. A list with 5,000 files takes 7 ms
to read. When a folder is gone, or closed to the account, its list goes too.

## Errors

The drive reports a problem to programs with the error number that fits best:

| Problem | Error |
|:---|:---|
| the sign-in expired | `EKEYEXPIRED` |
| SharePoint did not answer | `ETIMEDOUT` |
| the account has no access | `EACCES` |
| the file changed while it was read | `ESTALE` |
| a program tried to write | `EROFS`, and on WSL `EACCES` |
| anything else | `EIO` |

On Linux, the folder is mounted read-only and the kernel refuses every change. On WSL, programs of Windows open files in
it too. Word, Excel and PowerPoint first ask for the right to write. If the disk is read-only they give up, and if access
is denied they open the file for reading. So there the drive itself refuses, with `EACCES`.

Windows also has no words for most errors of Linux, and tells people that a device is not functioning. To its programs
the drive therefore reports every error of the table except a refusal as `EAGAIN`, which Windows shows as "The operation
could not be completed. A retry should be performed." Programs of Linux get the errors of the table.

The drive of Windows has other numbers, chosen for what Windows makes of them. An expired sign-in and no answer are
`ENETDOWN`, shown as "The remote system is not available." A refusal is `EACCES`, and anything else is `ECONNRESET`, "The
specified network name is no longer available." With `EIO`, Windows would speak of a broken device.

From Linux 6.19 on, the kernel turns errors of files that are already open into `EIO`. `spoondrive log` always has the
real reason. [Troubleshooting](troubleshooting.md#reading-files) lists the messages that people see.

## Names, words and search

**Names.** `find` and its tools ask an index of all names in a library. SharePoint sends them in one answer, with the
type, size and date of each: 4,700 of them in 3 to 5 seconds, where a walk through 1,100 folders takes 1,100 requests.
The index is kept on this disk, and used again while the mark of the library is the same. SharePoint changes this mark
with every change, and asking for it takes one small request, at most every 30 seconds. An index of 100,000 names takes
24 MB of memory, is read from the disk in 12 ms, and answers in 4 ms. When SharePoint does not answer, the index also says
what is in a folder that nobody opened before.

**Words.** Office files and PDFs have a table that says where each part is. spoondrive reads this table and then only
the parts with words in them, through the same pieces and copies as every program. The text is kept beside the copies
under the version of the file, so a changed file is read anew. If a page has no font in it, it has no text, and a scan
is given up after 20 such pages.

A document comes from somebody else, and a few kilobytes of it can unpack to terabytes or lead in circles. So there is an
end to everything: 8 MB of text, 256 MB out of an Office file, and 512 MB of work for a PDF. The worst files that we made
took 13 seconds and 320 MB of memory, and the drive went on beside them. Of 944 PDFs, 99.8% of the letters that
`pdftotext` of Poppler finds were there, and 99.95% of those here are in its text too.

**Passages.** `--about` cuts the text into paragraphs and ranks them with BM25, the usual formula of search engines.
Korean, Chinese and Japanese, which are not cut into words by spaces, count by pairs of letters.

**Search.** `search` hands the words to the search of SharePoint, for the libraries that are on, and takes its order.
This is one request for all libraries of a server, and one for each 500 results after that.

## The service

systemd starts the service with `Type=notify`, and expects a sign of life from it. If it is silent for a minute, or if
it crashes, systemd restarts it, up to 5 times in a minute. Without systemd, the service runs in the background until
the computer is turned off.

On Windows, a small process of its own does what systemd does: it starts the service when you sign in to the computer,
and again after a crash or a minute of silence, up to 5 times in a minute. The entry for it is below
`HKCU\Software\Microsoft\Windows\CurrentVersion\Run`, and `spoondrive down` takes it away. When the service ends, however
that happens, Windows takes the letter back at once.

After a crash, the new service first removes the old mount, which no program could use any more. Only one service runs
per user: it holds a lock that the system releases however the service ends. The lock file also contains the path of the
socket, for shells whose variables differ from those of the shell that started the drive.

`spoondrive run` is the same service in the foreground. A small part next to it signs in from the file and turns on the
libraries that the command names. Every 10 minutes it asks the server whether the sign-in is still valid, so that
`spoondrive status --ready` is right even if nobody reads anything.

In a container, the libraries appear in a folder inside the volume and not directly on it. If a container is killed, it
leaves a broken mount behind. Docker and Kubernetes look at the volume before they start the next container, and would
fail if the broken mount were the volume itself.

## Where everything is

| Path | What is in it |
|:---|:---|
| `~/SharePoint` | the folder |
| `~/.config/spoondrive/config.json` | the settings: the folder, the limit of the copies, the accounts, and which libraries are on |
| `~/.config/systemd/user/spoondrive.service` | the unit for systemd, while the drive is up |
| `~/.local/state/spoondrive/sessions.json` | the cookies |
| `~/.local/state/spoondrive/browser` | the browser profile. On WSL it is `%LOCALAPPDATA%\spoondrive\browser` on Windows, and for the Chromium snap of Ubuntu `~/snap/chromium/common/spoondrive` |
| `~/.local/state/spoondrive/libraries.json` | the last list of libraries |
| `~/.local/state/spoondrive/renewal.json` | when the drive signed in by itself, and when it asked somebody, so that the limits hold after a restart. The sign-in is in it as a checksum only |
| `~/.local/state/spoondrive/requests.json` | how many requests may go to a server at once, so that the limit holds after a restart |
| `~/.local/state/spoondrive/given` | a checksum of the sign-in that `run --sign-in` used last, and its server |
| `~/.local/state/spoondrive/log` | the log, up to 2 MB |
| `~/.local/state/spoondrive/*lock` | locks, so that two commands do not write at the same time, two services do not run and the browser profile is open only once |
| `%LOCALAPPDATA%\spoondrive\icon.png` | on WSL: the picture of the notifications |
| `$XDG_RUNTIME_DIR/spoondrive/` | the socket of the service. If there is no such folder, the socket is next to the log |
| `~/.cache/spoondrive/copies` | the copies |

On Windows, all of it is in `%LOCALAPPDATA%\spoondrive`, which only you and the administrators can read. The browser profile
is `profile` there, so that a spoondrive on WSL, which has `browser`, can sign in at the same time.

Only the owner can read these files. `XDG_CONFIG_HOME`, `XDG_STATE_HOME` and `XDG_CACHE_HOME` move them, and
`SPOONDRIVE_FOLDER` sets the folder for a drive that has no settings yet. In the image, everything is in
`/data/spoondrive`, and the folder is `/mnt/SharePoint`.

## The drive of Windows

Windows has a client for WebDAV of its own. It takes no file above 50 MB, and downloads a file as a whole before a
program gets any of it. spoondrive does not use it. The drive goes through
[WinFsp](https://github.com/winfsp/winfsp) (Windows File System Proxy, Copyright (C) Bill Zissimopoulos) to the same
service as on Linux, with the same pieces, copies and sign-in, and has no limit for the size of a file.

- **It is a drive in the network**, `\\spoondrive\` with your name. Explorer then treats its files as far away, and the
  search of Windows does not go through them.
- **Only you can read it.** The files carry the permissions of the person who started the drive, so that others on the
  same computer find the name in the network and are refused.
- **Names work in any case**, as everywhere on Windows, and show up as SharePoint writes them.
- **A program that waits holds up no other.** Up to 128 questions of Windows are answered at the same time, so that folders
  still open while many reads wait for SharePoint.
- **Changes are refused**, also deleting and renaming, with "Access is denied".

Measured on a Windows Server 2025 of GitHub, with a fake SharePoint on the same computer: the letter appears after 12 ms,
1 MB at the end of a file of 5 GB takes 8 ms, reading in a row reaches about 1,000 MB/s, and a folder with 5,000 files
opens in 0.15 seconds, and in 6 ms the next time.

## Tests

The tests mount folders, delete copies and kill services. They therefore run on a copy of the repository, in a container
that is deleted afterwards and has no access to the folders of the computer or to the network.

| Command | What it runs |
|:---|:---|
| `make test` | all tests as an ordinary user, and those of the mount as root as well |
| `make window` | the sign-in with a real Chromium |
| `make check` | gofmt, `go vet`, staticcheck, shellcheck, the checks of the release numbers, and then `make test` |
| `make chart` | the Helm chart: `helm lint`, the schemas of Kubernetes, and values that the chart has to refuse |
| `.github/workflows/windows.yml` | on GitHub, because it needs Windows: the tests on a drive letter, and a release as people install it, on Windows Server 2022 and 2025 and on Windows 11 for ARM, from the installation to the removal |
| `make packages` | the packages of `make snapshot`, installed and removed on seven distributions |

The fake SharePoint has the same quirks as the real one, and refuses the same requests. Tests can make it slow, let it
ask for pauses, drop connections, or send a sign-in page instead of a file.
[CONTRIBUTING](../.github/CONTRIBUTING.md#try-it-without-a-sharepoint) shows how to use it by hand.
