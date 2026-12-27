<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-dark.svg">
    <img alt="spoondrive" src="assets/logo-light.svg" width="300">
  </picture>
</p>

# Documentation

New here? The [Quick start](../README.md#quick-start) installs spoondrive, signs you in and shows a first library.

| Guide | What it covers |
|:---|:---|
| [Install](install.md) | requirements, the install script, packages, building from source, WSL, signing in on a server without a screen, the proxy of a company, updating, removing |
| [Containers and Kubernetes](containers.md) | Docker, Compose, a sign-in from a file, reading the libraries from other containers, the Helm chart, and what to do when the sign-in expires there |
| [Commands](commands.md) | every command and option, how to name a library, how to read the status, JSON, exit codes |
| [Troubleshooting](troubleshooting.md) | what each message means and what to do: installing, signing in, finding a library, reading files, stopping, speed |
| [Internals](internals.md) | the parts of the code, how the sign-in, reading, copies and versions work, what happens when something fails, the speed, where everything is kept, the tests |
| [The Helm chart](../deploy/helm/spoondrive/README.md) | every value of the chart |
| [Third-party notices](THIRD_PARTY_NOTICES.md) | the libraries that spoondrive is built from, with their licenses |

For working on the code, see [CONTRIBUTING](../.github/CONTRIBUTING.md). [CHANGELOG](../CHANGELOG.md) has what changed
in each release.
