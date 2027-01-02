<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img alt="spoondrive" src="docs/assets/logo-light.svg" width="380">
  </picture>
</p>

<p align="center">
  <b>SharePoint as a folder on Linux and a drive on Windows, signed in through your browser.</b><br>
  What you can open on the web, every program can read. No app to register, no admin to ask.
</p>

<p align="center">
  <a href="https://github.com/kanggu12/spoondrive/actions/workflows/ci.yml"><img alt="CI status" src="https://github.com/kanggu12/spoondrive/actions/workflows/ci.yml/badge.svg"></a>
  <a href="https://github.com/kanggu12/spoondrive/releases"><img alt="Release v0.18.0" src="docs/assets/badges/release.svg"></a>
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
  <img alt="A recording of a terminal. spoondrive shows its logo, lists its three steps and waits for Enter. A window of Chromium opens, and it says who signed in and lists six libraries in four sites with a number. Below that are examples of what to type. The numbers 1 and 3 put two of them into the folder SharePoint of the home folder, and a list of the commands for every day follows. ls lists the files of Finance/Documents. Then spoondrive alone shows both libraries being read with their speed, and for each open file a bar with the parts that were read, how much of it that is, and the program that reads it." src="docs/assets/demo-dark.webp">
</p>

spoondrive puts the document libraries of SharePoint Online into a folder on Linux, and onto a drive letter on Windows.
You sign in once, in a window of your own browser, and every program can then read the files that your account can open
on the web. Only the parts that a program reads are downloaded, so a file of any size opens without fetching all of it.

Everything is for reading only until you open a folder with `spoondrive write on`. Programs can then save in it, and
everybody who can open the folder on SharePoint sees the files there a few seconds later.

## Quick start

Windows 10 or 11 (on arm64, Windows 11): download the
[setup file](https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-windows-setup.exe) and open
it. It is not signed, so Windows asks first: choose **More info**, then **Run anyway**. The other way is this line in an
ordinary PowerShell window (not as an administrator):

```powershell
irm https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-windows-installer.ps1 | iex
```

Linux on x64 or arm64, or WSL 2:

```sh
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-linux-installer.sh | sh
```

Each of them installs the program and takes you through the rest: you sign in, in a window of your browser, and choose the
libraries that you want on `S:` or in `~/SharePoint`. You can stop at any point, and `spoondrive` goes on from there.
Windows asks once whether WinFsp may be installed, the driver that gives the drive its letter.

Docker Compose, for everybody on a server:

```sh
curl -fsSLO https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.0/compose.yaml
docker compose up -d
docker compose exec spoondrive spoondrive   # sign in, and choose what is in /srv/spoondrive/SharePoint
```

If the package `fuse3` is missing on Linux, spoondrive offers to install it. A server needs no screen and no browser: you
get a line to run on your own computer, and paste the code that it gives you.
[Install](docs/install.md) has the packages for each distribution, and [Containers and Kubernetes](docs/containers.md)
the Helm chart.

## What it does

```sh
spoondrive                   # what is on, and what is being read right now
spoondrive ls                # the libraries that you can open
spoondrive on 'https://…'    # turn one on by its address or a sharing link
spoondrive off finance/doc   # take it out of the folder
spoondrive find budget 2026  # files by name, in all of it, without opening a folder
spoondrive search 'travel'   # files by what is in them, also PDFs
spoondrive read FILE         # the text of a document, without its pictures
spoondrive write on FOLDER   # let programs save in this folder, and in no other
spoondrive offline on FOLDER # keep all of it on this computer, for the train
spoondrive folder T:         # another letter on Windows, or another folder on Linux
spoondrive doctor            # find out why something does not work
spoondrive help              # all commands. man spoondrive has every detail
spoondrive reset             # start over, as after the installation
```

- **One command to begin.** It signs you in and lists your libraries. Type their numbers or a part of a name, and they
  are in the folder. `spoondrive reset` takes everything back.
- **Signs in the way you do.** The window is your own browser, so passwords, second factors and the sign-in page of your
  company work as always. spoondrive never sees what you type.
- **Puts every site into one place.** Libraries, single folders and your OneDrive for work appear as
  `S:\Site\Library` or `~/SharePoint/Site/Library`. Turning one on or off does not disturb programs that use the others.
- **Downloads only what is read**, in pieces of 2 MB, from files of any size. They stay on this disk, up to 5 GB unless
  you change it, and open again without the network.
- **Remembers the folders that you saw.** They open at once after a restart, and also without a network.
- **Finds files in large libraries.** `spoondrive find` goes through 100,000 names in 4 ms, `search` finds files by what
  is in them, and `read` prints the text of Office files and PDFs. None of them downloads more than it needs.
- **Stays below the limits of Microsoft.** It never sends more than 2,400 requests in 5 minutes, whatever your programs
  do. Microsoft takes 3,000 from one person before it slows them down. Drives of yours on several computers share that.
- **Saves where you allow it.** A file that you save is on this disk before the program goes on, and
  stays there until SharePoint has it, over a crash and without a network. If somebody else changed it meanwhile, both
  versions stay.
- **Deletes and moves only where you allow that too.** What is deleted goes to the recycle bin of SharePoint, and only in
  the version that you saw. After 100 files in 10 minutes it stops, and you decide how to go on.
- **Shows what others do.** A folder that is open in Explorer or in a file manager of Linux changes by itself when
  somebody else adds, saves or deletes something in it. In a folder where you allowed saving, a notification says who
  has the document open that you are opening, and who has saved it meanwhile.
- **Goes along when others tidy up.** If somebody renames or moves the folder that you work in, your windows and programs go
  on in the new place. The folder that you opened for saving stays open under its new name. If somebody deletes a folder,
  what you save is not lost: it brings the folder back.
- **One press to the browser.** `spoondrive web`, the menu of Explorer and the notifications open a document where several
  people can write in it at the same time.
- **One press back from it.** A button for Chrome and Edge opens the folder that a page of SharePoint shows, and the menu of
  a link opens what somebody has sent you. `spoondrive extension` adds it, and `spoondrive open` takes such links too.
- **Fetches ahead.** `grep -r`, `find` and `cp -r` open thousands of small files one after another. spoondrive sees the
  order and has the next ones ready.
- **Renews your sign-in.** When it ends while you work, the browser signs in again without a window. If Microsoft wants
  to see you, a notification has a button for that. The file that you opened waits, and then opens.
- **Keeps working through trouble.** When the network drops, the folder stays. A program in the middle of a file waits for
  up to two minutes, and reads on once you are back.
- **Never mixes two versions.** When someone saves a file while you read it, the read ends with an error instead of
  returning half of each.
- **Shows what is going on.** For each open file: which parts were read, how fast, and by which program.
- **Works for agents and scripts too.** An agent can answer a question about a whole library with a few requests,
  through an [MCP server](docs/mcp.md) with a tool for everything above. Scripts have JSON from every command, and [HTTP
  on a Unix socket](docs/api.md). An agent can ask you to sign in, and never sees the sign-in.
- **Comes back by itself.** The drive starts when you sign in to the computer, and again after a crash or when it hangs.
- **Fits servers and clusters.** `spoondrive run` works without systemd, and the Helm chart gives the libraries to pods
  as a volume.

## How it works

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/how-it-works-dark.svg">
    <img alt="Your programs read one folder, ~/SharePoint, or on Windows the drive S:. spoondrive, a small service of your own, fetches the 2 MB pieces that they read, with 6 requests at most, keeps copies on this disk, reads ahead in the order of the program, and tries again after trouble. It asks SharePoint Online for every site that you can open. The sign-in comes from a window of your browser through a pipe, or for a server without a screen from your PC as one line to paste." src="docs/assets/how-it-works-light.svg">
  </picture>
</p>

The same program is the command that you type and a small service that runs as you. The service mounts the folder with
FUSE, or the drive with [WinFsp](https://github.com/winfsp/winfsp), and talks to SharePoint over WebDAV, with the
session of your sign-in: one request for a folder when it is opened, and one for each 2 MB of a file as it is read, or
for each 8 MB of a long one. No more than 6 requests run at a time, and when SharePoint asks for a pause, all of them
wait.

The browser hands the session over through a pipe between the two programs, so no port is opened. It is kept in a file
that only you can read, on Windows also encrypted, and `spoondrive logout` deletes it together with the copies.
[Internals](docs/internals.md) goes deeper: reading ahead, versions, errors, speed, and where everything is kept.

## How it compares

| | spoondrive | [rclone](https://rclone.org/onedrive/) | [abraunegg/onedrive](https://github.com/abraunegg/onedrive) |
|:---|:---:|:---:|:---:|
| Signs in with | a browser window, and no app | an app that the company may have to approve, or a token copied by hand | an app that the company may have to approve |
| Files show up as | a folder, read on demand | a folder, read on demand | a full copy, kept in sync |
| Libraries of several sites | in one folder | one at a time, or joined by hand | one configuration for each |
| Changes files | in the folders that you open for it | yes | yes |
| Other storage than Microsoft's | no | yes, dozens | no |
| License | MIT | MIT | GPL-3.0 |

As of December 2026.

## What it runs on

| | |
|:---|:---|
| Windows | 10 (version 1803 or newer) and 11, on x64 or arm64, with WinFsp, which the setup file brings along. An administrator is needed once, for that driver |
| Linux | x64 or arm64 with FUSE 3, also in WSL 2. It runs without root |
| Browser | Chrome, Edge, Chromium, Brave or Vivaldi for the sign-in window. On a server none: any browser on another computer does |
| SharePoint | SharePoint Online and OneDrive for work, where your company lets you open them in a browser |
| Containers | Docker and Compose on Linux, Kubernetes 1.25 or newer with Helm 3.14 or newer |

## Documentation

| Guide | What it covers |
|:---|:---|
| [Install](docs/install.md) | the setup file and the script for Windows, the script and packages for Linux, WSL, a server without a screen, company proxies, updating, removing |
| [Containers and Kubernetes](docs/containers.md) | Docker, Compose, a sign-in from a file, the Helm chart |
| [Commands](docs/commands.md) | every command and option, names and addresses, exit codes |
| [Agents and editors](docs/mcp.md) | the MCP server: connecting a client, and its tools |
| [Scripts and programs](docs/api.md) | JSON from every command, errors, HTTP on a Unix socket |
| [Troubleshooting](docs/troubleshooting.md) | what each message means and what to do, from the sign-in to a slow folder |
| [Internals](docs/internals.md) | the sign-in, reading, copies, versions, speed, where everything is kept, the tests |

## Contributing

[CONTRIBUTING.md](.github/CONTRIBUTING.md) has how the pieces fit, how to build and test without a SharePoint of your
own, and what a change needs. Report a problem in [Issues](https://github.com/kanggu12/spoondrive/issues/new/choose),
which asks for the output that helps; see what changed in [CHANGELOG.md](CHANGELOG.md), and report security problems as
[SECURITY.md](.github/SECURITY.md) says.

## License

MIT ([LICENSE](LICENSE)). The libraries spoondrive is built from are listed with their licenses in
[THIRD_PARTY_NOTICES.md](docs/THIRD_PARTY_NOTICES.md).

On Windows, spoondrive uses [WinFsp](https://github.com/winfsp/winfsp), and the archive carries its installer unchanged:
WinFsp - Windows File System Proxy, Copyright (C) Bill Zissimopoulos.

SharePoint and OneDrive are trademarks of Microsoft. spoondrive is not affiliated with or endorsed by Microsoft.
