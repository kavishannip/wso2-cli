# Choreo CLI shell commands

**Status:** Reference
**Related:** [Product requirements](../product-requirements.md),
[architecture](../architecture.md)

This reference describes the shared `choreo` shell commands: `context`, `login`,
`logout`, `whoami`, `org`, `doctor`, `config`, `product`, `version`,
`completion` and `help`. Product operations belong to product modules, such as `choreo apim`,
`choreo iam`, `choreo intg`, and `choreo am`; the
[module catalog](module-catalog.md) reference describes what a product install
selects, what it verifies, how a channel and a pin are recorded per module,
and how each refusal is reported.

## Commands

| Command | Description |
| --- | --- |
| `choreo help` | Shows the root command tree and help for a command, all from local state, with no login, no network call and no module launched. The root page opens with a start-here block of three commands in order, `choreo login`, `choreo product install <product>` and `choreo <product> status`, then the shell commands, the products (those published but not installed marked `(not installed)`), and the shell flags. `choreo help <product>` and `choreo <product> --help` show the installed product's groups with one example per group and end with a next line computed from this machine's state: no context or no record of the product names the context command that records it (`choreo context product add <product> --url <url>`, or `choreo context create <name> --login-product <product> --url <url> --use` for a login provider); a recorded product with no stored session, an expired one, or one against another issuer names `choreo login`; otherwise the module's own first command, as its tree declares it. A group page (`choreo apim api`) lists its actions and the examples the module declared for the group, the first two of its leaves' when it declared none. A leaf page (`choreo apim api deploy --help`) shows a usage line with the arguments the command takes (`choreo apim api deploy <api-id> --gateway-id <gateway-id> [flags]`), the flags with each required one marked `(required)`, and the command's runnable example; a flag that takes an id says which command lists the ids, and a refusal for a left-out positional id names that list command first in its recovery and `next`. Every page comes from the command tree recorded at install (ADR 0013). `--output json` renders the same topic as one JSON document on standard output, the way an agent reads the whole tree in one go: `choreo help --output json` carries `name` (the shell as invoked), `commands` (every shell command, flattened, each with its `path` after the name, `arguments` (what its usage line names after the path, such as `<name>`, absent when it names nothing), `description`, `examples`, `runnable`, the names of the `commands` beneath it and its `flags`, each flag with `name`, `shorthand`, `type`, `default`, `required` and `description`), `flags` (the shell flags every shell command accepts, `--help`, `--verbose`, `--output` and `--no-input`; a shell command that takes `--context` lists it in its own `flags`), `products` (every product the release or this machine knows, with `installed`, and for an installed one the declared tree in the same command shape, plus `resultFields` where the module declared what a command's result carries, and `flags`, the shell flags accepted on every product command line: `--context`, `--no-input` and `--output`) and `warnings` (present only when something could not be read; an unreadable module store leaves every product unmarked and says so here, as the table form does in its closing line). `choreo help <product> [<command>] --output json` carries that product with the commands beneath the one named, and for the product's own page `next`, the commands its next line names; `choreo help <command> --output json` a shell command's subtree; `choreo <product> [<command>] --help --output json` is the product form again. Nothing is launched and the catalog is not read, so the document is the same with the catalog unreachable. |
| `choreo version` | Shows the shell, protocol, embedded skill, and installed module versions. `-o json` carries `shell`, `protocol`, `platform`, `skill` (`name` and the `agent-skills` `commit` it was copied from), and `modules`, each with `name`, `version` and `platform`. |
| `choreo completion install [<shell>]` | Sets up tab completion for `bash`, `zsh`, `fish` or `powershell`, or for the shell `$SHELL` names (PowerShell on Windows when it is unset). zsh and bash get a line that loads the script inside the `# >>> choreo cli >>>` block of `~/.zshrc` or `~/.bashrc` (`~/.bash_profile` when that is the one there, or on macOS when neither is), the block added when there is none; zsh also gets a `compinit` that runs only when nothing has run one. fish gets `~/.config/fish/completions/<name>.fish` (under `$XDG_CONFIG_HOME` when set), and PowerShell a line in the block of `$PROFILE`, refused with `shell.completion_profile_blocked` under a `Restricted` or `AllSigned` execution policy. `--profile <file>` edits that file instead. The lines name the command as it was invoked. A second run changes nothing and says so. Refusals: an unsupported shell (`shell.completion_shell_unsupported`), no `$SHELL` (`shell.completion_shell_unknown`), a profile that cannot be written (`shell.completion_profile_unwritable`), a block with no end marker (`shell.completion_profile_unreadable`), and a fish file it did not write (`shell.completion_file_exists`). `--output json` reports `shell`, `file` and `changed`. |
| `choreo completion <shell>` | Writes the tab-completion script for `bash`, `zsh`, `fish` or `powershell` to standard output when it is piped or redirected, exactly as Cobra generates it. At a terminal it prints how to set completion up instead, naming `choreo completion install`; `--print` writes the script anyway. |
| `choreo login` | Establishes the login session, then one session per further product the context records, through the same browser sign-on, or, on a ThunderID context, the way its `login.productSessions` says, from the sign-in's device secret (the default) or in the browser (see [Device secret](#device-secret)). A context whose `login.kind` is `oauth-device` signs in with a device code instead of the browser (see [Device-code sign-in](#device-code-sign-in)). `--device` records `oauth-device` on a context this login creates (the Choreo Cloud first run, `--url`, or the wizard); the Choreo Cloud first run writes it with the context, so a failed or interrupted sign-in can be retried with `--device`, and writes `oauth-browser` back only when the provider does not allow the grant; on a context that signs in another way it is refused with `shell.invalid_argument`, naming `choreo context edit`. `--only <namespace>` authorizes just that product — both of its records when it holds a gateway record, or one record alone as `--only <namespace>/gateway` — refused with `shell.invalid_argument` when the context records no such namespace; `--no-products` authorizes the login session alone, leaving product and gateway sessions unestablished; the two together are refused with `shell.conflicting_arguments`. The report is `Context`, the context logged in to; `Email`, the signed-in person as the identity token named them (the email, else the display name, else the subject, else `-` when a device login verified none); `Organization`, when the token names one (its `ouName` and `ouHandle`); `Products`, the products this login left ready, in the context's order, each followed by `(without <scopes>)` when the identity provider left out scopes it asked for, or `none`; and `Status`, `logged in`. A `Next` line follows: `choreo <product> status` for the first ready product, `choreo login` when the context records products this login did not authorize, or how to add a product when it records none. The browser is normally opened once, and each further browser authorization runs in the same tab: the callback for one redirects the tab to the next, asking with `prompt=none` so a provider that already signed the person in shows nothing, and asking once more with a prompt in that tab when the provider refuses that for any reason but `invalid_target` (usually `login_required`, `interaction_required`, `consent_required` or `account_selection_required`). Only the last callback shows the signed-in page, naming every product whose authorization completed. When the tab was closed, or no authorization followed for a minute, the next authorization opens the browser again. Each of these switches is said in one plain line on standard error, such as `The browser needs you to sign in for "iam"; continuing in the same tab.` or `The previous browser tab is no longer waiting; opening a new one for "iam".`; the detail is under `--verbose`. The opened authorization's URL is printed on standard error, `If the browser does not open, visit: <url>`, whether or not a browser opened; each one that continues in the tab prints `Authorizing the "<namespace>" product in the same browser tab.` What reached each product is `choreo whoami -o json`'s to say. When a later product fails after earlier ones already succeeded, the failure names what was established and points at `choreo login --only <namespace>` (or `--only <namespace>/gateway`) to retry only the one that was not, keeping the sessions already stored. Without `--context` and `--url`, in a terminal, login asks `Log in to:` an existing context (listed, the selected one as the default) or a new one; a new one runs the `choreo context create` wizard (below), without its closing offer to log in, and then logs in to the context it wrote; a client-credentials context ends there, reporting that it needs no login. With no contexts it goes straight to a new one. A `--context` naming no context runs the same wizard, taking that name, in a terminal and is refused with `shell.missing_required_flag` otherwise, naming `--url` and `--client-id`. Under `--no-input`, `CHOREO_NO_INPUT`, `CHOREO_CONTEXT`, or a standard input that is not a terminal, nothing is asked and the selected context is used. |
| `choreo login --url <issuer> --client-id <id>` | Logs in against a named issuer and creates the context it authenticated, reporting its name. `--context <name>` names it. Without it, a context that already logs in against that issuer with that client ID is reused; otherwise login asks `Context name [context-1]:`, offering the next free `context-N`, where Enter accepts the default and a name that is not legal or is already taken is asked again. When standard input is not a terminal the default is taken without asking, and the report says the name was assigned, naming `--context <name>` and `choreo context rename`. A context named by `--context` whose issuer and client ID both match is reused; one that differs in either is refused with `contexts.context_exists` and never replaced. The first context created becomes the selected one. Nothing is written unless the login succeeded. Omitting `--client-id` prompts in an interactive terminal and is refused with `shell.missing_required_flag` under `--no-input`. A ThunderID issuer binds every login to a product, so there a login that creates its context is refused with `auth.product_not_configured`, naming `choreo context create <name> --login-product iam --url <url>`. |
| `choreo logout` | Ends every session the selected context holds — the login session and each product's own — asking the identity provider to revoke each refresh token and removing each shell-owned entry, the login session's device secret with it. A context's sessions are its own (ADR 0016), so no other context is affected. `Product sessions` in the report names what happened to each session beyond the login one, `<namespace> ended` or `<namespace> none`. A client-credentials context holds no session to end and reports that plainly, exiting 0. Ending the shell's sessions leaves each identity provider's own browser session in place, and a later login would then be silent; so logout also opens each provider's end-session page, once per provider and client, naming the client and the identity token the session recorded, and reports `Browser session` as `sign-out opened`, `sign-out printed` (no browser could be opened; standard error says so, and the URLs follow there, naming the client without the identity token, so the provider may ask to confirm), `sign-out not opened` (no browser could be opened under `--output json`, which leaves no place to print the URLs; `--verbose` logs them), `kept` (`--keep-browser-session`, `--no-input` or `CHOREO_NO_INPUT`), or `unaffected` (nothing was stored). The first three name the providers they apply to (`sign-out opened at <issuer>`), and a logout whose pages fared differently reports each outcome, separated by `; `. A context that signs in with a device code never opens a browser here: the browser session is on the device that approved the code, so the addresses are printed, `sign-out printed`, under `--no-input` too, and under `-o json` they are in the report as `signOutUrls`. Ending the browser session is best effort like revocation, and some providers end the user's other refresh tokens with it; the report says so rather than claiming either way. |
| `choreo whoami` | Shows the selected context, who is signed in to it, and whether they are logged in, all read from local state with no network call. The table is `Context`; `Email`, named as `choreo login` names it; `Organization`, when one is known; and `Status`, which is `logged in`, `session expired`, `machine credentials, no login needed` for a client-credentials context, or `not logged in`. When there is a way back it follows as the next step: `choreo login` for a context with no stored session, a session whose disclosed lifetime has passed, or one established against another issuer; `choreo context use <name>` when contexts exist but none is selected. With no context configured it says so and exits 0. `-o json` carries the rest: `issuer`, `organization` (the handle of the organization the stored session's token was issued in, read from its `ouHandle`, else `ouId`, claim, or the context's own `organization` when no token names one), `organizationId` and `organizationName` (the token's `ouId` and `ouName`), `subject` (`unknown` for a session stored before the field existed), `email` and `name` when the session recorded them, `session` (`none`, `present`, `expired`, or `inline`), and `sessionExpiry`, the issuer's disclosed refresh-token lifetime or `not stated by the issuer`, never the shorter-lived access token's own expiry. Its `products` lists every record the context holds, each with the `strategy` that reaches it (`direct`, `sibling`, `derived`, `federated`, `exchanged`, or `inline`) and its own `session`, a product's gateway record under its key, such as `apim/gateway`. An exchanged record holds no session of its own and reports `exchanged` as its session, since whoami makes no call and cannot tell whether the issuer will grant the exchange; an inline one reports `inline`. |
| `choreo org` | With no subcommand, prints this family's help on standard output and exits 0: naming a family without a subcommand is an incomplete command, not a failed one, and every subcommand it names works. The help names `current` and `use`. A subcommand the family does not have is a different case and is still refused with `shell.unknown_command` and the usage exit class (#133), so a typo is never reported to a script as success. |
| `choreo org list` | Kept out of help and the root listing until something lists organizations. Typed, it is refused with `shell.organization_list_unavailable` (usage, exit class 64): nothing lists the organizations a user belongs to yet (ADR 0024). The recovery names `choreo org use` with no argument, which chooses an organization in the browser, `choreo org current`, and `choreo org use <organization-id>`. |
| `choreo org use [<organization>]` | On a Choreo Cloud context (ADR 0024) it switches organization by signing in again: it ends every session signed in to the previous organization, signs in again, with authorizations and code exchanges at the organization's own endpoints (`/ou/<id>` ahead of the discovered authorization and token paths), and only then records the organization's id as the context's `organization`. The handle, name or id of the organization the stored session was issued in resolves to its id; any other value must be an organization id (a UUID) and is refused with `shell.invalid_argument` before anything changes. Before the switch it installs and records the Cloud products a login would. A product command on a context whose login was issued in another organization than it records is refused with `auth.organization_mismatch`. A sign-in that fails keeps the previous organization recorded, ends whatever it had established, and says that the sessions ended and `choreo login` restores them. A session issued in another organization is refused with `auth.organization_mismatch`. Naming the organization already signed in to only records it, and says on standard error that no new sign-in was needed. Switching a Choreo Cloud context to another organization clears its `project`, since a project belongs to one organization, and says so on standard error (ADR 0028). On a context that signs in with a device code, the sign-in cannot go to an organization's endpoints (ThunderID serves the device grant at its plain endpoints only), so `choreo org use <id>` tells the person to choose that organization on the verification page and records it only if the sign-in was issued there, keeping the previous one otherwise; a sign-in whose tokens name no organization, as ThunderID's device grant answers today (thunder-id/thunderid#6991), is refused with `auth.organization_unconfirmed` and nothing is recorded, since the page may have signed in to another one, and `choreo login` on such a context refuses it the same way; with no argument it records the organization the sign-in was issued in. With no argument (or `""`) it ends the sessions the same way and signs in again at the discovered endpoints with `prompt=login`, so ThunderID asks the person to sign in and shows its organization picker to a user in more than one organization; the products that follow chain in the same tab with `prompt=none` at the chosen organization's `/ou/<id>` endpoints, and the organization that sign-in was issued in is recorded. A sign-in issued in no organization is refused with `auth.organization_not_selected` before the products chain, and the switch ends as a failed one does. Under `--no-input` or `CHOREO_NO_INPUT` a switch, with or without an argument, is refused with `auth.non_interactive` and nothing changes. Off Choreo Cloud the argument is required, refused with `shell.missing_argument` when absent. On any other context it sets the `Organization` field on the selected context through `contexts.Update`, and names which context it edited. The auth broker binds a minted token to a context's `Organization` and refuses when it is empty, so a session already signed in under the previous organization no longer matches — the command warns about that on standard error, in both renderings. It writes nothing, and does not migrate, invalidate, or re-mint a session. Refused with `shell.no_context_configured` when no context exists to edit, and with `auth.organization_switch_unsupported`, naming the provider, when the selected context logs in against a self-hosted ThunderID or Identity Server, which have no organization to switch to: the auth broker would refuse every later command with the same code, so the value is refused at the flag instead. An empty value is allowed on those providers, because it clears the field rather than switching to an organization, and this command is the only writer of it: refusing that too would leave a context that already carries an organization unrepairable. |
| `choreo org current` | Built today: shows the organization the selected context runs within: the one the stored login session's token was issued in, from its `ouHandle`, `ouName` and `ouId` claims, or `contexts.Context.Organization` when no token names one. `-o json` carries `organization`, `organizationId` and `organizationName`. With no context configured it reports that state and exits 0, worded exactly as `choreo context current`. A configured context with no organization set says so distinctly, rather than reporting the same blank field either state would otherwise share. |
| `choreo project list` | On a Choreo Cloud context (ADR 0028), lists every project in the organization, paging through Choreo Cloud's platform service 100 at a time: `Name`, `ID`, `Pipeline` and `Description`, with `*` on the project the context selects and `(deleting)` before a project being deleted. `-o json` is `shell.projects/v1`. The platform service is reached by a session of its own at the login issuer, held under the key `cloud`, the first time a project command needs it, from the device secret when the sign-on issued one, so no browser opens; `choreo logout`, `choreo org use` and `choreo context delete` end it with the rest, and a full `choreo login` ends it so the next project command acts with that sign-in. Any other context is refused with `shell.not_wso2_cloud` (usage). |
| `choreo project use <project>` | Selects a project for the selected context, named by its id or its display name (ignoring case), after checking it against the list. The context's `project` records the id, which modules receive. An unknown project is `shell.project_not_found` (not found, exit 66) with `choreo project list` in `next`; a display name two projects share is refused with `shell.project_ambiguous`, naming their ids; a project being deleted is refused with `shell.project_deleting`. Its result carries `consoleUrl`, the project's page in the cloud console (`<console>/organizations/<organization handle>/projects/<id>`), only when the environment file names a `console` and the login session names the organization's handle. |
| `choreo project current` | Shows the project the selected context selects, from the context alone, with no network call. With none selected it says so and names `choreo project list` and `choreo project use`. Its result carries `consoleUrl`, the project's page in the cloud console (`<console>/organizations/<organization handle>/projects/<id>`), only when the environment file names a `console` and the login session names the organization's handle. |
| `choreo project create <display-name>` | Creates a project in the organization. Its id is the display name lowercased, with every other run of characters a hyphen, as the Choreo Cloud console derives it (the console also folds accented letters, which here become hyphens), unless `--id <id>` names one: 3 to 63 lowercase letters, digits and hyphens, and not `new`, `create` or `redirect`. `--description` and `--pipeline` (default `default`) set the rest. Creating a project does not select it; `next` names `choreo project use <id>`. Its result carries `consoleUrl`, the project's page in the cloud console (`<console>/organizations/<organization handle>/projects/<id>`), only when the environment file names a `console` and the login session names the organization's handle. |
| `choreo project delete <project>` | Deletes a project, named by id or display name. A role without `cloud:project:delete` is refused with `auth.platform_forbidden` before anything is asked. It asks at a terminal and takes `--yes` otherwise; under `--no-input` or with no terminal it refuses with `shell.non_interactive`. Choreo Cloud refuses to delete a project that still holds items: that is `shell.project_conflict` (conflict, exit 73) with the service's reason. An accepted delete finishes in the background, so the result's `state` is `deleting`. Deleting the project the context selects clears the selection and says so on standard error. |
| `choreo context` | With no subcommand, prints this family's help on standard output and exits 0: naming a family without a subcommand is an incomplete command, not a failed one, and every subcommand it names works. The help names `create`, `product`, `apply`, `use`, `list`, `current`, `show`, `rename`, `delete`, `edit` and `export`. A subcommand the family does not have is a different case and is still refused with `shell.unknown_command` and the usage exit class (#133), so a typo is never reported to a script as success. |
| `choreo context create [<name>]` | With neither `--login-product` nor `--issuer`, in a terminal, asks for the setup of a self-hosted Thunder context instead (#189), the one provider beside Choreo Cloud, whose contexts come from `choreo login`; Asgardeo and Identity Server contexts are created with their flags. It logs in through the installed product whose descriptor names Thunder, or `iam`, installed first, and asks its URL, the client ID (offering the descriptor's), and an audience only when the descriptor names none. Then `Sign in using:` a browser, a device code, or client credentials, whose secret variable is asked by name; `Add a product this context reaches:` each installed product that is not a login provider, with its URL, its gateway URL when it has one, and its client ID when its grant needs one the descriptor does not name; the name, unless given; then a summary, `Create the "<name>" context?`, `Select "<name>" as the current context?` unless `--use`, and `Log in now?`. Flags given are not asked. Every answer goes through the same checks and descriptor resolution as the flags, and nothing is written before the last question, so the result is what the equivalent command lines write. A name that is taken or illegal is refused before any question. Answering no at the summary, or cancelling with Ctrl+C, is `shell.cancelled` and writes nothing; input that ends before a required answer is `shell.missing_required_flag`. With `--output json` it asks only for the context and writes one result. It ends by printing the `choreo context create` and `choreo context product add` command lines that do the same with no question. Under `--no-input`, `CHOREO_NO_INPUT`, or a standard input that is not a terminal, nothing is asked: a missing name is `shell.missing_argument`, and the flag rules below apply. |
| `choreo context create <name> [--login-product <product>] --url <url>` | Creates a context that logs in through an installed product that is a login provider (a descriptor naming a `provider`, such as `iam`). Without `--login-product` it is the one installed login provider, or `iam` when none is installed; with more than one installed, `--url` alone is refused with `shell.missing_required_flag`, since the URL could be either's. The descriptor fills in the issuer (the URL plus its `issuerPath`), the client (`--client-id` overrides), the provider (`--provider` overrides), and the login product's audience and scopes (`--audience`, `--scopes` override), and the complete record is written (frozen defaults, ADR 0016). A product that is not installed is installed first, reported on standard error; `--no-install` refuses instead with `shell.product_not_installed`. A product that is not a login provider is refused with `shell.invalid_argument`. `--device` makes it an `oauth-device` context and `--client-id <id> --client-secret-variable <VAR>` a `client-credentials` one, refused when the descriptor's `machine` list does not allow `inline`. `--organization` and `--project` set those members. The context's `credentialRef` is its name, or the name with a numeric suffix when another context already holds that reference. Nothing is selected unless `--use` is given. A name already declared is refused with `contexts.context_exists`, and an illegal one with `shell.invalid_argument` before anything is read. |
| `choreo context create <name> --issuer <url> --client-id <id>` | Creates a context that logs in through any OpenID provider directly, with no product installed and no product recorded yet: add them with `choreo context product add`. `--provider asgardeo|identity-server` names the provider; `--provider thunder` is refused with `shell.conflicting_arguments`, because a ThunderID login is bound to a product and this form records none. `--issuer-id <id>` records `login.issuerId`, the issuer identifier a provider names when it is not the issuer URL; it is refused with `shell.conflicting_arguments` without `--issuer`, and with `shell.invalid_argument` when empty. Neither form, or both, is refused the same way. No network call is made besides an install. |
| `choreo context product add [<product>]` | Without `--url`, in a terminal, on a context that is not a Choreo Cloud one (whose products come from its login), asks `Product:` (installed products the context does not record and that are not login providers, when no product is named), its URL, its gateway URL when it has one, and its client ID when its grant needs one; then shows the `--dry-run` report and asks `Add the <product> product?` before writing. Once written it prints the `choreo context product add` line that does the same with no question. With `--dry-run` or `--output json` the report is the only result and nothing more is asked. Declining is `shell.cancelled`. Under `--no-input`, `CHOREO_NO_INPUT`, or a standard input that is not a terminal, nothing is asked: a missing product is `shell.missing_argument` and a missing `--url` `shell.missing_required_flag`. |
| `choreo context product add <product> --url <url>` | Records a product on the selected context, or the one `--context` names (the one `context` subcommand that takes the flag). The installed product's descriptor fills in the audience, scopes and grant; `--audience`, `--scopes` and `--client-id` override them, and a product whose module declares no descriptor is recorded exactly as given. `--gateway <url>` records the product's gateway beside it, its audience defaulting to the gateway URL for a product reached by exchange (`--gateway-audience` and `--gateway-scopes` override). A login provider whose issuer is not the context's is refused, naming `choreo context create`. On a client-credentials context the descriptor's `machine` list decides whether the product is reached from the context's own client or needs `--client-id-variable`/`--client-secret-variable`. The login product is frozen before the product goes in, so a product that sorts earlier never moves the login. A product already recorded is refused with `contexts.product_exists` unless `--replace`, which replaces the whole record and first ends every session the new record no longer matches (its URL, audience or grant changed), with revocation best effort as ADR 0010 decides. `--dry-run` shows the record and the sessions that would end and writes nothing; for a product not installed yet it says what would be installed. A missing product is installed first unless `--no-install`. |
| `choreo context product remove <product>` | Stops the selected context (or `--context`) reaching a product. It drops the product's record, and the product's gateway record with it; `<product>/gateway` drops the gateway record alone. Every session the removal leaves nothing to reach is ended first, the way `choreo logout` ends one, because the secure store cannot be listed and a session whose record is gone could never be ended again. Removing the login product is refused with `contexts.login_product`; a record the context does not hold with `contexts.unknown_product`, naming every record it does. `--dry-run` names what would be removed and ended. At a terminal it asks first, naming how many sessions end; `--yes` answers in advance. Under `--no-input`, `CHOREO_NO_INPUT`, or a standard input that is not a terminal it is refused with `shell.non_interactive` naming `--yes`, and a no at the prompt is `shell.cancelled`; either way nothing changes. |
| `choreo context apply -f <file>` | Writes each context in a shared **input file**, YAML or JSON (`-f -` reads standard input). The file lists contexts only, each as short as the installed descriptors allow; it never names a `credentialRef` or a `defaultContext`, and unknown members are refused, all with `shell.input_malformed`. In order: the whole file is validated; the plan is made (products to install, products installed at a version other than a pinned `"version"`, and for each context create, replace with a field-by-field diff, or unchanged, plus the sessions that would end); `--dry-run` stops there; missing products are installed; defaults are resolved from the installed descriptors; the sessions whose bindings change are ended; and the document is written under its lock. A context in the file replaces the one of the same name whole, keeping its `credentialRef`; contexts the file does not name are kept. The selection changes only with `--use <name>`, which must name a context in the file. A product installed at another version than its pin is left as it is and reported, unless `--update-products`. `--no-install` installs nothing, and needs each product installed or stated in full. When an install fails after another succeeded, the successful ones stay installed and `contexts.yaml` is untouched; running the command again continues. When applying would end a session held in the secure store it asks first, at a terminal, after any install and before anything is written; `--yes` answers in advance. Under `--no-input`, `CHOREO_NO_INPUT`, a standard input that is not a terminal, or `-f -`, whose standard input carried the file, it is refused with `shell.non_interactive` naming `--yes`. Applying that ends no stored session never asks. |
| `choreo context use [<context>]` | Selects the context used by default for later commands. With no name, at a terminal, it offers the configured contexts to pick from, the selected one as the default; where nothing may be asked it is refused with `shell.missing_argument`. |
| `choreo context list` | Lists the configured contexts with their type, issuer and products, marking the selected one, and says so when none is selected. |
| `choreo context current` | Shows the selected context. |
| `choreo context show` | Reports where the context document lives — inside the shell's state root, which `CHOREO_HOME` overrides — and shows it whole: the schema version, the selected context, every context with its login and credential *source* (a secure-store reference, or the environment variable a client-credentials context reads its secret from — never a credential value), and every product record. The path is reported whether or not a document has been written there yet. It ends with notes: that a document read at an earlier schema version is written as version 4 on the next write, and any record whose frozen values differ from what its installed product's descriptor would produce now, naming the command that adopts them. It makes no network call and reads nothing from the secure store. |
| `choreo context rename <name> <new-name>` | Renames a context and keeps it selected if it was. Its `credentialRef` is a stable identifier that does not follow the name, so no session moves and no login is needed. |
| `choreo context delete <name>` | Deletes a context after ending every session under its `credentialRef` — the login session, each product's and each gateway's — so no secret is left in the secure store that no document names. Deleting the selected context leaves nothing selected. `--dry-run` names what would be ended. At a terminal it asks first, naming how many sessions end; `--yes` answers in advance. Under `--no-input`, `CHOREO_NO_INPUT`, or a standard input that is not a terminal it is refused with `shell.non_interactive` naming `--yes`, and a no at the prompt is `shell.cancelled`; either way nothing changes. |
| `choreo context edit` | Opens the complete document in `$VISUAL` or `$EDITOR`, validates the result as a whole, refuses an invalid one (asking whether to edit again at a terminal) and leaves the file as it was, and ends the sessions a changed record no longer matches before writing. It takes complete records only; `choreo context apply` is the way to write short ones. Refused with `shell.not_interactive` under `--no-input` or without a terminal, naming the file to edit directly. |
| `choreo context export [<name>]` | Prints contexts in the input-file form, as YAML (`--output json` for JSON): complete records, so the file applies the same whatever product versions another machine has installed, with every `credentialRef` and the selection removed. |
| Removed commands | `choreo <product> connect …` and the `choreo account` family were removed (ADR 0016). Typing one prints the exact replacement, built from the line typed, and exits in the usage class with `shell.command_moved`: `choreo identity connect <url> --account demo` names `choreo context create demo --login-product iam --url <url> --use`; `choreo api connect <url> --gateway --account demo` names `choreo context product add apim --url <apim-url> --gateway <url> --replace --context demo`, with the product's own URL left as a placeholder because the old line never named it, and each retired product word (`api`, `identity`) answered with the namespace that replaced it (`apim`, `iam`); `choreo account add-product <a> <p> --endpoint <u>` names `choreo context product add <p> --url <u> --context <a>`; `choreo account list` names `choreo context show`; and `choreo identity create`, `add-product` and `list`, the family's spelling before ADR 0016, are answered as the `choreo account` verbs they were. A redirect fires only after normal dispatch has declined the words, so a module that declares a `connect` command of its own is reached as usual. |
| `choreo config` | With no subcommand, prints this family's help on standard output and exits 0: naming a family without a subcommand is an incomplete command, not a failed one, and every subcommand it names works. The help names `list`, `get`, `set` and `unset`. A subcommand the family does not have is a different case and is still refused with `shell.unknown_command` and the usage exit class (#133), so a typo is never reported to a script as success. |
| `choreo config list` | Built today: shows every key in the closed set of shell preferences — the default output mode and the catalog origin override — and whether each is currently configured. |
| `choreo config get <key>` | Built today: shows one shell preference. `key` must be one of `output`, `catalog-origin`; any other value is refused with `config.unknown_key`, naming the valid keys. |
| `choreo config set <key> <value>` | Built today: changes one shell preference. An unknown key is refused the same way `config get` refuses one; a value a key does not accept is refused with `config.invalid_value`, naming what is acceptable (`table` or `json` for `output`; an absolute http or https URL for `catalog-origin`). Each preference is the lowest-precedence source for what it governs: `--output` wins over a configured output mode, and `CHOREO_CLI_CATALOG_ORIGIN` wins over a configured catalog origin — a saved preference can never override either. `output` governs every command, as `--output` does: a command whose report is only prose writes it as the `message` of one JSON document (ADR 0023). A colour preference is not in this set: `output.ColorEnabled` has no production caller yet, so a key that claimed to govern colour would change nothing observable; it is the obvious first key to add once something renders in colour. |
| `choreo config unset <key>` | Built today: removes one preference, so its built-in default governs again. Unsetting a key that was never set succeeds and reports the default that governs, since the config family already treats "unset" as a fact rather than an error. |
| `choreo product available` | Deprecated spelling of `choreo product list`, which ADR 0015 merged it into. It is hidden from help, runs the merged list, and names `choreo product list` on standard error. |
| `choreo module …` | Deprecated spelling of the `choreo product` family, kept by ADR 0015. It is hidden from help, runs the same subcommand, and names `choreo product` on standard error. |
| `choreo product install <product>` | Installs the latest compatible stable release of a module, or the latest on the channel `--channel <channel>` names, and records that channel as the one the module follows. |
| `choreo product install <product>@<version>` | Installs an exact compatible module version. |
| `choreo product list` | Lists every product the module catalog publishes or this machine has installed, in one table: the installed version or `—`, the channel, and the update available or the version an install would take. When the catalog cannot be reached, it lists the installed products with update `unknown`, warns on standard error that the updates and the installable products are unknown, and exits 0. `-o json` carries `products`, each with `product`, `installed` and `available` (bare versions, empty when there is none), `channel`, `pinned` (the pinned version, when there is one) and `state` (`current`, `updatable`, `pinned`, `not-published`, `not-installed`, or `unknown` when the catalog could not be read), and `catalogReachable`. |
| `choreo product update <product>` | Updates one product module. Naming a module is already an explicit target, so this does not prompt; `--dry-run` still reports what it would do without changing anything. A module the catalog publishes no version of on its followed channel — withdrawn, renamed, or moved to a channel this install no longer follows — is reported by name rather than called current, since the catalog cannot say whether the installed version is current when it does not publish the module at all; this does not change the exit status. |
| `choreo product update --all` | Built today: updates every installed product module that has a newer version on its followed channel, skipping a pinned one. Being unbounded, it prompts for confirmation before moving anything, unless the catalog says nothing would move, in which case it reports each product's outcome from that one catalog read without asking; `--yes` skips the prompt, `--dry-run` reports what it would do without changing anything, and `--no-input` (or `CHOREO_NO_INPUT`) refuses rather than prompt. Refuses `shell.non_interactive` when it may not prompt and `--yes` was not given — either because `--no-input` or `CHOREO_NO_INPUT` asked that nothing prompt, or because standard input is not a terminal; the refusal names the control that fired and offers the one way out that applies to it, and `shell.conflicting_arguments` for `--yes` with `--dry-run`. A module the catalog publishes no version of on its followed channel — withdrawn, renamed, or moved to a channel this install no longer follows — is reported by name rather than called current, since the catalog cannot say whether the installed version is current when it does not publish the module at all; this does not change the exit status, so a scheduled `--all` run does not start failing the moment one module goes unpublished upstream. |
| `choreo product remove <product>` | Built today: removes one installed module, leaving configuration and credentials alone. Prompts for confirmation after confirming the module is installed; `--yes` skips the prompt, `--dry-run` reports what it would remove without removing anything, and `--no-input` (or `CHOREO_NO_INPUT`) refuses rather than prompt. Refuses `shell.module_not_installed` before any prompt when the module is not installed, `shell.non_interactive` when it may not prompt and `--yes` was not given — either because `--no-input` or `CHOREO_NO_INPUT` asked that nothing prompt, or because standard input is not a terminal; the refusal names the control that fired and offers the one way out that applies to it, and `shell.conflicting_arguments` for `--yes` with `--dry-run`. |
| `choreo skill install` | Copies the `choreo-cli` skill this binary ships into the coding agents on this machine, at user scope (ADR 0031): always `~/.agents/skills/choreo-cli` (Codex, Cursor, Gemini CLI, Copilot), and Claude Code's `skills/choreo-cli` (under `CLAUDE_CONFIG_DIR`, or `~/.claude`) when that folder exists, unless Claude Code already has a `choreo-cli` plugin installed, which is reported `skipped`. `--agent <agent>` (`claude-code`, `codex`, `cursor`, `gemini-cli`, `copilot`; repeatable) narrows the targets, and fails with `shell.agent_not_found` when that agent's folder does not exist. A `choreo-cli` folder the CLI did not write, or one changed since, is replaced only after asking; `--yes` answers in advance and `--no-input` refuses with `shell.non_interactive`. Each folder written is recorded in `skills.json` in the state root. The table lists each target's agent, path and status (`installed`, `updated`, `unchanged`, `skipped`); `-o json` carries `skill`, `version`, `source`, `agents` (those found) and `targets`, each with `agent` (`shared` or `claude-code`), `path` and `status`. |
| `choreo skill update` | Rewrites the folders `skills.json` records with the skill this binary ships, asking before replacing one changed since it was written (`--yes`, `--no-input` as for `install`). Refused with `shell.skill_not_installed`, exit class 66, when nothing is recorded. The installers run it on an upgrade. |
| `choreo skill delete` | Deletes the folders `skills.json` records, after asking (`--yes` answers in advance), reports each `deleted`, and removes `skills.json` and any `skills` folder (and `~/.agents`) left empty. Nothing else in a skills folder is touched. Refused with `shell.skill_not_installed` when nothing is recorded. |
| `choreo doctor` | Built today: checks that the context document is valid, that the OS secure store is reachable, and that the selected context has a stored session, and (the `defaults` check) whether any product record differs from what its installed product's descriptor would write now, reported `differs` without failing, since a product update changes nothing until a context is applied again. The finding states the difference in its detail and the commands that adopt the new values in its recovery. It does not report a scope list a context states empty on purpose (`scopes: []`, which the document keeps apart from an absent list), nor the grant a Choreo Cloud context sets aside (ADR 0022). The context check's own detail names the document it checked — its path inside the shell's state root, which `CHOREO_HOME` overrides — whichever way the check comes out; `choreo context show` shows that same document whole. The session check covers the login record and every product record the context holds, a product's gateway record among them under its key (`apim/gateway`). It fails with `auth.login_required` and the `choreo login` pointer when the context has no login session, since no product command can run without one. With the login session stored, it reports none and names the product records that have no session of their own, since each is established when a command first needs it; a session that is stored but cannot be read still fails. `--online` adds two more checks: that the OpenID configuration of every issuer the selected context names can be read — the check that finds a certificate this machine does not trust, refused as `auth.certificate_untrusted` with the same recovery a product command gives, or `auth.discovery_failed` for any other reason — and module catalog reachability; without it, `choreo doctor` makes no network call. On an unconfigured machine, the context and secure-store checks report not-applicable, and the session check fails with `auth.login_required` and the setup commands, since no command can run there (ADR 0024); with contexts and none selected it fails with `auth.context_not_selected`, naming `choreo context use`; on a context document that fails to decode or validate, the session check reports not-applicable too, because no credential reference can be resolved from it, while the secure-store check still runs since it never reads the document. The session check is not-applicable for a client-credentials context; such a context acquires access inline and holds no session to check. Exits 0 when every check passes, is not-applicable, reports none or differs, otherwise the exit class of the most severe failing check, in this rank: secure-store, then the document, then the session, then (only under `--online`) the issuer, then the catalog — a rank this command defines and not the numeric order of the exit classes those checks carry. When the newest earlier run (other than a `choreo doctor`) failed, a `last-run` finding with status `notice` names its command, time, exit code and problem code, and its recovery names `CHOREO_DEBUG=1` and the run log; it never decides the exit status, and it is absent when the newest run succeeded. Once `choreo skill install` has recorded a skill, a `skill` finding reports `pass` when every recorded folder holds the skill this binary ships and `differs` when one is older, naming it, with `choreo skill update` as the recovery; it never decides the exit status. When this run's log could not be written, a `run-log` finding with status `notice` says why in plain words and names the directory to fix; runs themselves stay silent about it (see [Diagnostics](#diagnostics)). Receipt, module integrity, compatibility, and protocol status are not built yet; see [architecture](../architecture.md#14-operational-behavior). |

Deployment and runtime operations remain within their product modules.
A role that lacks a project permission is not refused at sign-in: WSO2
Cloud's platform service refuses the call, which is
`auth.platform_forbidden` (exit class 77) with the service's reason.

**Not built yet:** a root-shell self-update command, `product info`/`verify`/
`rollback`, installing a module from an offline `.wso2module` file, and the
offline bundle family (`create`, `inspect`, `install`) for air-gapped
machines.

## Choreo Cloud environments

`CHOREO_CLOUD_ENV` names a Choreo Cloud environment for `choreo login` to sign in to
when neither `--context`, `--url` nor `CHOREO_CONTEXT` names a target. The
names are `dev`, `stage`, `prod-us` (also `prod`) and `prod-eu`. Login writes
a context named `cloud-<environment>` when the machine has none, selects it,
and signs in through the browser, asking nothing.

An environment's values are read from `cloud/<environment>.yaml` under the
state directory:

| Member | Meaning |
| --- | --- |
| `issuer` | The environment's identity provider URL. |
| `baseDomain` | The domain the environment's product APIs are served under. |
| `environment` | The environment's name inside that domain. |
| `clientId` | The OAuth client the shell presents itself as. Optional; `WSO2_CLI` when absent. |
| `console` | The cloud console's origin, such as `https://console.cloud.wso2.com`: an `https` origin with no path (plain `http` only on a loopback host). Optional; without it no console address is recorded and no result links to a console. |

A name that is not lowercase letters, digits and hyphens is refused with
`shell.invalid_argument`, a missing file with
`shell.cloud_environment_unknown` (exit 66), and a file missing a member or carrying an
unknown one with `shell.input_malformed`, as is a `baseDomain` that is not a
lowercase domain name, an `environment` that is not one host name label, or a
`console` that is not an origin.

### Products on a Choreo Cloud context

Each login to the environment records, on its context, every installed WSO2
Cloud product the context does not record yet, and then signs in to each
product it records. Nothing has to be typed: the product's URL and the
resource server its access is bound to come from the environment file, and its
scopes from the installed module, except that `iam` records `iam:system`, the
one Identity permission Choreo Cloud knows.

| Product | URL | Resource server |
| --- | --- | --- |
| `apim` | `https://<environment>-wso2cloud.gateway.<baseDomain>/apip-platform-api-apip-platform-api-endpoint` | `urn:wso2:cloud` |
| `intg` | `https://<environment>-wso2cloud.gateway.<baseDomain>/ipaas-service-ipaas-api-endpoint` | `urn:wso2:cloud` |
| `am` | `https://<environment>-wso2cloud.gateway.<baseDomain>/agent-manager-service-agent-manager-api/api/v1` | `urn:wso2:cloud` |
| `iam` | `https://api-<environment>.gateway.<baseDomain>/iam/v1` | the URL itself |

The context records the environment it was written for, as
`cloudEnvironment`, and every login of it, however the context is named
(`CHOREO_CLOUD_ENV`, `--context`, `CHOREO_CONTEXT` or the selection), first
installs each of these products that is not installed yet, one at a time,
without asking, under `--no-input` too. A Cloud context written before it
recorded an environment does this only when `CHOREO_CLOUD_ENV` names it. A
product the module catalog does not publish is left out silently, and named
only under `--verbose`. A product that fails to install for any other reason
is reported on standard error as `Skipped <product>: <reason>` and left out.
Either way the sign-in goes on with the rest, and the next login tries it
again. A product installed any other way is
recorded on the next login too. A
record still at the URL and audience the environment gives it has its scopes
brought up to what the installed module asks for on each login, which prints
`Updated the "<product>" product's permissions on the "<context>" context to
the ones the installed module asks for.` on standard error. Any other change to
a record already on the context is never made, whether the login wrote it or a
person did, and a record pointed elsewhere keeps its scopes too; to take the
derived values again, remove the record with
`choreo context product remove <product>` and log in. A removal is not remembered:
while the product's module is installed, the next login records it again. When
the environment file is
gone, the login still signs in to what is recorded and names the products it
could not record and where the file belongs. A module whose namespace is not in
the table is never recorded by a login.

When the environment file names a `console`, each login also reads the
console list the cloud console publishes at `<console>/platforms.json` and
records, on each record it wrote itself, where that product's console is
served, as the record's `console`: `am` takes the list's `agent-manager` entry
and `intg` its `integration-platform` entry. Only an absolute `https` entry is
taken (plain `http` only on a loopback host); a relative entry, an unknown id
and any other product are left out. Each login that reads the list brings the
records up to it, quietly: a product the list no longer names loses its
console. A list that cannot be read, or is not a version 1 list, changes
nothing and never fails the login; the reason is logged under `--verbose`. A
module receives its product's console as `ConsoleEndpoint`.

On a Choreo Cloud context a product's descriptor grant is set aside: a token
exchange there would carry no permissions, so every product is reached by its
own authorization at the context's identity provider, naming its own resource
server and exactly its own scopes, and the provider's sign-on answers each one
without a second password. This holds for a product recorded with
`choreo context product add` or `choreo context apply` too, where an `apim`, `intg` or
`am` record that states no audience takes the resource server in the table
above and any other takes its URL. A grant stated in an input file is recorded
as stated, as on any other context. A context is a Choreo Cloud context when its
`type` is `cloud` and it signs in with the `thunder` provider.

An identity provider may answer an authorization with fewer scopes than it
asked for, leaving out the ones the user's role does not carry. `choreo login`
still succeeds and marks each such product on its `Products` line,
`<product> (without <scopes>)`; a session a command establishes later names
them on standard error. A command naming no scope is given what was granted,
and one that needs a scope left out is refused with `auth.scope_not_granted`.
The session still records the scopes its product record asks for, because
that scope set is what binds a stored session to its record, and records the
scopes granted beside them.

### Device secret

On a context whose provider is `thunder`, when the provider's discovery
document lists `device_sso` in `scopes_supported`, the login authorization
also asks for `device_sso`. ThunderID answers it with a device secret
describing the sign-on the sign-in started, but only when the sign-in
started one: a person already signed in to the provider in their browser may
get none. Under `login.productSessions: exchange` the next product is then
refused with `auth.device_secret_unavailable`, with the recovery described
below; under `browser` nothing asks for the secret. The secret is kept in the OS secure store
with the login session; it is never written to the context file, printed,
logged, or given to a module.

While it lasts, and while `login.productSessions` is `exchange`,
every further product session at the login issuer is obtained by exchanging it
rather than through the browser: during `choreo login`, which then runs one
authorization instead of one per product, and the first time a command needs a
product that has no session, which then needs no browser and works under
`--no-input`. Such a session is stored, renewed and checked like any other,
and `choreo whoami -o json` reports it with `"establishedBy": "device-secret"`.

A context that states no `login.productSessions` has one recorded the first
time it is needed: `exchange` when the provider's discovery document lists
`device_sso`, and on Choreo Cloud; `browser` otherwise, said in one plain line.
A stated value is never changed.

Nothing falls back to the browser. When the sign-in kept no secret, or the
secret has expired, or the provider no longer accepts it because the sign-on
ended, or it answers in another organization than the context records, the
product is refused with `auth.device_secret_unavailable`, the secret discarded
where it is no longer usable. The refusal says which: a provider that offers
no `device_sso` (set `productSessions: browser`), one that handed out no
secret, likely because the browser was already signed in (`choreo logout`, then
`choreo login`), or a secret that expired or whose sign-on ended (`choreo login`).
Each recovery also names `productSessions: browser`, which authorizes each
product in the browser instead and asks for no secret, and names
`--context <name>` when the context is not the selected one. Any other refusal of
the exchange is reported with `auth.exchange_unavailable` or
`auth.exchange_unusable`.

### Device-code sign-in

A context whose `login.kind` is `oauth-device` signs in with the OAuth 2.0
Device Authorization Grant (RFC 8628): the shell asks the provider for a user
code, prints the verification address and the code on standard error, the
code on a line of its own, then the complete address that fills the code in
for the person to confirm, and waits while the person types the code on that
page from any device. It never opens a browser and draws no QR code. On a
ThunderID context it asks for what the browser sign-in asks for: the login
product's scopes, its resource indicator (RFC 8707's `resource` parameter,
which names the API the tokens are for), and `device_sso`, the scope that asks
for the device secret described above, so the products that follow get their
sessions as `login.productSessions` says. The session is
reported by `choreo whoami -o json` with `"establishedBy": "device-code"`. A
provider that answers `unauthorized_client` has not registered the OAuth
application for the grant, which is reported with `auth.credential_unavailable`
naming `kind: oauth-browser`. When the provider asks it to poll less often it
waits longer and says so once, in a plain line on standard error. Under
`--no-input` or `CHOREO_NO_INPUT` it is
refused with `auth.non_interactive`, since it waits for a person; a standard
input that is not a terminal does not refuse it.
A ThunderID sign-in whose tokens name neither the user (no email or name) nor
the organization it is in still succeeds on a context that records no
organization (one that records one refuses it with
`auth.organization_unconfirmed`), and says once on standard error:
"The sign-in service didn't say who you are or which organization you're in,
so some details may not show." `--verbose` logs which claims were missing.
ThunderID's device grant answers that way today (thunder-id/thunderid#6991),
so the report's `Email` falls back to the subject.

## Login errors

Every refusal `choreo login` and a brokered command make carries a typed code.

| Code | Meaning | Fix |
| --- | --- | --- |
| `auth.context_not_selected` | No context document exists, or none is selected. | `choreo context use <name>`, `choreo context apply -f <file>`, or `choreo login --url <issuer> --client-id <id>`. |
| `auth.discovery_failed` | The issuer's OpenID configuration could not be read or is unusable: an inexact `issuer`, no network path, no `S256` support, an endpoint advertised over plain `http` on a non-loopback host, or no loopback port free. | Compare `issuer` to `<issuer>/.well-known/openid-configuration` character for character; check connectivity; enable PKCE `S256`; serve every endpoint over `https`; free a port in 10425-10428. |
| `auth.certificate_untrusted` | The issuer's TLS certificate is not trusted by this machine — the usual first failure against a fresh self-hosted install. | Trust the certificate, or set `CHOREO_CA_FILE`; see [Trusting a deployment's certificate](#trusting-a-deployments-certificate). |
| `auth.login_required` | No usable session for this `credentialRef`: never logged in, or the deployment stopped accepting the stored refresh token. | Run `choreo login` again. |
| `auth.keyring_unavailable` | The OS secure store could not be used (commonly no Secret Service on headless Linux). | Start a keyring daemon, or use a `client-credentials` context. |
| `auth.credential_unavailable` | A `client-credentials` context's secret variable is unset or rejected, or a browser/device login ended without tokens. | Name the variable correctly and export it; for a browser login, retry and complete consent. |
| `auth.narrowing_unavailable` | A token was obtained but the shell could not prove it was narrowed to what the module asked for, so it refused to hand it over — by design. | The message names which of five causes applied: opaque token, no scope claimed, deployment ignored the narrower request, wrong `audience`, or `invalid_scope`. Fix the named cause in the context document or the deployment's application config. |
| `auth.organization_switch_unsupported` | The context's `organization` names something other than its `login.tenant`. | Make them match, or use a context whose home tenant is the target organization. |
| `auth.product_not_configured` | A module asked for an audience or scope this context does not register for it, or a login named no resource server a ThunderID deployment requires. | `choreo context product add <product> --url <url> [--replace]`, or `choreo context create <name> --login-product <product> --url <url>`. |
| `auth.scope_not_granted` | A module asked for a scope the product's sign-in asked for and the identity provider left out, because the user's roles do not carry it (ThunderID answers that with a 200). The sign-in records what it was granted; a request that names no scope is given that instead of being refused. | An administrator gives the user a role carrying the scope named; signing in again before that cannot add it. Afterwards, `choreo login --only <product>`, or a logout and login for the login product. |
| `auth.audience_not_declared` / `auth.scope_not_declared` | The module asked for more than its own installation declares. | Reinstall the module; this is not a context problem. |
| `auth.login_not_required` | `choreo login` was run against a context that carries its own credential. | Just run the command; there is no session to establish. |
| `auth.device_secret_unavailable` | A ThunderID product whose session comes from the sign-in's device secret (`login.productSessions: exchange`) could not get one: the provider offers no `device_sso`, it handed out no secret (likely because the browser was already signed in), the secret expired, its sign-on ended, or it answers in another organization. Nothing falls back to the browser. | What the refusal names: `choreo logout` then `choreo login`, `choreo login`, or `productSessions: browser` in the context's login through `choreo context edit`. |
| `auth.organization_unconfirmed` | A device-code sign-in (`choreo login`, or `choreo org use <id>`) on a context that records an organization returned tokens that name none, so it cannot be told whether the page signed in to that one; the sign-in is revoked and nothing is stored or recorded. | `choreo logout`, open the sign-out URL it prints on the device you signed in with, then `choreo login` and choose the organization the refusal names on the sign-in page; or set `kind: oauth-browser` through `choreo context edit`, whose sign-in goes to the organization itself. |
| `auth.non_interactive` | A browser or device login was attempted under `--no-input` or `CHOREO_NO_INPUT`. | Use a `client-credentials` context for automation, or drop the flag/variable to run interactively. |
| `auth.kind_not_implemented` | The context's `login.kind` is `pat`, which the schema names but this release does not implement. | Use `oauth-browser`, `oauth-device`, or `client-credentials`. |
| `auth.session_issuer_mismatch` | The stored session was established against a different issuer than the context now names. | Run `choreo login` again. |
| `auth.session_required` | Nothing is stored for a product and `--no-input`/`CHOREO_NO_INPUT` forbids the browser that would authorize it. | `choreo login --only <namespace>` where a browser can open. |
| `auth.reauthorization_required` | A session for the product is stored, but the deployment would not renew it to the permissions the module needs. | Log in again where a browser can open; if it still refuses, an administrator has to grant the role. |

## JSON output

Every command accepts `--output json` (`-o json`), before or after the command
name, and so does the `output` preference. Standard output is then exactly one
JSON object, whether the command succeeds or fails (ADR 0023). The one
exception is `choreo completion <shell>`, which prints the script a shell sources
as it is; when it fails, it writes the error document like any other command.

On success the object is the command's own result, its members at the top
level. When the table form ends with a `Next` line, the object carries `next`:
the commands that line names, as runnable lines with the real names and ids
filled in, at most three. A placeholder such as `<url>` stays only where the
shell cannot know the value. A result with no next step has no `next`. A
command whose report is only prose, such as `choreo login` or
`choreo product install`, writes it as `message`, with `next` read from its `Next`
line. A command that printed nothing writes `{}`.

On failure the object has an `error` member, and the exit status is the
problem's class, as below:

```json
{
  "error": {
    "code": "contexts.unknown_context",
    "category": "not_found",
    "message": "no context named \"staging\" is configured",
    "recovery": "Run choreo context list to see the configured contexts, then choreo context use <name> to select one.",
    "next": ["ws context list", "ws context use <name>"],
    "exit": 66
  }
}
```

`recovery` is left out when the problem has none; it says why each command is
suggested. `next` is always present, and lists the commands the recovery names
in the shape a result's `next` has. A command that
rendered a JSON report before it failed, such as `choreo doctor`, keeps its members
and gains `error`; one that printed prose keeps it as `message`. The same
problem is still written to standard error as prose. A product module's problem
is reported the same way.

## Exit classes

The shell alone decides the process exit status: a module returns a typed
problem and the shell maps its category to one of these classes. The mapping is
a stable contract for automation, so a script may branch on the status without
parsing any output.

| Status | Class | What produces it |
| --- | --- | --- |
| `0` | Success | The command completed. |
| `64` | Usage | Invalid arguments, flags, or configuration, including a malformed context document and a command or flag that does not exist. |
| `66` | Not found | A named thing that does not exist: a context, a product record, a module or module version, or a product's resource. |
| `68` | Unreachable | A service that gave no answer: the module catalog origin (including `choreo doctor --online`'s catalog check), or an identity provider no network path reaches. |
| `69` | Module trust | A module integrity, signature, platform, or compatibility failure. |
| `70` | Module process | A protocol violation, or a module process that failed to launch or crashed. |
| `73` | Conflict | A thing that already exists, such as a context or product record of that name, or a resource in a state that refuses the change. |
| `75` | Product service | A failure the product service itself reported. |
| `77` | Authentication policy | An authentication or broker policy failure, including no context selected, and a missing or expired session. |

An unrecognized problem category is reported as a module process failure, `70`,
rather than as success. Statuses 66, 68, and 73 were added in ADR 0023; a
module built before them reports a missing or conflicting resource with the
class its author chose then.

One command opts out of the `77` class on purpose: `choreo example status`
reports a broker refusal as fields of its result and exits `0`, because
whether access was granted is the question it exists to answer, and a report
that cannot say "no" cannot answer it. A gate that must fail without access
runs `choreo example call` or `choreo example whoami`, which keep the `77`
class for the same refusal.

## Non-interactive use

`--no-input` declares that nothing may prompt, open a browser, or wait for a
human. Every shell command accepts it, before or after the command name.
`CHOREO_NO_INPUT`, set to any non-empty value, does the same for every
invocation in the environment. A job that sets either wants to fail fast on a
misconfigured context rather than hang until its own timeout. A standard input
that is not a terminal refuses every question the same way, since nobody could
answer it, but it does not stop a browser login, which a person completes in
the browser rather than on standard input.

When a question may be asked, it is asked on standard error, never standard
output. On a terminal it is drawn as a form: options are picked with the arrow
keys and Enter, an answer is checked as it is typed, and Ctrl+C or Esc cancels
with `shell.cancelled`, having written nothing. Where standard error is not a
terminal, and whenever `CHOREO_ACCESSIBLE` is set to any non-empty value, the
same questions are printed as numbered, line-oriented prompts, which suit a
screen reader (ADR 0017).

A browser or device login under `--no-input` is refused with
`auth.non_interactive` and exit class `77`. Automation authenticates with a
client-credentials context instead, which acquires access inline with no login
step.

`--no-input` is the shell's own flag on a product command line too, read
wherever it is written, like `--verbose`, and never forwarded to the
module. Wherever ends at a bare `--`, as it does for `--output` and
`--context`: everything after the separator is the module's, unread, so
`choreo <namespace> call /x -- --no-input` hands the module the word and
leaves the shell interactive. A module flag whose value is that literal
word takes it attached, `--description=--no-input`, because the shell
reads the separated spelling before it knows which of the module's flags
take values. A product command that finds no session yet for its own product
opens the browser to authorize it, printing the product and the issuer
first, unless `--no-input` or `CHOREO_NO_INPUT` asked otherwise, in which
case it refuses with `auth.session_required` and exit class `77`, naming
the control that refused and `choreo login --only <namespace>` as the way to
establish that session ahead of time. Whichever of the two asked, or when
standard input is not a terminal, the module is handed `CHOREO_NO_INPUT=1`, so a
module reads one spelling.

A product command that deletes something asks first, the way `choreo product
remove` does: the module sends its question over the module contract and the
shell draws it on standard error, as a form at a terminal and as a `[y/N]`
line prompt elsewhere, then answers the module (ADR 0021). `--yes` on the
command line, which is the module's own flag, deletes without asking.
Answering no, or cancelling, is `shell.cancelled` and exit class `64`, and
nothing was changed. Under `--no-input`, `CHOREO_NO_INPUT`, or a standard
input that is not a terminal, the shell refuses the question with the same
`shell.non_interactive` and exit class `64` as `choreo product remove`, naming
the command as typed and the one control that fired, and the module calls
nothing: `choreo apim api delete abc --no-input` is refused with `choreo apim api
delete abc needs to be confirmed, and --no-input asked that nothing prompt`
and the recovery `Pass --yes to proceed without a prompt, or drop --no-input
to be asked.` Today `choreo apim api delete`, `choreo apim project delete` and `choreo
iam resource-server delete` ask.

## Diagnostics

`--verbose` writes what the shell attempted to standard error, never standard
output, as slog text, or as JSON lines under `--output json`. Every shell
command accepts it, before or after the command name, and on a product command
line it is the shell's own, never forwarded to the module. `CHOREO_DEBUG`, set to
anything but empty, `0` or `false`, does the same for every invocation in the
environment. A `--verbose` written on the line wins over the variable, so
`--verbose=false` silences one command under `CHOREO_DEBUG=1`. Attribute values
that name a token, code, secret, password, API key or credential are written as
`[redacted]`, as are the user info and the secret query and fragment parameters
of any URL and anything shaped like a JWT, whatever the attribute is called
(ADR 0026).

When diagnostics are on, a product module is handed `CHOREO_DEBUG=1`, and its
standard error is kept up to 256 KiB instead of 8 KiB. A module built against
SDK v0.5.0 or later logs through `Request.Log` and `httplog.Transport` there,
through the same redaction; one built earlier writes what it always did.

Every run is also recorded in `<state root>/cli/logs/choreo.log` (inside
`CHOREO_HOME` when set), which is private to its owner (`0600`, in a `0700`
directory), JSON lines, and rotated at 1 MiB with two older files kept,
`choreo.log.1` and `choreo.log.2`. Each run writes `a run started` (shell version,
platform) and `a run ended` (the command in declared words such as `choreo
context use`, exit code, problem code when it failed, duration), and nothing
else: no argument, flag value, problem message, or context, organization or
account name. Under `--verbose` or `CHOREO_DEBUG`, the file also receives every
diagnostic and every line the module wrote to standard error. A completion
request writes nothing, and a file that cannot be written never fails a command
or prints anything; `choreo doctor` reports it. `choreo doctor` also points at the file
when the last run failed.

```sh
CHOREO_DEBUG=1 choreo apim api list
tail -n 20 ~/.choreo/cli/logs/choreo.log
```

## Trusting a deployment's certificate

Every self-hosted product serves TLS with a self-signed certificate on a fresh
install, and until it is trusted the shell cannot read the issuer's discovery
document, so login fails before a browser opens and every product command
fails at the same point. The shell refuses with `auth.certificate_untrusted`
and exit class `77`, naming the host and port it dialled and carrying the two
commands below with them filled in; `choreo doctor --online` reports the same
refusal from its issuer check. The operating system's trust store is the
ordinary answer. Where it cannot be changed, `CHOREO_CA_FILE` names a PEM file
whose certificates the shell trusts beside the system roots, for every request
the shell itself makes:

```sh
openssl s_client -connect localhost:9443 -showcerts </dev/null 2>/dev/null \
  | awk '/BEGIN CERT/,/END CERT/' > localhost-9443.pem
export CHOREO_CA_FILE=$PWD/localhost-9443.pem
```

The variable must be exported in the shell that runs `choreo`. It never narrows
trust. A file that cannot be read, or holds no certificate, is refused with
`shell.ca_file_unreadable` and exit class `64` before anything reaches the
network. A product module is a separate process; it is handed the variable and
applies the same trust on its own. See [Login errors](#login-errors) above for
the same commands beside the rest of the login refusals.

## What a module may ask the broker for

A module asks the shell for access by audience and scopes. The audience must
be one its receipt declares. A scope must be declared by the receipt, or be
recorded on the selected context's product entry for that module's
namespace: the entry is the user's own statement of what the shell may
request for that product, and a module that calls the user's API through a
product, such as a gateway, cannot know that API's permissions in advance.
A scope neither the receipt nor the entry names is refused with
`auth.scope_not_declared`. The product entry's scopes remain the ceiling
for every request, whichever party declared them. A request naming no
scopes at all asks for exactly the entry's recorded scopes, which is what
lets a module stop carrying a `--scope` flag on every command.

## What a module process can see

A product module runs with an environment built from nothing. Four things
are added back: `CHOREO_CA_FILE`; `CHOREO_NO_INPUT=1` when `--no-input` or
`CHOREO_NO_INPUT` asked that nothing prompt; `CHOREO_DEBUG=1` when `--verbose` or
`CHOREO_DEBUG` turned diagnostics on; and every variable named
`CHOREO_<NAMESPACE>_*` for that module's namespace, upper-cased: `CHOREO_IAM_`
for `iam`. That is how a secret a command needs, such as an administrator
password for a one-time bootstrap, reaches the module: the user exports it
under the module's prefix and names it on the command line. A module never
sees another module's variables, and nothing else a CI runner exported. An
empty variable is not passed at all.

## Sample output

### Version

```text
$ choreo version
Choreo CLI   v0.1.0
Protocol   v3, v2
Platform   darwin/arm64

Installed modules
NAME   VERSION   PLATFORM
am     v1.2.0    darwin/arm64
apim   v0.9.0    darwin/arm64
intg   v0.4.0    darwin/arm64
```

### Active context

```text
$ choreo whoami
Context   cloud-us
Email     jane@example.com
Status    logged in
```

`Status` is `logged in`, `not logged in`, `session expired`, or `machine
credentials, no login needed` for a client-credentials context. With no context
selected, `choreo whoami` says so and exits 0; with no stored session, it names
`choreo login` as the next step. `--output json` carries the detail the table
leaves out: the issuer, organization, subject, session expiry, and each
product's access and session. `sessionExpiry` reads `not stated by the issuer`
when the identity provider discloses no refresh-token lifetime, which is the
common case and not an error; it is never the access token's own, much shorter,
expiry.

### First login against a self-hosted issuer

```text
$ choreo login --url https://idp.customer.example --client-id wso2-cli \
    --context customer

Context   customer
Email     ops@customer.example
Status    logged in

Created context "customer".
It is the first context, so it is now the selected one.

No products are configured for this context. A self-hosted deployment is not discoverable, so record each product's URL:

  choreo context product add <product> --url <url> --context customer
```

The login opens the browser and says so on the diagnostic stream, followed by
`If the browser does not open, visit: <url>` with the authorization URL. The URL
is printed every time, because an opener that starts cleanly may still show
nothing (over SSH, on a headless machine, or under `CHOREO_NO_BROWSER`); when no
browser could be opened at all, the URL follows `Open this URL to log in:`
instead. Either way the login can be finished from another machine. It is an
instruction to act on rather than the command's result, so a caller redirecting
standard output still sees it.

### Ending a session

```text
$ choreo logout

Ended the session for the "cloud-us" context.
Context            cloud-us
Session            ended
Revocation         confirmed
Product sessions   none
Browser session    sign-out opened at https://api.asgardeo.io/t/acme/oauth2/token

The identity provider accepted the request to revoke this session's refresh token.

Each identity provider's sign-out page was opened in the browser, so the next login prompts for credentials again.

Only this context's sessions were ended. Ending the browser sign-on may also end other sessions the identity provider issued to you, depending on the provider.
```

`Revocation` is `confirmed` when the identity provider accepted the request,
`not-attempted` when it publishes no revocation endpoint and so was never asked,
and `failed` when it was asked and did not accept, or could not be reached. The
shell-owned session is removed under all three, and the command succeeds under
all three; what changes is only what it claims. `--output json` renders the same
fields as a JSON object, which is the only way a script can read which of the
three happened. See
[ADR 0010](../adr/0010-best-effort-revocation-on-session-end.md).

### Context

```text
$ choreo context apply -f team-context.yaml --use local

Applied the context file.

CONTEXT   ACTION   CHANGES
local     create   -

Sessions ending: none

Next  Run `choreo login`.

$ choreo context list
CURRENT   CONTEXT   TYPE     ISSUER                  PRODUCTS   ORGANIZATION   PROJECT
*         local     onprem   http://localhost:8501   apim,iam

$ choreo context create staging --login-product iam --url https://idp.staging.example

Created the "staging" context.

Context         staging
Type            onprem
Login           oauth-browser
Issuer          https://idp.staging.example
Client ID       wso2-cli
Login product   iam
Products        iam
Organization
Project
Selected        no

Next  Run `choreo context use staging`, then `choreo login`. Add more products with `choreo context product add <product> --url <url>`.
```

`choreo context show` shows that same document whole, wherever it lives:

```text
$ choreo context show
Path      /home/alex/.choreo/cli/contexts.yaml
Written   yes

Schema version: 4
Selected context: local

Contexts
CURRENT   NAME    TYPE     KIND            ISSUER                  LOGIN PRODUCT   CREDENTIAL SOURCE     ORGANIZATION   PROJECT
*         local   onprem   oauth-browser   http://localhost:8501   iam             secure store: local

Products
LOGIN   CONTEXT   RECORD         URL                     AUDIENCE                     SCOPES   GRANT
        local     apim           http://localhost:9251   http://localhost:9251                 exchange
        local     apim/gateway   http://localhost:9091   http://localhost:9091
*       local     iam            http://localhost:8501   https://localhost:8090/mcp   system
```

On a machine nothing is set up on yet, the path is still reported, naming
what would need to change (`CHOREO_HOME`) to point somewhere else:

```text
$ choreo context show
Path      /home/alex/.choreo/cli/contexts.yaml
Written   no

No context document has been written yet.

Run choreo context apply -f <file> --use <name> with the file your platform team shares, or choreo context create <name> --login-product <product> --url <url> --use.
```

### Module inventory

```text
$ choreo product list
PRODUCT     INSTALLED   CHANNEL   UPDATE
am          v1.2.0      stable    v1.3.0 available
apim        v0.9.0      stable    current
intg        v0.4.0      —         pinned to v0.4.0
iam         —           stable    v0.1.0 to install

1 product has an update available. Run choreo product update --all to take it.
1 product is current.
1 product is pinned and will not be updated.
1 product is not installed. Run choreo product install iam to install it.
```

A product the catalog publishes that is not installed, such as `iam`
above, is a row of its own: INSTALLED shows `—`, CHANNEL the channel a plain
install would follow, and UPDATE the version that install would take. A product
published only on prerelease names that channel, and the install command
beneath the table adds `--channel prerelease`, since a plain install follows
stable.

CHANNEL names the channel a module follows for updates; it shows `—` for a
module installed at an exact version with no channel chosen, such as
`intg` above. A pin overrides the channel — it is what makes a pinned
prerelease installable without putting the module on that channel — so there
is no channel to name while the pin holds, and the blank cell is not a
prediction that the module would move to stable once unpinned: `choreo product
install intg` without `@<version>` records whatever channel that
command names, stable by default, which need not be the channel the pinned
version actually came from.

Credentials are never shown by these commands. Tokens are stored separately in
the operating system's secure credential store.
