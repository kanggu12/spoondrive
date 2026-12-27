# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one that only
fixes raises the patch number. Each release's section here is its release notes.

## [0.2.0] - 2026-12-27

Agents, editors and scripts can now do everything that you do with the commands.

### Added

- `spoondrive mcp`, a server for the [Model Context Protocol](https://modelcontextprotocol.io) with 14 tools: the status, the
  libraries, turning them on and off, signing in through a window of your browser, the drive, the copies, the log and the check for
  problems. `--read-only` offers only the tools that change nothing.
  [Agents and editors](https://github.com/kanggu12/spoondrive/blob/v0.2.0/docs/mcp.md) shows how to connect a client.
- `--json` for every command that has an answer. Errors are JSON then too, with what is wrong and what helps.
- HTTP on the Unix socket of the drive, with the same answers:
  [Scripts and programs](https://github.com/kanggu12/spoondrive/blob/v0.2.0/docs/api.md). The status now says where the socket is.
- `spoondrive log -n COUNT` prints as many lines as you want.

### Changed

- With `--json`, errors go to standard error as JSON and no longer as text. Times are in UTC and whole seconds.

### Fixed

- `spoondrive cache size NaN` was taken for a size, and deleted the copies.
- When a library is on a server that nobody is signed in to, the command that the error names now signs in to that server.

## [0.1.1] - 2026-12-27

A fix for slow reading of many small files, and new guides.

### Added

- A guide for [troubleshooting](https://github.com/kanggu12/spoondrive/blob/v0.1.1/docs/troubleshooting.md): what each
  message means and what to do.
- Figures of how the drive runs in Docker and Kubernetes and of the sign-in on a server without a screen, and
  measurements of the speed.

### Changed

- All guides are rewritten: shorter sentences, plainer words, and tables for the options of each command.

### Fixed

- A program that read many small files, such as `grep -r`, could become slow after another one had stopped in the middle
  of a folder. Files were then fetched one at a time. With 150 ms for each answer, a folder with 100 small files took 15
  seconds, and now takes 3.
- A folder for which the server gives no date was shown with the year 1. It now has the time at which the drive started.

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

[0.2.0]: https://github.com/kanggu12/spoondrive/compare/v0.1.1...v0.2.0
[0.1.1]: https://github.com/kanggu12/spoondrive/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/kanggu12/spoondrive/releases/tag/v0.1.0
