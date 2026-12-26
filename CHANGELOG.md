# Changelog

All notable changes are listed here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and
versions follow [semantic versioning](https://semver.org/): a release that adds something raises the minor number, one that only
fixes raises the patch number. Each release's section here is its release notes.

## [Unreleased]

The first version: SharePoint as a folder on Linux, for reading, with the sign-in of your browser.

### Added

- `spoondrive login` signs in with a window of your default browser: Chrome, Edge, Chromium, Brave or Vivaldi, on WSL that of
  Windows. No app has to be registered. `--stdin` takes a sign-in from another computer.
- `spoondrive ls` finds the libraries of all sites, and `spoondrive on` and `off` show them in `~/SharePoint` and take them out.
  `on` also takes addresses out of the browser and links for sharing.
- Files are read in pieces as programs ask for them, and copies stay on the disk up to a limit (`spoondrive cache`).
- The folder stays when the network drops or the sign-in runs out, and programs read on after it.
- `spoondrive status` shows what is being read and by which program, `spoondrive log` what happened, and `spoondrive doctor` what is
  missing on this computer. `ls`, `status` and `doctor` print JSON.
- Packages for Debian and Fedora, an install script, a manual page, and completions for bash, zsh and fish.
