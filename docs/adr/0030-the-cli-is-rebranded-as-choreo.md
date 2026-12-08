# ADR 0030: The CLI Is Rebranded as Choreo

**Status:** Accepted

The company is renamed from WSO2 to Choreo Labs, and WSO2 Cloud is renamed
Choreo Cloud. The shell has been published as `ws` and has only had
pre-releases. This records what the rebrand changes in this repository and
what it leaves alone.

## Every name a person sees says Choreo

The shell is published as `choreo`. `CLI_NAME` (the Makefile and the
repository variable `release.yml` and `pages.yml` read) and
`output.SourceName` both become `choreo`, so source messages are written with
the name they are shown with. Help, messages, the README and the guides and
reference under `docs/` say Choreo and Choreo Cloud. Earlier ADRs stay as
written: they are a record of what was decided when.

The names a person types or finds on disk follow:

- The environment variables `WSO2_*` become `CHOREO_*`: `CHOREO_HOME`,
  `CHOREO_CONTEXT`, `CHOREO_NO_INPUT`, `CHOREO_DEBUG`, `CHOREO_<NS>_*`, and the
  install scripts' `CHOREO_CLI_*`.
- The state root `~/.wso2` becomes `~/.choreo`.
- Module executables `wso2-module-<ns>` become `choreo-module-<ns>`, and the
  modules are released again under that name. Namespaces (`intg`, `am`) do not
  change.
- Release archives are `choreo-cli-<version>-<os>-<arch>`, the profile block is
  `# >>> choreo cli >>>`, and the development tools under `cmd/` are
  `choreo-*`.

There is no alias, no fallback that still reads a `WSO2_*` variable, and no
migration of a `~/.wso2` state root. No stable release exists, so a person on
a pre-release signs in again.

## What a person does not see stays as it is

The repository `wso2/wso2-cli`, the Go module path
`github.com/wso2/wso2-cli` and the documentation site keep their names. OAuth
scopes and audiences (`urn:wso2:cloud`), the `WSO2_CLI` client the platforms
bill by, and API hosts and paths belong to the platforms and do not change
here. License headers, `NOTICE` and `LICENSE` name the legal entity and are
legal's to change. Error codes carry no brand and do not change.

The alternative was renaming the internal names as well. It changes every Go
import for no visible gain, and `wso2/choreo-cli` is already taken by the
earlier Choreo CLI's release repository.

## The installer replaces the earlier Choreo CLI

An earlier Choreo CLI, installed from `cli.choreo.dev`, lives at the same
path: `~/.choreo/bin/choreo`. Its replacement is the WSO2 Developer Platform
CLI (`wdp`, `wso2/wdp-cli`).

`install.sh` and `install.ps1` find it on disk without running it:
`~/.choreo/bin/choreo` exists, with `~/.choreo/.auth/` or
`~/.choreo/last-update-check.json`, and there is no `~/.choreo/cli/`. Only the
earlier CLI writes the first two; only this one writes the third.

When they find it, they ask (through `/dev/tty` under `curl | bash`). On yes,
they delete `bin/choreo`, `bin/choreo-completion`, `.auth/` and
`last-update-check.json`, and remove the three lines its installer added to
the shell profile (`export CHOREO_DIR=...`, the `PATH` line and the
`choreo-completion` line) where they match exactly, keeping a backup of the
profile. They then say that `wdp` replaces the earlier Choreo CLI and print its
install command; they do not install it. With no one to ask (no terminal, or
`CHOREO_NO_INPUT=1`) they stop with the same explanation and delete nothing,
unless `CHOREO_REPLACE_OLD_CLI=1`. On Windows the per-user `PATH` entry stays,
since it names the same folder, and the link the earlier installer made in
`%windir%` as an administrator is explained, not removed.

The `choreo` binary itself does not look for the earlier CLI. A person who
installs without the scripts removes it by hand.
