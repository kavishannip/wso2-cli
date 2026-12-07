# ADR 0029: WSO2 Cloud Console Addresses from the Console List

**Status:** Accepted

A coding agent that runs `ws` checks outcomes with CLI reads and then gives the
person one place to see what was made: a page in a WSO2 Cloud console. Before
this, no result carried such a link and nothing in `ws` knew where a console
was, so the agent either built a URL by guessing or asked the person for it.
This records four decisions.

## The environment names the cloud console, and the cloud console names the rest

A console's address cannot be derived from `baseDomain`, as a product's API
gateway is. The cloud console is `cloud-console-development.gateway.dev.cloud.wso2.com`
on dev and `console.cloud.wso2.com` in production, and each product console is
its own per-environment setting with overrides; on dev, Agent Manager's is
served under the cloud console's host at `/agent-management`.

So the environment file (`<state>/cloud/<env>.yaml`) gains one optional value,
`console`: the cloud console's origin, an `https` origin with no path. At each
login of a Cloud context, the shell reads `<console>/platforms.json`, the list
every WSO2 Cloud console's app switcher reads (the cloud console's product
console integration guide, section 4.8, version 1), and records on each
product where its console is, as the product record's `console`. The core maps
namespaces to the list's ids in its Cloud product table: `am` is
`agent-manager`, `intg` is `integration-platform`. `ws` keeps no list of
console addresses of its own and builds none from `baseDomain`.

Only an absolute entry served over `https` is taken (plain `http` only on a
loopback host, the rule every URL in a context follows); a relative entry,
such as the cloud console's own `/`, and an unknown id are left out. The cloud
console itself is not recorded on the context: like the platform service's
address (ADR 0028), it is read from the environment file when a project
command needs it.

Alternatives were the environment file carrying every product console's
address, which duplicates a list the cloud console already publishes and
drifts from it, and a console address per product in the module descriptor,
which cannot vary by environment.

## A failed read records nothing and fails nothing

A console is a link, not access. No `console` in the environment file, a list
that cannot be fetched within five seconds, an answer that is not `200`, and a
document that is not a version 1 list (stage and production answered the path
with the console's HTML page on 2026-12-07) all record nothing, and the login
goes on. The reason is a debug line, shown under `--verbose`.

## Each login refreshes the record, and a failed read keeps it

A login that reads the list brings each product record the login wrote itself
(still at the URL and audience the environment gives it, the test scope
refreshes use) up to the list: a moved console is updated and a product the
list no longer names loses its console. A login whose read fails changes
nothing, so the last list read stands. A record a person pointed elsewhere
keeps its console. Unlike a scope refresh the change is not announced: it
grants nothing, and a session's binding does not include it, so no session
ends.

## Modules are told where; each module says which page

The module contract's `InvocationContext` gains `console_endpoint` (field 6,
that product's console) and `organization_handle` (field 7, on WSO2 Cloud the
login session's `ouHandle`, such as `tooling-team`), the two values every
console path needs. Unknown fields are ignored within a protocol version, so,
as with `project` (field 5), there is no protocol bump: an older module skips
them and an older shell sends neither. `module.Context` carries them as
`ConsoleEndpoint` and `OrganizationHandle`.

Each module builds its own page paths and puts the full URL in its result; the
core builds links only for its own results. `ws project create`, `use` and
`current` carry `consoleUrl`,
`<cloud console>/organizations/<organization handle>/projects/<project id>`,
the cloud console's project route, whose `:name` is the project's id. Either
value empty, no link: the field is left out, never built from a guess. No
list result carries a link. A coding agent copies a link from a result and
never builds one.

The handle is read from the stored login session's tokens rather than recorded
on the context, so a sign-in to another organization moves it with the
session. Shell commands declare their result fields with
`cobratree.ResultFields`, as a module's do, so `ws help --output json` lists
`consoleUrl` where a command can return it.
