# Planning a product module

Use this when preparing a module spec or tickets with the `/to-spec` and `/to-tickets` templates. Before publishing, read [issue mechanics](../../../docs/agents/issue-tracker.md) and [triage labels](../../../docs/agents/triage-labels.md).

## Module sheet

Every row gets a value before the spec is written. Each one is costly to change after release.

Read [command design](../../../docs/guides/command-design.md) before defining the tree, and [Call your product](../../../docs/guides/build-module-quickstart.md#3-call-your-product) before deciding access requirements.

Write decisions in issues as prose. The third column locates their implementation for the builder and stays out of the issues.

| Row | What to decide | Where it lands |
| --- | --- | --- |
| Product | The WSO2 product and which deployments it serves (ThunderID, Identity Server, Asgardeo, APIM…) | Spec problem statement |
| Namespace | Choose a sanctioned product namespace from [ADR 0015](../../../docs/adr/0015-one-word-per-concept-in-the-command-surface.md) and [requirements](../../../docs/product-requirements.md). An absent namespace is an ADR conflict requiring its own prerequisite. Check availability and syntax using [Generate it](../../../docs/guides/build-module-quickstart.md#1-generate-it) | `Namespace`, `module.json`, program path `choreo-module-<ns>`, tag prefix |
| Title | Human name shown in `choreo product` listings | `module.json` `title` |
| Command tree | Every path with arguments, flags and provider limits, following the command design guide. Resource grouping is optional when the namespace names the primary resource. Include `status` | Cobra tree in `commands()` |
| Product API | Base URL source (always `request.Context.Endpoint`), paths each command calls, auth header, pagination | `internal/<product>/client.go` |
| Audiences | Logical names such as `<ns>-management`, never a deployment URL; the user maps them in the context | `module.json` `capabilities.authAudiences` and `module.Options.AuthAudiences` |
| Scopes | Per audience, the minimum each command needs | `authScopes` and `AuthScopes` |
| Product descriptor | Whether [capabilities.product](../../../docs/reference/module-manifest.md#capabilitiesproduct) is declared, with its provider, clientId, audience binding, scopes and machine strategies, or deliberately absent | `module.json` |
| Result schemas | One `<ns>.<noun>/v1` per result shape, fields in display order | Schema constants |
| Failure map | For each refusal: code `<ns>.<snake_case>`, category (usage / product_service / auth_policy) and recovery line | `access.go` helpers |
| Test seam | `testkit.Run` against an `httptest` stub of the product API: the one seam, reused by every ticket | Spec Testing Decisions |
| Out of scope | Commands deferred, deployments not served | Spec Out of Scope |

## Spec shape

- Title: `spec: <namespace> product module for <product>`.
- Problem Statement names the journey users do today without the module (curl, console, product UI, hand-written scripts), then shows the target journey as one annotated `choreo <ns> ...` shell block a reader can follow top to bottom. Issue #166 is the worked example if you can reach the tracker.
- User stories cover every command in the tree, the first-run `status` path, and each refusal a user can hit (no product recorded on the context, access denied, deployment unreachable, bad input).
- Implementation Decisions carry the module sheet as prose. No file paths.

## Ticket slicing

Tickets are titled `feat(<ns>): <what a user can now do>`.

1. **Tracer bullet** (unblocked): scaffold, `status`, and one read-only `list` command calling the product API with brokered access, installed and run under `./bin/choreo`. This proves namespace, manifest, audience and scope declaration, client and test seam together.
2. **One ticket per command group** (blocked by 1): each adds its `list`/`create`/… verbs with their tests. Groups that don't share code run in parallel.
3. **Cross-cutting behaviour** such as pagination or provider checks: its own ticket if more than one group needs it; it blocks those groups.
4. **Release** (blocked by all): `make gate-module`, then a prerelease tag. Label `ready-for-human`, because pushing a tag publishes.
