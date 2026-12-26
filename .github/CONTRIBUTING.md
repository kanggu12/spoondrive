# Contributing

## Build and test

Go 1.26 or newer builds it, and Docker runs the tests that mount folders and delete files:

```sh
make build      # dist/spoondrive
make check      # formatting, vet, staticcheck, shellcheck and all tests, which run in a container
make window     # the sign-in with a real browser, in a container
make snapshot   # a release build in dist/, with the packages and the images
make packages   # those packages, installed on the distributions that they are for
make image      # the container image, as spoondrive:dev
make chart      # the checks of the Helm chart
```

No test needs a SharePoint. [Internals](../docs/internals.md#tests) says how to try a change on the fake one.

## What a change needs

- A test that fails without it. For a fault, make the fake server fail that way first.
- The tests that mount, delete or kill run only in the container, never on your machine.
- Comments say why a line is there. Texts for people use plain words: folder, sign in, library.
- A new command gets its line in the list in `internal/cli/cli.go`, from which the help, the manual page and the completions
  come, and its part in [docs/commands.md](../docs/commands.md).
- A line in [CHANGELOG.md](../CHANGELOG.md) under Unreleased.
- No names, addresses or files of a real company. The examples are from contoso.
