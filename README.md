<h1 align="center">spoondrive</h1>

<p align="center">
  <b>SharePoint as a folder, with the sign-in of your browser.</b><br>
  If you can open it on the web, you can open it in a folder. No app to register, nobody to ask.
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> |
  <a href="#what-it-does">What it does</a> |
  <a href="#how-it-works">How it works</a> |
  <a href="#how-it-compares">How it compares</a> |
  <a href="#documentation">Documentation</a> |
  <a href="#contributing">Contributing</a>
</p>

spoondrive shows the document libraries of SharePoint Online as folders of a Linux computer. You sign in once, in a
window of your own browser, and see exactly what that account sees on the web. Files arrive a spoonful at a time: a
program that reads the middle of a large file gets the middle, and little more than that is downloaded.

This version reads. Nothing on SharePoint can be changed through it.

## Quick start

Linux on x64 or arm64, WSL too:

```sh
# 1. Install into ~/.local/bin.
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.1.0/spoondrive-0.1.0-linux-installer.sh | sh

# 2. Sign in. A window of your browser opens, and closes when you are in.
spoondrive login

# 3. Show a library. A part of its name is enough.
spoondrive on finance/doc
```

```
$ ls ~/SharePoint/Finance/Documents
'2026 budget.xlsx'   Notes.txt  'Quarter 3'  'Quarter 4'
```

Or copy the address of a library out of the browser, and do all of it in one step:

```sh
spoondrive on 'https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Forms/AllItems.aspx'
```

There are packages for Debian, Ubuntu, Fedora, openSUSE, Alpine and Arch as well: [Install](docs/install.md).

For a server or a cluster there is an image and a Helm chart: [Containers and Kubernetes](docs/containers.md).

```sh
# Docker Compose
curl -fsSLO https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/compose.yaml && docker compose up -d

# Kubernetes
helm install spoondrive oci://ghcr.io/kanggu12/charts/spoondrive --version 0.1.0 -f values.yaml
```

## What it does

- **Signs in like you do.** The window is your default browser when that is Chrome, Edge, Chromium, Brave or Vivaldi, and
  otherwise one of these, with a profile of its own. Passwords, second factors and company sign-in pages work as always, and
  spoondrive never sees what you type. On WSL it is the browser of Windows.
- **Finds your libraries.** `spoondrive ls` lists the libraries of your sites, with the number of items and the last change.
  Links for sharing and addresses out of the browser work as names.
- **One folder for all.** Everything is in `~/SharePoint/Site/Library`. `on` and `off` make a library appear and disappear
  while programs go on with the others.
- **Reads only what is needed.** What was read once stays on this disk, 5 GB of it unless you say otherwise, and opens again
  without the network. When a file changes on SharePoint, its old copy is not used again.
- **Keeps up with programs that go through everything.** `grep -r`, `find` and `cp -r` ask for one small file after the other.
  spoondrive sees the order they go in and has the next ones ready.
- **Goes on after trouble.** When the network drops or the sign-in runs out, the folder stays. A program in the middle of a
  file waits, and reads on once the network is back or you signed in again. A drive that crashes or hangs starts anew by itself.
- **Never mixes versions.** A file that someone saves while you read it does not turn into half old and half new. The open one
  ends with an error, and opening it again shows the new one.
- **Says how it stands.**

```
$ spoondrive
  Account    minji@contoso.com, contoso.sharepoint.com
  Folder     ~/SharePoint
  Copies     118 MB of 5 GB

  LIBRARY            STATE        SPEED
  Design/Assets      reading  15.6 MB/s
  Finance/Documents  reading     8 MB/s

  FILE                                PARTS                     READ  BY
  Design/Assets/film.mp4              █████▒░░░░░░░░░░  78 of 240 MB  mpv
  Finance/Documents/2026 budget.xlsx  ░░░▒██████▒░░░░▒   40 of 88 MB  soffice.bin
```

PARTS is the file from its start to its end, filled where it was read.

## How it works

One program is both the command and a small service of your own. The service keeps the folder on the system with FUSE, and asks
SharePoint over WebDAV with the cookies of your sign-in: for a folder when one is opened, and for 2 MB pieces of a file as they
are read. It runs at most 6 requests at a time, and when SharePoint asks for a pause, all of them wait.

The browser and spoondrive talk through a pipe that only the two of them have. No port is opened. The cookies are in a file that
only you can read, and `spoondrive logout` deletes them together with the copies. [Internals](docs/internals.md) has the
details.

## How it compares

| | spoondrive | [rclone](https://rclone.org/onedrive/) | [abraunegg/onedrive](https://github.com/abraunegg/onedrive) |
|:---|:---:|:---:|:---:|
| Signs in with | a browser window, and no app | an app that the company may have to approve, or a token copied by hand | an app that the company may have to approve |
| Files show up as | a folder, read on demand | a folder, read on demand | a full copy, kept in sync |
| Libraries of several sites | in one folder | one at a time, or joined by hand | one configuration for each |
| Changes files | no | yes | yes |
| Other storage than Microsoft's | no | yes, dozens | no |
| License | MIT | MIT | GPL-3.0 |

As of December 2026.

## What it runs on

Linux with FUSE 3 on x64 or arm64, as an ordinary user. The sign-in window needs Chrome, Edge, Chromium, Brave or Vivaldi. A server without a
screen needs none of them: there `spoondrive login` [takes the sign-in from the browser of another
computer](docs/install.md#a-server-without-a-screen). It is for SharePoint Online, and works
where the company lets you open SharePoint in the browser of the computer you use.

## Documentation

| Guide | What it covers |
|:---|:---|
| [Install](docs/install.md) | each way to install, update and remove it, WSL, a server without a screen |
| [Containers and Kubernetes](docs/containers.md) | Docker, Compose, a sign-in from a file, and the Helm chart |
| [Commands](docs/commands.md) | every command and option, names and addresses, JSON, exit codes |
| [Internals](docs/internals.md) | sign-in, reading, copies, versions, errors, where everything is kept, the tests |

## Contributing

[CONTRIBUTING.md](.github/CONTRIBUTING.md) has how to build and test, without a SharePoint of your own. What changed is in
[CHANGELOG.md](CHANGELOG.md), and [SECURITY.md](.github/SECURITY.md) says how to report a security problem.

## License

MIT ([LICENSE](LICENSE)). The libraries that spoondrive is built from are in
[THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md). SharePoint is a trademark of Microsoft, which has no part in this
project.
