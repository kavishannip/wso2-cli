# Choreo CLI

The Choreo CLI provides one shell for independently released, WSO2-owned product
command modules.

## Language

**Shell**:
The user-facing `choreo` command, for Choreo Cloud, that owns shared policy and
dispatches product commands (ADR 0030).
_Avoid_: Root CLI, host CLI

**Product module**:
An independently released executable that owns one WSO2 product namespace and
implements that product's commands through the module contract.
_Avoid_: Plugin, extension

**Product namespace**:
The unique top-level command name assigned to one product module.
_Avoid_: Module name, command prefix

**Example module**:
A non-product module used only to prove and test the shell, SDK, and module
contract before a real product is migrated.
_Avoid_: Pilot module, Agent module

**Product descriptor**:
What a product module declares in its manifest about reaching its product:
whether the product is an identity provider, how its issuer is named from a
URL, how tokens are bound, the scopes its commands need, and the grant and
machine strategies it accepts. `choreo context create --login-product`,
`choreo context product add` and `choreo context apply` fill a context's product
record in from it when the record is written; a module without one is
recorded exactly as the user states it.
_Avoid_: Product config, connect metadata

**Module contract**:
The mandatory versioned interaction between the shell and a product module.
_Avoid_: Plugin API

**Module receipt**:
Shell-owned local metadata that identifies an installed module executable and
the compatibility and integrity facts needed to resolve it without execution.
_Avoid_: Manifest

**Managed module store**:
The shell-owned local installation area from which module versions and receipts
are resolved.
_Avoid_: Plugin directory, PATH

**Module catalog**:
The two files generated from the tags that exist and served over HTTPS, from
which the shell discovers what module versions were published and where their
artifacts are. It is a build output, not curated metadata.
_Avoid_: Registry, index

**Catalog index**:
The single catalog file naming the latest version on each channel for every
product namespace, whose size is bounded by namespaces and channels rather than
by release history.
_Avoid_: Manifest, listing

**Development origin**:
A catalog origin serving locally built module archives, from which a developer
installs a module that has never been published. It is read by the same client,
and produces the same installation, as the published origin.
_Avoid_: Local registry, fake catalog

**Module version**:
A module's own release version, moving independently of the shell version, the
protocol version, and the SDK version. A module tag carries it, and the catalog
publishes it per channel.
_Avoid_: Version, release number

**SDK version**:
The Go module version of the public SDK a module compiles against. It is the
version a module's `go.mod` names, and it says nothing about which shells can
launch the module: the protocol version alone decides that.
_Avoid_: Contract version, API version

**Release channel**:
The track a module version is published on, derived from its version: a version
carrying a prerelease identifier is a prerelease and every other version is
stable.
_Avoid_: Stream, ring

**Integrity-checked module**:
A module whose executable still matches the digest in its local receipt, and
whose archive matched the digest the catalog published for it at install time.
Nothing attests to the authenticity of the catalog entry itself.
_Avoid_: Verified module

**Architecture proof**:
A non-production vertical slice that validates the riskiest architectural
boundaries without claiming user-ready product value.
_Avoid_: Pilot release, minimum viable product

**Context**:
One named target a command runs against: how the shell logs in, the products it
reaches from that login, the sessions it holds, and optionally the organization
and project to act within. Each context owns its sessions; no two share a
credential reference. It replaces the account of earlier schemas (ADR 0016).
_Avoid_: Account, identity, profile, environment

**Context document**:
The complete local record of every context on this machine, `contexts.yaml`.
It is the only thing the shell reads at command time; nothing in it is derived
when a command runs.
_Avoid_: Config file, contexts config

**Input file**:
A short, shareable description of contexts, in YAML or JSON, that
`choreo context apply` reads.
It leaves out whatever installed product descriptors know and never names a
credential reference or a selection; applying it writes complete records into
the context document.
_Avoid_: Team config, template

**Frozen defaults**:
Descriptor-derived values written into a context's records when they are
created or applied, so that a later product update changes no authentication
behaviour until the context is applied again.
_Avoid_: Live defaults, inherited values

**Login mode**:
How one interactive context's session is established on the machine at hand —
through a browser on this machine, or through a code approved on another
device. It is a property of the machine and the moment, not of the context's
credentials, so the same context may be established either way.
_Avoid_: Login type, authentication kind

**Sign-on**:
The identity provider's own browser session, held by the browser rather than
by the shell. One sign-on answers every authorization the shell runs for that
context, so a person enters credentials once however many products follow.
_Avoid_: SSO session, browser login, auto sign-in

**Product session**:
The authorization one interactive context holds on this machine for one
product namespace, kept in the OS secure store under that context's
credential reference. It is bound to one issuer, one client, one scope set
and one resource, and is presented only for a record that still asks for
exactly that, so no product session carries another product's authority.
_Avoid_: Session, login, credential, token

**Login session**:
The product session of a context's login product. Its authorization is the
one that establishes the sign-on every other product session is obtained
through.
_Avoid_: Master session, primary session, parent session

**Project**:
A Choreo Cloud grouping of one organization's work across products, owned by
Choreo Cloud's platform service; products only read it. A context selects one
by its id, which the shell passes to every module (ADR 0028).
_Avoid_: Workspace, apim project, intg project

**Platform session**:
The product session a Choreo Cloud context holds for the platform service, under
the reserved key `cloud`, which `choreo project` commands are reached through. It
is derived from the context rather than recorded in it, and ends with the
context's other sessions.
_Avoid_: Cloud product, console session

**Console**:
A Choreo Cloud web console a person opens in a browser. The cloud console is
the one the environment file names (`console`), which publishes where every
product console is; a product console is where one product's pages are, which
a Cloud login records on the product as `console`. A console is a place a
result links to, never a service the shell or a module calls (ADR 0029).
_Avoid_: Portal, UI, dashboard, console URL for an API endpoint

**Coding agent**:
An AI assistant that runs commands for a person, such as Claude Code, Codex,
Cursor, Gemini CLI or Copilot. It runs `choreo` the way a person does and
learns how from the skill.
_Avoid_: Agent (alone: in `choreo am` an agent is what Agent Management
deploys), AI, assistant, bot

**Skill**:
The `choreo-cli` folder of instructions a coding agent reads before it runs
`choreo`. It is edited in `wso2/agent-skills`, embedded in the shell, and
copied into a coding agent's skills folder by `choreo skill install`; the
shell owns only the copies its record names (ADR 0031).
_Avoid_: Plugin (the marketplace package that also carries it), prompt, rules

**API access**:
The access a module is granted, for one command, to call one API its product
serves the way a consumer would: exchanged from the login session for the
audience the API itself declares, which no context records, and stored
nowhere. It is the `api` record of a broker request (ADR 0018).
_Avoid_: API token, test token, invocation token

**Login product**:
The product a context logs in through, written into the context's login block
(`login.product`) so that a product recorded later cannot displace it. A
context that logs in through a bare issuer has none.
_Avoid_: Default product, primary product

**Issuer identifier**:
The issuer a context's identity provider names in its OpenID configuration and
its tokens (`login.issuerId`), declared only for a provider whose identifier
is not the URL its configuration is read from (`login.issuer`). It is what
discovery and the identity token are checked against; sessions stay bound to
the URL (ADR 0020).
_Avoid_: Issuer alias, issuer name, discovery URL

**Acquisition strategy**:
How one product's access is obtained for a context: direct, sibling,
exchanged, derived, federated, or inline. It follows from what the context
records about the product, not from a choice made at the command line.
_Avoid_: Auth method, grant type, flow
