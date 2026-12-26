# Install

spoondrive needs Linux on x64 or arm64, with FUSE 3. For the sign-in it uses Chrome, Edge, Chromium, Brave or Vivaldi.

## The script

```sh
curl -fsSL https://github.com/kanggu12/spoondrive/releases/download/v0.1.0/spoondrive-0.1.0-linux-installer.sh | sh
```

It checks the download against the checksums of the release, and puts the program into `~/.local/bin`, with the manual page and
the completions for bash and fish into `~/.local/share`. It needs no root. When the package `fuse3` or a browser for the sign-in
is missing, it says how to install it.

| Setting | What it does |
|:---|:---|
| `SPOONDRIVE_BIN_DIR` | put the program somewhere else |
| `SPOONDRIVE_VERSION` | install another release |
| `SPOONDRIVE_BASE_URL` | download from a mirror |

## Packages

From the [releases](https://github.com/kanggu12/spoondrive/releases):

| System | Command |
|:---|:---|
| Debian, Ubuntu | `sudo apt install ./spoondrive-0.1.0-linux-x64.deb` |
| Fedora, RHEL, Rocky | `sudo dnf install ./spoondrive-0.1.0-linux-x64.rpm` |
| openSUSE | `sudo zypper install --allow-unsigned-rpm ./spoondrive-0.1.0-linux-x64.rpm` |
| Alpine | `sudo apk add --allow-untrusted ./spoondrive-0.1.0-linux-x64.apk` |
| Arch | `sudo pacman -U ./spoondrive-0.1.0-linux-x64.pkg.tar.zst` |

They bring `fuse3`, the manual page and the completions for bash, zsh and fish. On an arm64 machine the names have `arm64` in place
of `x64`.

## Containers

For a whole machine or a cluster there are an image and a Helm chart: [Containers and Kubernetes](containers.md).

## From source

With Go 1.26 or newer:

```sh
go install github.com/kanggu12/spoondrive/cmd/spoondrive@latest
```

## Completion

The packages bring it for all three shells, and the script for bash and fish. Otherwise add one of these to the file that your shell
reads at its start:

| Shell | File | Line |
|:---|:---|:---|
| bash | `~/.bashrc` | `source <(spoondrive completion bash)` |
| zsh | `~/.zshrc`, after `compinit` | `source <(spoondrive completion zsh)` |
| fish | `~/.config/fish/config.fish` | `spoondrive completion fish \| source` |

## WSL

On WSL 2 everything runs in Linux except the sign-in, which opens a window of your default browser on Windows, or of Edge or Chrome
when that one cannot be used. `spoondrive open` shows the folder in the Explorer, and other programs of Windows find it under
`\\wsl.localhost\` with the name of the distribution.

The drive comes up by itself when systemd is on, as it is in new installations of Ubuntu. Otherwise add this to `/etc/wsl.conf`
and run `wsl --shutdown` on Windows, or run `spoondrive up` after each start:

```ini
[boot]
systemd=true
```

## A server without a screen

`spoondrive login` needs neither a window nor a browser there. It shows a line to run on any computer that has a browser, and waits. The
line opens a window there, and once you are signed in it leaves a code on the clipboard. Paste that, and the server is signed in:

```
$ spoondrive login
  Window     none, because this computer has no screen

Sign in on any computer with a browser. One line there opens a window, and puts
a code on the clipboard once you are signed in.

  On Windows:

    powershell -c "irm https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/scripts/signin.ps1 | iex"

  On macOS or Linux:

    curl -fsSL https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/scripts/signin.sh | bash

  With spoondrive, also on WSL:

    spoondrive login --copy

Or with nothing but the browser there:

  1. Open https://www.office.com/launch/sharepoint and sign in.
  2. Press F12 (Cmd-Option-I on a Mac), choose Network, and load the page again.
  3. Right-click the first line of the list, and choose Copy, Copy as cURL.

Paste it here and press Enter. What you paste is not shown.

  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  14 in 6 sites
```

The code is the two cookies of the sign-in. It is as good as your password until it runs out, and the server keeps it in a file that
only you can read. The two scripts install nothing: [signin.ps1](../scripts/signin.ps1) and [signin.sh](../scripts/signin.sh) open
Chrome, Edge, Brave, Vivaldi or Chromium with a profile of its own, and the password stays in there. On Windows the code is kept out of the
history of the clipboard.

| When | What brings the sign-in to the server |
|:---|:---|
| ssh reaches the server from there | `spoondrive login --print \| ssh server spoondrive login --stdin`, without a clipboard |
| the same, without spoondrive on that computer | one of the two lines below the table |
| the company allows no scripts, or has turned off remote debugging in the browser | Copy as cURL, which the scripts then explain too. Where the browser offers it for cmd and for bash, either will do |
| the browser there is Firefox or Safari | Copy as cURL |
| nothing can be pasted at the server, as on some consoles | a file: `spoondrive login --print > code` there, and `spoondrive login --stdin < code` on the server |
| the server has a screen, but no browser for the window, or one that does not start | the same steps. `spoondrive login` says why, and goes on with them |

From macOS or Linux, and from Windows, straight to a server that ssh reaches:

```sh
curl -fsSL https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/scripts/signin.sh | bash -s -- --print | ssh server spoondrive login --stdin
```

```powershell
powershell -c "& ([scriptblock]::Create((irm https://raw.githubusercontent.com/kanggu12/spoondrive/v0.1.0/scripts/signin.ps1))) -Print" | ssh server spoondrive login --stdin
```

## Behind the proxy of a company

`spoondrive login` and the drive use `HTTPS_PROXY` and `NO_PROXY` of the shell. The drive takes them over at `spoondrive up`.

Many of these proxies answer with a certificate of the company. A browser knows it from the company's settings, and the system often does
not: spoondrive then says `this computer does not know the certificate`. Your IT has the certificate as a file. On Debian and Ubuntu put it
into `/usr/local/share/ca-certificates/` with the ending `.crt` and run `sudo update-ca-certificates`; on Fedora and RHEL put it into
`/etc/pki/ca-trust/source/anchors/` and run `sudo update-ca-trust`. Then `spoondrive down` and `spoondrive up`. For a container, mount
the file and name it in the variable `SSL_CERT_FILE`.

## Without systemd

`spoondrive run` keeps the drive up under whatever starts services there, and takes the sign-in from a file:
[`spoondrive run`](commands.md#spoondrive-run).

## Update

Install the new version the same way. A drive that is running stays on the old version until `spoondrive up`, and `spoondrive` tells
you when that is needed.

## Remove

```sh
spoondrive down
spoondrive logout
```

These stop the drive, take it from systemd, and delete the sign-ins, the browser profile, the list of libraries and the copies.
Then remove the package, or what the script installed:

```sh
rm ~/.local/bin/spoondrive ~/.local/share/man/man1/spoondrive.1.gz \
  ~/.local/share/bash-completion/completions/spoondrive ~/.local/share/fish/vendor_completions.d/spoondrive.fish
```

What stays are the settings in `~/.config/spoondrive`, the log and a few files without anything of yours in
`~/.local/state/spoondrive`, and the empty folder `~/SharePoint`.
