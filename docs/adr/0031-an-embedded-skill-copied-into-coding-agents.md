# ADR 0031: An Embedded Skill Copied into Coding Agents

**Status:** Accepted

A coding agent such as Claude Code, Codex or Cursor runs `choreo` well only
with the `choreo-cli` skill, which teaches it the command tree, the rules for
API keys, and how to carry a Choreo Cloud sample to a running state. The skill
is edited in `wso2/agent-skills` and published there as a Claude Code plugin.
A user who has just installed the CLI should get the skill with one command,
and keep it in step with the CLI. This records five decisions.

## The skill is embedded in the binary

The `choreo` binary carries the skill, so skill version N ships with CLI
version N, installing it needs no network, and the installer's checksum check
covers it. `wso2/agent-skills` stays the only place the skill is edited:
`make sync-skill SKILL_COMMIT=<commit>` copies
`plugins/choreo-cli/skills/choreo-cli` from that commit into
`internal/skill/embedded/choreo-cli`, leaving out its `evals` folder, and
records the repository, the commit and a hash of the copy in
`internal/skill/embedded/source.json`. A test in `internal/skill` fails when
the files and the hash disagree, so a hand edit fails CI. A skill fix reaches
users with the next CLI release.

The hash is SHA-256 over a manifest of the copy's regular files, one
`<sha256>  <path>` line per file sorted by path, as `sha256sum` writes them.
The same hash is taken of every folder the CLI writes, which is how it tells
its own unchanged copy from anything else.

Downloading the skill at install time was rejected: it adds a network
dependency and a second integrity check, and lets the skill drift from the
CLI that runs it.

## `choreo skill` copies it, at user scope, into the agents' own folders

`choreo skill install`, `update` and `delete` are shell commands: the skill
serves every product. The noun is singular and removal is `delete`, as the
[command design guide](../guides/command-design.md) requires. There is no
`list`: there is one skill.

The folder is copied, never linked (a link needs extra rights on Windows),
and only at user scope:

- always into `~/.agents/skills/choreo-cli`, which Codex, Cursor, Gemini CLI
  and Copilot read;
- into Claude Code's own `skills/choreo-cli` when Claude Code's folder exists:
  `CLAUDE_CONFIG_DIR` when set, otherwise `~/.claude`. Claude Code reads only
  its own folder.

Agents are found by their home folders (`~/.claude`, `~/.codex`, `~/.cursor`,
`~/.gemini`, `~/.copilot`) and reported; `--agent <agent>` narrows the targets
and fails when that agent's folder does not exist. With no agent found the
skill is still written to `~/.agents/skills`, and the command says so. No
agent's own plugin command is run.

When Claude Code already has a `choreo-cli` plugin installed, from any
marketplace (its `plugins/installed_plugins.json`), its folder is skipped with
a note, so the skill does not load twice. The marketplace plugin stays a
documented way in.

## A record says which folders are the CLI's

`skills.json` in the state root records each folder written, with the hash,
the `agent-skills` commit and the CLI version. `update` and `delete` touch
only those folders. `install` and `update` ask before replacing a
`choreo-cli` folder the CLI did not write, or one whose files changed since
(an `npx skills add` copy, the user's edits); `--yes` answers in advance, and
`--no-input` refuses naming `--yes`. `delete` asks, as `product remove` does.
A folder is replaced by renaming a complete copy into place, so an agent never
reads half a skill. `delete` also removes a `skills` folder, and
`~/.agents`, that it leaves empty, and `skills.json` once it records nothing.

## The installer offers, and keeps an installed skill current

`install.sh` and `install.ps1` never install the skill on their own and never
ask about it. When `skills.json` is absent they print
`To let your coding agent (Claude Code, Codex, Cursor, ...) use Choreo, run:`
and `choreo skill install`. When it is present they run
`choreo skill update --no-input` and print one line, so an upgrade keeps the
skill in step with the CLI. A failed update is a warning naming the command.

## No update check on ordinary commands

Ordinary commands do not check the skill: a check on every run costs time and
interrupts. `choreo version` names the embedded skill and its `agent-skills`
commit, and `choreo doctor` reports an installed skill older than the CLI as
`differs` with `choreo skill update` as the recovery, without failing.
