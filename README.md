<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img alt="spoondrive" src="docs/assets/logo-light.svg" width="380">
  </picture>
</p>

<p align="center">
  <b>SharePoint as a folder, signed in through your browser.</b><br>
  If you can open it on the web, you can open it in a folder. No app to register, nobody to ask.
</p>

<p align="center">
  <a href="https://github.com/kanggu12/spoondrive/actions/workflows/ci.yml"><img alt="CI status" src="https://github.com/kanggu12/spoondrive/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/kanggu12/spoondrive/releases"><img alt="Release v0.1.0" src="docs/assets/badges/release.svg"></a>
  <a href="LICENSE"><img alt="License: MIT" src="docs/assets/badges/license.svg"></a>
  <a href="https://github.com/kanggu12/spoondrive/pkgs/container/spoondrive"><img alt="Container image for x64 and arm64" src="docs/assets/badges/image.svg"></a>
  <a href="docs/containers.md#kubernetes"><img alt="Helm chart" src="docs/assets/badges/chart.svg"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> |
  <a href="#what-it-does">What it does</a> |
  <a href="#how-it-works">How it works</a> |
  <a href="#how-it-compares">How it compares</a> |
  <a href="#what-it-runs-on">What it runs on</a> |
  <a href="#documentation">Documentation</a> |
  <a href="#contributing">Contributing</a>
</p>

<p align="center">
  <img alt="A recording of a terminal. spoondrive login opens a window of Chromium, says who signed in, and lists six libraries in four sites. spoondrive on finance/doc design/assets shows two of them in the folder SharePoint of the home folder. ls lists the files of Finance/Documents. Then spoondrive alone shows both libraries being read with their speed, and for each open file a bar with the parts that were read, how much of it that is, and the program that reads it." src="docs/assets/demo-dark.webp">
</p>

spoondrive shows the document libraries of SharePoint Online as folders on a Linux computer. You sign in once, in a
window of your own browser, and see exactly what that account sees on the web. Files arrive a spoonful at a time: a
program that reads the middle of a large file gets the middle, and little more than that is downloaded.

This version is read-only. It cannot change anything on SharePoint.

## Quick start

Linux on x64 or arm64, WSL too:

```sh
# 1. Install into ~/.local/bin.
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.1.0/spoondrive-0.1.0-linux-installer.sh | sh
export PATH="$HOME/.local/bin:$PATH"   # this shell; the installer says if yours needs it

# 2. Sign in. A window of your browser opens, and closes when you are in.
spoondrive login

# 3. Show a library. A part of its name is enough.
spoondrive on finance/doc
```

The files are in `~/SharePoint/Finance/Documents` now, for every program. On a new system one more package can be missing,
`fuse3`: the installer shows the command for it.

Or copy the address of a library from the browser, and do steps 2 and 3 in one:

```sh
spoondrive on 'https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Forms/AllItems.aspx'
```

There are packages for Debian, Ubuntu, Fedora, openSUSE, Alpine and Arch as well: [Install](docs/install.md).

With Docker Compose, for a whole server:

```sh
curl -fsSLO https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/compose.yaml
docker compose up -d
docker compose exec spoondrive spoondrive login
docker compose exec spoondrive spoondrive on finance/documents
```

There `login` needs no browser: it [takes the sign-in from another computer](docs/install.md#a-server-without-a-screen). The files are in
`/srv/spoondrive/SharePoint`. For Kubernetes there is a Helm chart: [Kubernetes](docs/containers.md#kubernetes).

## What it does

- **Signs in like you do.** The window is your default browser when that is Chrome, Edge, Chromium, Brave or Vivaldi, and
  otherwise one of these. It has a profile of its own, so the first time you sign in there once. Passwords, second factors and
  company sign-in pages work as always, and spoondrive never sees what you type. On WSL it is the browser of Windows.
- **Finds your libraries.** `spoondrive ls` lists the libraries of your sites, with the number of items and the last change.
  A sharing link or an address from the browser works in place of a name.
- **One folder for all.** Everything is in `~/SharePoint/Site/Library`. `on` and `off` make a library appear and disappear
  while programs go on with the others.
- **Reads only what is needed.** What you have read stays on this disk, up to 5 GB unless you change it, and opens again
  without the network. When a file changes on SharePoint, its old copy is not used again.
- **Keeps up with programs that go through everything.** `grep -r`, `find` and `cp -r` ask for one small file after the other.
  spoondrive sees the order they go in and has the next ones ready.
- **Goes on after trouble.** When the network drops or the sign-in runs out, the folder stays. A program in the middle of a
  file waits, and reads on once the network is back or you signed in again. With systemd, a drive that crashes or hangs is
  restarted. Your company decides how long a sign-in lasts, and `spoondrive login` renews it.
- **Never mixes versions.** A file that someone saves while you read it does not turn into half old and half new. The open one
  ends with an error, and opening it again shows the new one.
- **Shows what is going on.** `spoondrive` alone shows what is being read, how fast, and by which program, as at the end of the picture
  above. The bar is the file from its start to its end, filled where it was read.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-it-works-dark.svg">
    <img alt="Your programs read one folder, ~/SharePoint. spoondrive, a small service of your own, fetches the 2 MB pieces that they read, with 6 requests at most, keeps copies on this disk, reads ahead in the order of the program, and tries again after trouble. It asks SharePoint Online for every site that you can open. The sign-in comes from a window of your browser through a pipe, or for a server without a screen from your PC as one line to paste." src="docs/assets/how-it-works-light.svg">
  </picture>
</p>

The same program is the command and a small service that runs as you. The service mounts the folder with FUSE, and asks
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

Questions, problems and ideas are welcome in the [issues](https://github.com/kanggu12/spoondrive/issues).
[CONTRIBUTING.md](.github/CONTRIBUTING.md) has how to build and test, without a SharePoint of your own. What changed is in
[CHANGELOG.md](CHANGELOG.md), and [SECURITY.md](.github/SECURITY.md) says how to report a security problem.

## License

MIT ([LICENSE](LICENSE)). The libraries that spoondrive is built from are in
[THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md). SharePoint is a trademark of Microsoft, which has no part in this
project.
