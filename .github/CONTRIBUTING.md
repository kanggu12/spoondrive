# Contributing to spoondrive

- [Build and test](#build-and-test)
- [Try it without a SharePoint](#try-it-without-a-sharepoint)
- [Make a change](#make-a-change)
- [Release](#release)
- [Style](#style)
- [Report a problem](#report-a-problem)

## Build and test

You need Go (the version in `go.mod`; `go` fetches it if yours is older), shellcheck, and Docker, on Linux. You do not
need a SharePoint: the tests bring a fake one.

```sh
git clone https://github.com/kanggu12/spoondrive && cd spoondrive
make build     # dist/spoondrive
make check     # gofmt, go mod tidy, go vet, staticcheck, shellcheck, and all tests in a container
make window    # the sign-in with a real Chromium, in a container
make image     # the container image, as spoondrive:dev
make chart     # helm lint, the schemas of Kubernetes, and values that the chart has to refuse
```

What concerns Windows is checked by GitHub, on computers that are thrown away: push a branch, and see the workflow
"Windows". `GOOS=windows CGO_ENABLED=0 go vet ./...` finds on Linux what does not build there.

Many tests mount folders, delete files or kill programs, and a fault in what they test could reach anything of yours.
They run only in a container that is deleted afterwards, and refuse to run anywhere else. `scripts/throwaway.sh` runs
any command there:

```sh
scripts/throwaway.sh go test -count=1 -run TestWalks -v ./internal/drive
```

[Internals](../docs/internals.md) describes the packages and how reading, copies and the sign-in work.

## Try it without a SharePoint

The fake SharePoint also runs by itself, with three sites and a few files. It answers as slowly as a server that is far
away:

```sh
go run ./internal/fakepoint/run 127.0.0.1:8900
```

In a second terminal, sign in to it. The window opens as usual, and its page signs you in by itself:

```sh
dist/spoondrive login http://127.0.0.1:8900
dist/spoondrive on finance/doc
```

Without a browser, ask it for a sign-in:

```sh
curl -s http://127.0.0.1:8900/fake/cookie | dist/spoondrive login --stdin http://127.0.0.1:8900
```

`curl http://127.0.0.1:8900/fake/signout` ends all sign-ins, to see what happens then. If you use spoondrive for real on
the same computer, set `XDG_CONFIG_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` and `SPOONDRIVE_FOLDER`
to other folders first.

## Make a change

- **A fix** comes with a test that fails without it. If a real server caused the problem, teach the fake one to behave
  the same way first.
- **A new command or option** goes into the list in `internal/cli/cli.go`, which the help, the manual page and the
  completions are made from, and into [Commands](../docs/commands.md). Its answer goes into `a.answer`, which `--json`
  prints. A tool and a request for it go into `internal/cli/programs.go`, [Agents and editors](../docs/mcp.md) and
  [Scripts and programs](../docs/api.md). Tests check that nothing is missing in any of these.
- **A new message** says what is wrong in one line, and what to type next. If the reason needs more words, add it to
  [Troubleshooting](../docs/troubleshooting.md).
- **A new value of the chart** goes into `values.yaml`, `values.schema.json` and the
  [README of the chart](../deploy/helm/spoondrive/README.md).
- **Anything that people notice** gets a line in [CHANGELOG.md](../CHANGELOG.md) under Unreleased.

`internal/docs_test.go` checks the links between the pages of the docs, and that every figure has a light and a dark
version.

## Release

A release is a `## [X.Y.Z] - date` section in `CHANGELOG.md` that opens with a sentence on what the release is, its link
at the bottom, `make badges` (the badge, and the release in the install commands, `compose.yaml` and the chart),
`make notices` when the dependencies changed, a commit, and an annotated `vX.Y.Z` tag on it once CI is green. The
section is the release's notes. `scripts/versions.sh` checks that every file names the same release. `make snapshot`
builds the files in `dist/` as the release workflow does, and `make packages` installs them on seven distributions.
Versions follow [semantic versioning](https://semver.org/).

`.github/workflows/release.yml` runs all of CI. Then goreleaser builds the archives, the packages, the install
scripts and the setup file for Windows, and pushes the image to `ghcr.io/kanggu12/spoondrive`. The chart goes to
`ghcr.io/kanggu12/charts/spoondrive`. The files, the image and the chart get build provenance. Last, the workflow
installs the published release and runs the image, on x64 and arm64, the way people do.

## Style

- Comment nearly every step, saying why it is there.
- Texts for people use plain words, and the same word for the same thing: folder, library, sign in, drive, copies.
- Examples use contoso. Names, addresses and files of a real company do not belong into the repository.
- Commits: a short subject in the imperative ("Count a folder once"), then what was wrong and what changed.

By contributing you agree that your contribution is licensed under the [MIT License](../LICENSE), and to follow the
[code of conduct](CODE_OF_CONDUCT.md).

## Report a problem

- **Something does not work:** look at [Troubleshooting](../docs/troubleshooting.md) first. Then open an
  [issue](https://github.com/kanggu12/spoondrive/issues/new/choose) with the output of `spoondrive doctor`, with your
  address and the name of your company replaced.
- **An idea:** say what you are trying to do and what gets in the way.
- **A security problem:** report it privately, as [SECURITY.md](SECURITY.md) says.
