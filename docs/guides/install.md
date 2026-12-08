# Install and use the Choreo CLI

The installer adds the `choreo` command to your shell without administrator
rights. It checks the release archive against `checksums.txt` and prints the
installed command name. Use that name if yours differs. macOS Gatekeeper or
Windows SmartScreen may warn because the binaries are not code signed.

## Install

macOS, Linux, and WSL:

```sh
curl -fsSL https://wso2.github.io/wso2-cli/install.sh | bash
```

Windows (PowerShell):

```powershell
iwr https://wso2.github.io/wso2-cli/install.ps1 -useb | iex
```

Open a new terminal, then check the installation:

```sh
choreo version
```

## Install a product

Products add commands to the CLI. List what the catalog offers, then install
the product you need:

```sh
choreo product list
choreo product install <product>
choreo product list
```

Replace `<product>` with a name from the list. The second list shows its
installed version. Add `--channel prerelease` to install a prerelease, or use
`choreo product install <product>@<version>` to pin an exact version.

## Create a context and log in

A context records where to connect and how to sign in. In a terminal, run:

```sh
choreo context create
```

Follow the prompts to name the context, choose a login method, and record the
products it reaches. Then check the result and sign in:

```sh
choreo context show
choreo login
choreo whoami
```

If your team provides a context file, use
`choreo context apply -f <file> --use <name>` instead. See the
[context file reference](../reference/context-file.md).

## Run product commands

An installed product has its own help and commands:

```sh
choreo <product> --help
choreo context list
choreo context use <name>
```

Use `--context <name>` on a command to target another context without changing
the selected one. Run `choreo context show` to check which context is selected and
which product endpoints it records.

## Let your coding agent use Choreo

A coding agent such as Claude Code, Codex or Cursor runs `choreo` for you once
it has the `choreo-cli` skill. The CLI carries the skill and copies it into the
coding agents it finds on this machine:

```sh
choreo skill install
```

Restart your coding agent, then ask it to deploy a Choreo Cloud sample. Running
the installer again to update the CLI updates the skill too; `choreo skill
update` does it by hand, and `choreo doctor` says when the skill is older than
the CLI.

## Update

```sh
choreo product list
choreo product update <product>
```

Run `choreo product update --all` to update all installed products that follow a
channel. To update the CLI itself, run the installer again. Run `choreo logout`
when you finish using a context. For more commands and flags, see the
[command reference](../reference/commands.md).

## Uninstall

Run `choreo logout` first if you signed in, and `choreo skill delete` if you
installed the skill. Then run the uninstaller for your platform:

```sh
curl -fsSL https://wso2.github.io/wso2-cli/uninstall.sh | bash
```

```powershell
iwr https://wso2.github.io/wso2-cli/uninstall.ps1 -useb | iex
```

The uninstaller leaves your contexts and installed products under `$CHOREO_HOME` (default `~/.choreo`).

For manual installation, pinned versions, completion, verification details,
and removal options, see [Installer details](../reference/installer.md).
