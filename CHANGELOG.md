# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one that only
fixes raises the patch number. Each release's section here is its release notes.

## [0.1.0] - 2026-12-27

The first version: SharePoint as a folder on Linux, for reading, signed in through your browser.

### Added

- `spoondrive login` signs in with a window of your default browser: Chrome, Edge, Chromium, Brave or Vivaldi, on WSL that of
  Windows. No app has to be registered. On a server without a screen it takes the sign-in from another computer: a line for
  Windows, macOS or Linux opens a window there and leaves a code to paste, and `spoondrive login --print` sends it over SSH.
- `spoondrive ls` finds the libraries of all sites, and `spoondrive on` and `off` show them in `~/SharePoint` and take them out.
  `on` also takes addresses from the browser and sharing links.
- Files are read in pieces as programs ask for them, and copies stay on the disk up to a limit (`spoondrive cache`).
- Programs that go through many small files, such as `grep -r` and `cp -r`, have the next ones ready when they get there.
- The folder stays when the network drops or the sign-in runs out, and programs read on after it. With systemd, a drive that crashes or
  hangs is restarted.
- `spoondrive status` shows what is being read and by which program, `spoondrive log` what happened, and `spoondrive doctor` what is
  missing on this computer. `ls`, `status` and `doctor` print JSON.
- `spoondrive run` keeps the drive up in the foreground, with a sign-in from a file and the libraries that it is given.
- A container image for x64 and arm64, a Compose file, and a Helm chart that shows the libraries to the pods of a cluster.
- Packages for Debian, Fedora, openSUSE, Alpine and Arch, an install script, a manual page, and completions for bash, zsh and fish.
