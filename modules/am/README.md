# The am product module

The `am` module manages agents on WSO2 Agent Management, through its own API
(`agent-manager-service`).

It is a WSO2 CLI product module. It is a separate program: the `ws` shell
resolves it from the managed module store and launches it, and the two speak the
module contract over the module's standard input and output.

It lives in this repository and is released by its own tag, independently of the
shell and of every other module:

```sh
git tag am/v0.1.0-rc.1
git push origin am/v0.1.0-rc.1
```

That tag builds the module for every supported platform, publishes the archives,
and regenerates the module catalog a user installs from. A release is refused if
no shell that exists can launch it.

## Working on it

```sh
# From the repository root.
make build-module NAMESPACE=am
make test-module NAMESPACE=am
make install-module NAMESPACE=am   # then ./bin/ws am status
```

The workspace composes this module with the SDK from source, so a change to the
SDK reaches it without a release. The `go.mod` here requires the published SDK
at the version every other module in this repository requires, and carries no
`replace` directive.

## How it reaches Agent Management

On a WSO2 Cloud context, `ws login` records the product itself: the API at
`https://<environment>-wso2cloud.gateway.<base domain>/agent-manager-service-agent-manager-api/api/v1`,
and the observer that serves agent build and runtime logs,
`https://agent-manager-observer.obs.dp.<base domain>`, as the product's
gateway. Both are bound to the shared resource server `urn:wso2:cloud` with the
scopes in `module.json`. The module asks for the logical audience
`agent-management` and never sees any other credential.

Agent Management reads the organization from the token. The `/orgs/{org}`
segment of its paths only routes, so the module sends the context's
organization there, or `default` when the context names none.

On any other deployment, record it by hand:

```sh
ws context product add am --url <agent management API URL> --gateway <observer URL>
```

## Commands

| Command | Does |
| --- | --- |
| `wso2 am status` | Reads one project to prove the API answers and accepts this context's access, and reports the endpoint, organization, context project and observer; its next step names `wso2 project use` when the context selects no project. Without a recorded product it answers from the context alone and says how to record one. |

Projects are the shell's (`ws project list|use|current|create|delete`, ADR
0028), so this module has no project group. Its commands that act within a
project take `--project`, which defaults to the project the context selects.

Every failure keeps the API's own words. A missing product URL is
`am.product_not_recorded` (exit class 64). No answer at all is `am.unreachable`;
401 and 403 are `am.not_authorized`; 404 is `am.not_found`; any other 4xx is
`am.call_failed`, pointing at the command line; a 5xx is `am.product_failed`.

## What this module must not do

It must not import anything under the shell's `internal` tree, and it must not
print to standard output: that stream carries protocol frames, and anything
written there directly corrupts them. Diagnostics go to standard error. Both
rules are asserted for every module under `modules/`, including this one, by the
tests in `internal/boundaries`.
