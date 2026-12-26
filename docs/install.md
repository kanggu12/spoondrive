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

`spoondrive login` needs neither a window nor a browser there. It says what to do in the browser of any other computer, also one with
Windows or macOS, and waits for the sign-in:

```
$ spoondrive login
  Window     none, because this computer has no screen

Sign in with the browser of any computer:

  1. Open this address there, and sign in when it asks:

       https://www.office.com/launch/sharepoint

  2. Press F12, choose Network, and load the page again.
  3. Right-click the first line of the list, and choose Copy, Copy as cURL.

Paste it here and press Enter. It does not show.

  Sign-in    Minji Kim, minji@contoso.com, contoso.sharepoint.com
  Libraries  14 in 6 sites
```

Where the browser offers it for cmd and for bash, either will do. What is copied is as good as your password until it runs out.
spoondrive takes the two cookies out of it that it needs, and keeps them in a file that only you can read.

When the other computer has spoondrive too, one line there does all of it. Its window opens, and the sign-in goes to the server:

```sh
spoondrive login --print | ssh server spoondrive login --stdin
```

Without systemd, `spoondrive run` keeps the drive up under whatever starts services there, and takes the sign-in from a file:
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

What stays are the settings in `~/.config/spoondrive`, the log and a few files without anything of yours in
`~/.local/state/spoondrive`, and the empty folder `~/SharePoint`.
