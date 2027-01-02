# Install

- [Requirements](#requirements)
- [Windows](#windows)
- [The install script for Linux](#the-install-script-for-linux)
- [Packages](#packages)
- [From source](#from-source)
- [WSL](#wsl)
- [A server without a screen](#a-server-without-a-screen)
- [Behind a company proxy](#behind-a-company-proxy)
- [Without systemd](#without-systemd)
- [Completion](#completion)
- [Update](#update)
- [Remove](#remove)

## Requirements

| | |
|:---|:---|
| System | Windows 10 (version 1803 or newer) or 11, Linux, or WSL 2, on x64 or arm64 |
| On Windows, WinFsp | the driver that gives the drive its letter. The setup file and the script bring it along |
| On Linux, FUSE 3 | the package `fuse3`, which provides `fusermount3`. The packages below install it |
| A browser, for the sign-in window | Chrome, Edge, Chromium, Brave or Vivaldi. On WSL the one on Windows is used, and a [server without a screen](#a-server-without-a-screen) needs none |
| On Linux, systemd | optional. With it, the drive starts by itself and is restarted after a crash |

spoondrive runs as an ordinary user. For a whole server or a cluster there are also a container image and a Helm chart:
[Containers and Kubernetes](containers.md).

## Windows

There are two ways to install it, with the same result.

**The setup file.** Download
[spoondrive-0.18.0-windows-setup.exe](https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-windows-setup.exe)
and open it with a double-click. It works on x64 and on Windows 11 on arm64. Everything is in it, so the installation
needs no network. The file is not signed with a certificate, so your browser may ask whether to keep it, and Windows says
that it protected your PC: choose **More info**, then **Run anyway**.

**A line for PowerShell.** Paste it into an ordinary window, not one that runs as an administrator. Windows does not ask
about the publisher then:

```powershell
irm https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-windows-installer.ps1 | iex
```

The script downloads the archive for the computer's processor, and checks its SHA-256 against the list in the release.

Smart App Control, which is on in some installations of Windows 11, can refuse to run programs that are not signed,
whichever way they were installed. It has no exception for a single program.

Either way, the program goes into `%LOCALAPPDATA%\Programs\spoondrive`, that folder into your `Path`, and `spoondrive`
into the Start menu and into **Installed apps**.

If [WinFsp](https://github.com/winfsp/winfsp) is missing, Windows asks once whether it may be installed. That takes the
rights of an administrator, and nothing else here does. The installer of WinFsp comes along as its author signed it, so
nothing more is downloaded.

Then it starts [`spoondrive`](commands.md#spoondrive), which signs you in and lets you choose libraries. They are on `S:`,
or on another free letter if `S:` is taken. `spoondrive folder T:` changes it.

The drive starts each time you sign in to the computer, without a window, and again after a crash. Each person on a
computer has a drive of their own, and nobody else can read it.

The setup file takes two options, for scripts:

| Option | What it does |
|:---|:---|
| `--quiet` | install, and end after that. It has no questions, and ends with 1 if something is in the way |
| `--folder FOLDER` | another folder for the program, at the first installation |

It installs for the person who runs it. A tool that installs programs has to run it as that person, and not as SYSTEM. If
WinFsp is missing, Windows itself asks for an administrator even with `--quiet`, so let the tool install the `.msi` of
[WinFsp](https://github.com/winfsp/winfsp/releases) first.

The line for PowerShell takes variables. Set them before it:

| Variable | What it does |
|:---|:---|
| `$env:SPOONDRIVE_BIN_DIR` | another folder for the program, at the first installation |
| `$env:SPOONDRIVE_VERSION` | another release, such as `v0.18.0` |
| `$env:SPOONDRIVE_BASE_URL` | another place to download from, for a mirror |
| `$env:SPOONDRIVE_SETUP` | `no` ends after the installation |

To install with neither of them, unpack the archive of a [release](https://github.com/kanggu12/spoondrive/releases)
anywhere, run the `.msi` in it, and then `spoondrive.exe`.

The drive belongs to the session that starts it. Windows gives a window that runs as an administrator drives of its own,
which Explorer does not show, so spoondrive starts none there and says so. Only `spoondrive run`, which is for service
managers, starts one anywhere.

### The button for Chrome and Edge

[`spoondrive extension`](commands.md#spoondrive-extension) adds a button to the browser that opens what you see on SharePoint
in Explorer. It is the same command on Linux, for Chrome, Edge and Chromium. The extension comes with the program and not from
a store, so the browser asks for its developer mode. A browser that a company looks after can refuse that.

## The install script for Linux

```sh
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-linux-installer.sh | sh
```

The script downloads the archive for the machine's processor, checks its SHA-256 against the list in the release, and
puts the program into `~/.local/bin`. The manual page and the completions for bash and fish go into `~/.local/share`. It
does not need root.

At a terminal it then starts [`spoondrive`](commands.md#spoondrive), which signs you in and lets you choose libraries.
If the package `fuse3` is missing, that offers to install it. If `~/.local/bin` is not in your `PATH`, the script prints
the line that adds it.

| Variable | What it does |
|:---|:---|
| `SPOONDRIVE_BIN_DIR` | another folder for the program |
| `SPOONDRIVE_VERSION` | another release, such as `v0.18.0` |
| `SPOONDRIVE_BASE_URL` | another place to download from, for a mirror |
| `SPOONDRIVE_SETUP` | `no` ends after the installation. Without a terminal it always ends there |

The variables have to reach the shell that runs the script, so put them after the pipe:

```sh
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.18.0/spoondrive-0.18.0-linux-installer.sh | SPOONDRIVE_BIN_DIR=~/bin sh
```

## Packages

Download the file for your system from the [releases](https://github.com/kanggu12/spoondrive/releases), and install it:

| System | Command |
|:---|:---|
| Debian, Ubuntu | `sudo apt install ./spoondrive-0.18.0-linux-x64.deb` |
| Fedora, RHEL, Rocky Linux | `sudo dnf install ./spoondrive-0.18.0-linux-x64.rpm` |
| openSUSE | `sudo zypper install --allow-unsigned-rpm ./spoondrive-0.18.0-linux-x64.rpm` |
| Alpine | `sudo apk add --allow-untrusted ./spoondrive-0.18.0-linux-x64.apk` |
| Arch Linux | `sudo pacman -U ./spoondrive-0.18.0-linux-x64.pkg.tar.zst` |

On an arm64 machine, the names end in `arm64` instead of `x64`. The packages also install `fuse3`, the manual page, and
the completions for bash, zsh and fish. Then run `spoondrive`.

Every file of a release is signed with its build record. With the [GitHub CLI](https://cli.github.com) you can check
that a file was built from this repository:

```sh
gh attestation verify spoondrive-0.18.0-linux-x64.deb --repo kanggu12/spoondrive
```

## From source

With Go 1.26 or newer:

```sh
go install github.com/kanggu12/spoondrive/cmd/spoondrive@latest
```

On Windows, install [WinFsp](https://github.com/winfsp/winfsp/releases) too, and the program that starts the drive
without a window:

```powershell
go install github.com/kanggu12/spoondrive/cmd/spoondrive@latest
go install -ldflags -H=windowsgui github.com/kanggu12/spoondrive/cmd/spoondrivew@latest
```

## WSL

On WSL 2, everything runs in Linux except the sign-in window. That is your default browser on Windows, or Edge or Chrome
if the default one cannot be used. `spoondrive open` shows the folder in Explorer. Other Windows programs find it under
`\\wsl.localhost\`, below the name of the distribution. They can save there too, in the folders that you [open for that](commands.md#spoondrive-write).

For a drive letter, install spoondrive [on Windows](#windows) instead. The two do not disturb each other.

The drive starts by itself if systemd is on, which is the default in new installations of Ubuntu. To turn it on in
another distribution, add this to `/etc/wsl.conf` and run `wsl --shutdown` on Windows. Without systemd, run
`spoondrive up` after each start of WSL.

```ini
[boot]
systemd=true
```

## A server without a screen

Run `spoondrive` there as well. When it finds no screen, it prints a line for another computer, any that has a
browser. That line opens a sign-in window on that computer, and puts a code on its clipboard once you are signed in.
Paste the code at the server, and you are done.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/server-sign-in-dark.svg">
    <img alt="Signing in on a server without a screen, in three steps. On the server, spoondrive login prints one line to copy and waits. On your computer you paste the line: your browser opens to sign in, and a code goes to the clipboard. On the server you paste the code, and it is signed in and lists the libraries." src="assets/server-sign-in-light.svg">
  </picture>
</p>

```
$ spoondrive login
  Window     none, because this computer has no screen

Sign in on any computer with a browser. One line there opens a window, and puts
a code on the clipboard once you are signed in.

  On Windows:

    powershell -c "irm https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.0/scripts/signin.ps1 | iex"

  On macOS or Linux:

    curl -fsSL https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.0/scripts/signin.sh | bash

  With spoondrive, also on WSL:

    spoondrive login --copy

Paste the code here and press Enter. It does not show.
If you can run nothing there, type ? and press Enter.

  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  14 in 6 sites
```

The code contains the two session cookies of your sign-in. Until they expire, anyone who has them can open what you can
open, so handle the code like a password. The server keeps them in a file that only you can read.

The two scripts, [signin.ps1](../scripts/signin.ps1) and [signin.sh](../scripts/signin.sh), install nothing. They open
Chrome, Edge, Brave, Vivaldi or Chromium with a profile of its own, and never see your password. At the end the window
says that you are signed in, and the script ends when you close it. On Windows the code stays out of the clipboard
history.

### With nothing but a browser

If you can run none of these lines on the other computer, its browser is enough. `?` prints these steps at the server
too:

1. Open `https://www.office.com/launch/sharepoint` and sign in.
2. Press F12 (Cmd-Option-I on a Mac), choose **Network**, and load the page again.
3. Right-click the first line of the list, and choose **Copy**, **Copy as cURL**.
4. Paste it at the server.

### Other ways to get the sign-in there

| If | Then |
|:---|:---|
| you can reach the server with SSH | send the sign-in straight there: `spoondrive login --print \| ssh server spoondrive login --stdin` |
| the same, but the computer with the browser does not have spoondrive | use one of the two lines below this table |
| that computer has only Firefox or Safari | use [its developer tools](#with-nothing-but-a-browser) |
| your company blocks scripts or the remote control of browsers | use them as well. If the browser offers a cmd and a bash format, both work |
| you cannot paste at the server, as on some consoles | use a file: `spoondrive login --print > code` on the computer with the browser, then `spoondrive login --stdin < code` on the server |
| the server has a screen but no suitable browser | run `spoondrive login`. It says what is missing and continues with the same steps |

From macOS or Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.0/scripts/signin.sh | bash -s -- --print | ssh server spoondrive login --stdin
```

From Windows:

```powershell
powershell -c "& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kanggu12/spoondrive/v0.18.0/scripts/signin.ps1))) -Print" | ssh server spoondrive login --stdin
```

## Behind a company proxy

On Windows, spoondrive takes the proxy from the settings of Windows, as the browser does: the address that is written
there, or the script of your company. It notices a change within a minute.

On Linux, `spoondrive login` and the drive use the variables `HTTPS_PROXY` and `NO_PROXY` of your shell. The drive reads
them when it is started, so run `spoondrive down` and `spoondrive up` after you change them. On Windows, these variables
come before the settings if they are there.

Many company proxies answer with a certificate of their own. On Windows, spoondrive trusts the same ones as the browser.
On Linux the browser trusts it because of a company setting, but the system may not, and then spoondrive says `this computer does not know the certificate`. Ask your IT department for the
certificate as a file, and add it to the system:

| System | Copy the file to | Then run |
|:---|:---|:---|
| Debian, Ubuntu | `/usr/local/share/ca-certificates/`, with a name that ends in `.crt` | `sudo update-ca-certificates` |
| Fedora, RHEL, Rocky Linux | `/etc/pki/ca-trust/source/anchors/` | `sudo update-ca-trust` |

Run `spoondrive down` and `spoondrive up` afterwards. In a container, mount the file and set `SSL_CERT_FILE` to its
path.

## Without systemd

`spoondrive up` runs the drive in the background until the computer is turned off. To let another service manager start
it and keep it running, use [`spoondrive run`](commands.md#spoondrive-run). It stays in the foreground, and can read the
sign-in from a file.

## Completion

The packages install the completion for bash, zsh and fish, and the script for bash and fish. For another installation,
add the line for your shell:

| Shell | File | Line |
|:---|:---|:---|
| bash | `~/.bashrc` | `source <(spoondrive completion bash)` |
| zsh | `~/.zshrc`, after `compinit` | `source <(spoondrive completion zsh)` |
| fish | `~/.config/fish/config.fish` | `spoondrive completion fish \| source` |
| PowerShell | the file that `$PROFILE` names | `spoondrive completion powershell \| Out-String \| Invoke-Expression` |

PowerShell has no such file at first, and Windows PowerShell runs none until it is allowed to run your own. These lines
see to both, and add the completion:

```powershell
Set-ExecutionPolicy -Scope CurrentUser RemoteSigned
if (-not (Test-Path $PROFILE)) { New-Item -Type File -Force $PROFILE }
Add-Content $PROFILE 'spoondrive completion powershell | Out-String | Invoke-Expression'
```

## Update

Install the new version the same way as the first one. On Windows the drive comes back with it by itself, and it does not
matter whether you take the setup file or the line for PowerShell. While a program has a file open in the drive, nothing
changes, and you are told which program that is. The setup file waits until you have closed it.

On Linux, run `spoondrive up` afterwards. Until then the drive keeps running the old version, and `spoondrive` reminds you
of it.

## Remove

On Windows, use **Installed apps** in the settings. That stops the drive, signs out, and deletes the settings, the copies
and the program. WinFsp has an entry of its own there, because other programs may use it. If you unpacked the archive
yourself, run `spoondrive reset` and delete the folder.

On Linux:

```sh
spoondrive reset
```

[`reset`](commands.md#spoondrive-reset) stops the drive, removes it from systemd, signs out, takes the button away from the
browsers, and deletes the settings, the copies, the log and the folder `~/SharePoint` if it is empty. Then remove the package, or the files of the script:

```sh
rm ~/.local/bin/spoondrive ~/.local/share/man/man1/spoondrive.1.gz \
  ~/.local/share/bash-completion/completions/spoondrive ~/.local/share/fish/vendor_completions.d/spoondrive.fish
```
