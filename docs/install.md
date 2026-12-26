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

On WSL 2 everything runs in Linux but the sign-in, which opens a window of your default browser on Windows, or of Edge or Chrome
when that one cannot be used. `spoondrive open` shows the folder in the Explorer, and other programs of Windows find it under
`\\wsl.localhost\` with the name of the distribution.

The drive comes up by itself when systemd is on, as it is in new installations of Ubuntu. Otherwise add this to `/etc/wsl.conf`
and run `wsl --shutdown` on Windows, or run `spoondrive up` after each start:

```ini
[boot]
systemd=true
```

## A server without a screen

The sign-in needs a browser, and a server has none. Take it from a computer that has one:

1. Open your SharePoint in the browser, press F12 and choose the tab Network.
2. Load the page again and click the first line, which has the address of the page.
3. Under Request Headers, copy the value of `Cookie`.
4. On the server, run this, paste it and press Enter:

```sh
spoondrive login contoso.sharepoint.com --stdin
```

The value is as good as your password until it runs out. spoondrive takes the two cookies out of it that it needs, and keeps them
in a file that only you can read.

Without systemd, `spoondrive run` keeps the drive up under whatever starts services there, and takes the value from a file:
[`spoondrive run`](commands.md#spoondrive-run).

## Update

Install the new version the same way. The one that runs stays until the next start. `spoondrive up` changes to the new one, and
`spoondrive` says so when that is due.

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

What stays are the settings in `~/.config/spoondrive`, the log in `~/.local/state/spoondrive`, and the empty folder `~/SharePoint`.
