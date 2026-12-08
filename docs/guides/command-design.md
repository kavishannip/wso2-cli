# Design a CLI command

Use this guide when adding or reviewing a shell command or a product module's
command tree. It applies to new commands. Existing command names stay stable
unless a separate migration changes them.

The release executable is `choreo`. The name is selected at build time, so
substitute the name of the binary you are running if it differs; the command
structure is the same.

## Command shape

```text
choreo <product-namespace> [<resource>] <action> [<arguments>] [flags]
```

- The shell owns shared commands such as `context`, `login`, `org`, and
  `product`. Put a command there only when its behavior applies across
  products. A product module owns exactly one top-level namespace, such as
  `apim`, `iam`, `am`, or `intg`. Do not use a shell command name as a
  product namespace.
- Under a product namespace, group operations on the same kind of resource
  under one noun. Put the action at the end of the command path. Omit the
  resource group when the namespace already names the primary resource, or
  when the action applies to the product as a whole, such as
  `choreo <namespace> status`.
- Add another noun level only when it identifies a real child resource. A
  command path should describe the target without repeating the product name
  unnecessarily.

The `apim` module follows this shape. A resource group holds its actions, and
a child resource gets its own noun level under its parent:

```text
choreo apim api list
choreo apim api create --file <file> --project <project>
choreo apim api deploy <api> --gateway-id <gateway>
choreo apim api delete <api>
choreo apim gateway api list
choreo apim gateway token create <gateway>
```

`choreo product install apim` is a shell command because it installs the product
module; `choreo apim ...` contains that module's product operations.

A short namespace such as `am` does not name a resource by itself, so the
resource it manages still gets a group, beside the other resources:

```text
choreo am agent list
choreo am agent show <agent>
choreo am project list
```

These are naming examples, not commands currently supplied by an `am` module.

## The rules

Ten rules, each with examples of what to do and, where a wrong turn is
common, what not to do. ADR 0015 (one word per concept in the command
surface) is the decision behind most of them, and the domain glossary in
[`CONTEXT.md`](../../CONTEXT.md) supplies the project's terms.

### 1. Namespace, resource, action, in that order

| Do | Don't |
| --- | --- |
| `choreo apim api list` | `choreo apim list-apis` |
| `choreo iam resource-server create <name>` | `choreo iam create resource-server <name>` |
| `choreo apim gateway token create <gateway>` | `choreo apim create-gateway-token <gateway>` |

A child resource gets its own noun level under its parent. Skip the resource
noun only when the action applies to the whole product: `choreo apim status`.

### 2. Singular nouns, always

| Do | Don't |
| --- | --- |
| `choreo apim api list` | `choreo apim apis list` |
| `choreo iam user delete <user>` | `choreo iam users delete <user>` |

The group stays singular for every action, including `list`. This matches
the shell's own `context`, `product`, and `org` families, so one rule covers
the whole command tree.

### 3. One verb per operation

| Operation | Verb | Not |
| --- | --- | --- |
| A collection | `list` | `ls`, `get-all` |
| One resource | `show <id>` | `get`, `describe`, `view` |
| A new resource | `create` | `add`, `new` |
| A change | `update` | `edit`, `set` |
| Removal | `delete <id>` | `remove`, `rm` |
| A product operation | `deploy`, `invoke`, `publish` | A generic verb that hides what happens |

Use a product verb such as `deploy` when it names a distinct operation. Do not
introduce `get` beside `show`, or `remove` beside `delete`, for the same
operation in one command family.

### 4. Don't repeat the namespace

| Do | Don't |
| --- | --- |
| `choreo am agent list` | `choreo am am-agent list` |
| `choreo intg component deploy` | `choreo intg intg-component deploy` |

### 5. Flags: lowercase, hyphenated, the same name everywhere

| Do | Don't |
| --- | --- |
| `--file`, `-f` for an input document | `--filename` here, `--spec` there |
| `--project <id>` in every command that takes one | `--project-id` in one, `--proj` in another |
| `--gateway-id <id>` | `--gatewayId` |

Give a flag the same name and meaning wherever the same choice appears. Use
descriptive placeholders in angle brackets for required values and square
brackets for optional syntax: `<environment>`, `[<name>]`. Shell flags are
reserved: a module never declares `--output`, `--context`, `--no-input`,
`--verbose`, or `--help`. The shell reads them wherever they appear on a
product command line and never forwards them.

### 6. Secrets never on the command line

| Do | Don't |
| --- | --- |
| `--client-secret-variable CHOREO_CLIENT_SECRET` | `--client-secret s3cr3t` |
| `export CHOREO_APIM_ADMIN_PASSWORD=...`, then name the variable | `--password ...` |

A module sees only the `CHOREO_<NAMESPACE>_*` variables of its own namespace,
so a secret a command needs reaches it by variable name. A token a command
returns on purpose, such as `apim api get-token` or `apim gateway register`,
is shown once, with a note on standard error, and is written nowhere.

### 7. Destructive commands ask, and `--yes` answers in advance

A destructive command asks at a terminal, naming what is about to go.
`--yes` answers the question in advance. Under `--no-input`,
`CHOREO_NO_INPUT`, or a standard input that is not a terminal, it is refused
with `shell.non_interactive`, exit class 64, and a recovery naming the same
command with `--yes`. The shell's own `product remove` works this way.

```text
choreo apim api delete <api>               # at a terminal: asks, then deletes
choreo apim api delete <api> --yes         # deletes without asking
choreo apim api delete <api> --no-input    # refused; the recovery names --yes
```

Use `--yes`, not `--force`: force usually means skipping safety checks,
which is a different promise. The question comes from the module, which
alone knows what it is about to delete; the shell only draws it.

### 8. Return data, not text

A command returns a typed result and the shell renders it as a table or as
JSON, so `--output json` works for every command without the module doing
anything. A module never writes to standard output: that stream carries
protocol frames.

```text
choreo apim api list -o json | jq '.[] | select(.status == "DEPLOYED") | .id'
```

### 9. Errors are typed, with the recovery in the message

| Do | Don't |
| --- | --- |
| `apim.not_deployed`: "API x is not deployed. Run choreo apim api deploy <api> --gateway-id <gateway>." | `Error: 404` |
| `apim.not_authorized` on a 403, so an administrator fixes permissions | A retry hint on a permission failure |

Codes are `<namespace>.<snake_case>`, stay stable across releases, and the
shell maps the problem's category to the exit class (75 for a failure the
product service reported). See the
[exit classes](../reference/commands.md#exit-classes).

### 10. Help works offline, and every description starts with a verb

| Do | Don't |
| --- | --- |
| "Lists the APIs of one project." | "API listing command" |
| "Deploys an API to a registered gateway." | "Deploy" |

Help comes from the command tree recorded at installation, so it works with
no login and no network call. The details are under
[help behavior](#help-behavior) below.

## Help behavior

- `choreo help` and `choreo --help` show shell commands and known product namespaces.
  The root page distinguishes installed products from those available to
  install. It works offline and does not require a context or login.
- `choreo help <namespace>` and `choreo <namespace> --help` show the installed
  product's command groups and actions. `choreo help <namespace> <command>` and
  `choreo <namespace> <command> --help` show help for that command. Product help
  comes from the command tree recorded at installation and must work without
  launching the module or contacting the product.
- A group named without an action should show its available actions and exit
  successfully. An unknown command or flag should fail with a usage error,
  name the bad input, and point to the nearest relevant help page. It must not
  silently show a parent page as if the input were valid.
- Give every visible command a short sentence that starts with a verb and
  describes the result. Describe required arguments, accepted flags, and any
  meaningful defaults in the command's documentation. Help must list only
  commands and flags the current installation accepts. Mark a command's
  provider limits when a namespace covers more than one provider.
- Keep examples beside the command in its module documentation. The current
  product help renderer displays a short description, usage, child commands,
  and flags; it does not display Cobra `Long` or `Example` text. Do not rely on
  those fields to teach an operation until the help renderer supports them.

### What each help page shows

Help is read top-down, by people and by agents, one level at a time. Each
level answers one question and names the command to run next.

| Page | Shows |
| --- | --- |
| Root, `choreo help` | Shell commands grouped as core and other; product namespaces, with products published but not installed marked as such; shell flags; a start-here block of three commands in order: `choreo login`, `choreo product install <namespace>`, `choreo <namespace> status`. |
| Product, `choreo apim --help` | The command groups, one example per group, the shell flags, and a next line computed from state: not logged in names `choreo login`; no project names `choreo apim project create`. The module's `status` command works the state out; reuse it. |
| Group, `choreo apim api` | The actions, and the two most common as full examples with placeholders: `choreo apim api list --project <id>`. |
| Leaf, `choreo apim api create --help` | The flags, required ones marked, one runnable example, and for every id a flag takes, the command that lists the ids: `--project <id>; choreo apim project list shows the ids`. |
| Refusal | The code, the cause, and a recovery that is a command to paste, never prose about what to do. |
| Result | The table or JSON, then a next line on standard error for a person and a `next` list in JSON, built from real ids in the result, at most three entries. |

The next command is computed, not fixed. "Run `choreo login`" on every page is
noise; `choreo apim api deploy <the-id-just-created> --gateway-id <gateway>`
after a create is navigation.

### Help for agents

An agent reads help the way a new user does, with a context window instead
of patience. These rules keep one read enough:

- Keep each page under about 1,500 tokens: room for examples, not for every
  flag's prose.
- Mark a required flag as required. An agent does not guess; the refusal when
  one is missing is right, but help should save the round trip.
- Keep `--output json` one JSON document on standard output, with everything
  else on standard error. The shell does this already.
- Keep progressive disclosure: root lists namespaces, product lists groups,
  group lists actions, leaf lists flags. Nothing on one level repeats the
  level above.
- Fail an unknown word with a code and the nearest help page. No fuzzy
  correction: an agent learns the real command, and a correction that runs
  could change state.
- Offer the whole tree in one read: `choreo help --output json` renders the
  recorded command tree with descriptions, flags, required markers, and
  result fields, so an agent loads it once instead of walking it with
  `--help`.

## Review a new command

Before merging, check these points against both the command tree and its docs:

1. The owner is correct: shell for shared policy, product namespace for product
   operations.
2. The path follows namespace, singular resource, action. Its nouns, verbs,
   arguments, and flags follow the rules above, and no operation has two
   verbs.
3. Flags reuse existing names, and no secret takes a value on the command
   line.
4. Root, group, and leaf help lead users to the command without login or a
   network call. Unknown input fails with a useful suggestion.
5. Each documented example can be run with the flags and arguments the command
   declares. The command appears in the module's declared tree, which the
   shell uses to parse and render help.
6. Every refusal carries a code and a recovery, and a destructive action
   asks, takes `--yes`, and is refused under `--no-input` without it.

`TestEveryCommandFollowsTheCommandDesignGuide` in
`internal/app/commanddesign_internal_test.go` checks the shell's tree and the
tree every module under `modules/` declares against rules 3, 4, 5, 6, 7, and
10 of [the rules](#the-rules), and that no product namespace is a shell
command name. A break fails the build. A new action verb goes into the test's
verb table in the same change as the command. Commands that predate this
guide are listed there by name, and that list only shrinks. Ownership and
rules 1, 2, 8, and 9 stay with review.

See the [command reference](../reference/commands.md) for existing shell
commands and the [module guide](build-module-quickstart.md) for declaring a
product command tree.
