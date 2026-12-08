# The am product module

The `am` module manages agents on Choreo AI & Agent Management, through its own API
(`agent-manager-service`).

It is a Choreo CLI product module. It is a separate program: the `choreo` shell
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
make install-module NAMESPACE=am   # then ./bin/choreo am status
```

The workspace composes this module with the SDK from source, so a change to the
SDK reaches it without a release. The `go.mod` here requires the published SDK
at the version every other module in this repository requires, and carries no
`replace` directive.

## How it reaches AI & Agent Management

On a Choreo Cloud context, `choreo login` records the product itself: the API at
`https://<environment>-wso2cloud.gateway.<base domain>/agent-manager-service-agent-manager-api/api/v1`,
and the observer that serves agent build and runtime logs,
`https://agent-manager-observer.obs.dp.<base domain>`, as the product's
gateway. Both are bound to the shared resource server `urn:wso2:cloud` with the
scopes in `module.json`. The module asks for the logical audience
`agent-management` and never sees any other credential.

AI & Agent Management reads the organization from the token. The `/orgs/{org}`
segment of its paths only routes, so the module sends the context's
organization there, or `default` when the context names none.

On any other deployment, record it by hand:

```sh
choreo context product add am --url <agent management API URL> --gateway <observer URL>
```

## Commands

| Command | Does |
| --- | --- |
| `choreo am status` | Reads one project to prove the API answers and accepts this context's access, and reports the endpoint, organization, context project and observer; its next step names `choreo project use` when the context selects no project, and `choreo am agent list` when it does. Without a recorded product it answers from the context alone and says how to record one. |
| `choreo am gateway list` | Lists the organization's gateways with their type (`EGRESS`, `INGRESS` or `BOTH`), the environments each serves, and their status. |
| `choreo am gateway show <gateway>` | Shows one gateway, by name or id. |
| `choreo am llm-provider list` | Lists the organization's LLM providers, each with where it is deployed: every gateway's current deployment, as `<environment>: <gateway> <STATUS>`. |
| `choreo am llm-provider show <provider>` | Shows one provider: template, status, whether it is in the catalog, where it is deployed, and its upstream URL, never its key. The next step follows its deployment in the lowest environment: deploy it, wait for it, or redeploy a failed one. |
| `choreo am llm-provider create <name> --template <template> --api-key-variable <CHOREO_AM_*>` | Creates a provider from a template and deploys it to a gateway. The key is read from the named variable and sent only to AI & Agent Management. `--gateway <gateway>` picks the gateway; by default it is the one `EGRESS` or `BOTH` gateway of the lowest environment. `--upstream-url` overrides the template's URL. `--wait` waits until it is deployed. |
| `choreo am llm-provider deploy <provider>` | Deploys a provider to one more gateway, the same default as create, keeping its other deployments. `--wait` waits for that deployment. |
| `choreo am mcp-proxy list` | Lists a project's MCP proxies: each one's id, the integration it fronts, its state where the project's pipeline starts (`Deploying`, `Deployed` or `Failed`), and its deployment in every environment with the gateway URL. `--integration <name>` keeps only that integration's proxy, which AI & Agent Management adds when the integration is deployed; until then the list is empty and its next step repeats it. Once the proxy reads `Deployed`, the next step names `agent mcp create` with its id. |
| `choreo am mcp-proxy show <proxy>` | Shows one MCP proxy by id, with the same state and next step. |
| `choreo am agent list` | Lists a project's agents with their interface, language and path in the repository. |
| `choreo am agent show <agent>` | Shows one agent and the repository, branch and path it builds from. |
| `choreo am agent create <name> --repo <url> --branch <branch> --path <dir> --language <language> --language-version <version> --run-command <command>` | Creates a platform-hosted agent built by a buildpack. AI & Agent Management starts its first build, and a succeeded build deploys itself where the project's pipeline starts, so the command does not wait. `--interface` is `chat` (the default), `custom` or `a2a`; the last two need `--port`. `--env-var KEY=VALUE`, repeatable, sets variables that are not secrets. Every language but `ballerina` needs `--language-version` and `--run-command`. |
| `choreo am agent build run <agent>` | Starts a build of the head of the agent's branch. `--wait` waits until it finishes. |
| `choreo am agent build list <agent>` / `show <agent> <build>` | Lists the agent's builds, newest first, or shows one. |
| `choreo am agent build logs <agent> <build>` | Shows one build's log, read from the observer. `--tail <n>` keeps the last lines. |
| `choreo am agent deploy <agent>` | Deploys the newest succeeded build (or `--build <build>`) where the project's pipeline starts, with the agent's current configuration and bindings. A deploy replaces the agent's variables and file mounts, so the command reads them back and sends them again, stored secrets by reference; `--env-var KEY=VALUE` sets one. `--wait` waits until the new deployment is running and its endpoint answers: AI & Agent Management reads running before the pod a redeploy replaces has started, so the wait then issues the caller's test API key and sends `GET` to the endpoint until the gateway stops answering that it cannot reach the agent (502, 503 or 504). The `GET` starts no conversation and no model call. An agent with no endpoint ends the wait at running. |
| `choreo am agent deployment list <agent>` / `show <agent>` | Shows the agent's deployment in every environment, or in one (`--env`, by default where the pipeline starts): its state, the build it runs, its endpoints, and `needsDeploy`. |
| `choreo am agent llm create <agent> --name <NAME> --provider <provider>` | Binds an LLM provider to the agent where the project's pipeline starts. AI & Agent Management injects `<NAME>_URL`, `<NAME>_API_KEY` and `<NAME>_PROVIDER`, which `variables` lists by name. The provider must be in the catalog and deployed to a gateway of that environment. It takes effect on the next `agent deploy`. |
| `choreo am agent llm list <agent>` / `show <agent> <name>` | Lists the agent's LLM bindings, or shows one by name: the provider, the environments and the variables it injects. |
| `choreo am agent mcp create <agent> --name <NAME> --proxy <proxy-id>` | Binds an MCP proxy to the agent where the project's pipeline starts. AI & Agent Management injects `<NAME>_URL` and `<NAME>_API_KEY`. A project's proxy must be `Deployed` in that environment first. It takes effect on the next `agent deploy`. |
| `choreo am agent mcp list <agent>` / `show <agent> <name>` | Lists the agent's MCP bindings, or shows one by name. |
| `choreo am agent chat <agent> --message <text>` | Sends one message to a running chat agent and shows its reply, as the console's Try It does: it issues the caller's short-lived test API key for the environment and posts `{session_id, message, context}` to the agent's `/chat` with the key in `X-API-Key`. The key is never shown, and the agent is never sent the platform token. `--session <id>` continues a conversation; without it the command starts a new one and shows its id. `--env` names the environment, by default where the pipeline starts. While the gateway cannot reach the agent (502 or 503) the message is sent again; a 504 means the agent got it and was slow to answer, so it is not sent again, and the agent's logs show what it did. |
| `choreo am agent logs <agent>` | Shows what the agent logged in one environment (`--env`, by default where the pipeline starts), read from the observer. `--since <duration>` (default `1h`, at most 14 days) sets the window, and `--tail <n>` (default 100; 0 for every line, up to 1000) keeps the newest lines, at most 1000. |

`deployment show` reports a `state` of `building`, `deploying`, `running`,
`failed` or `stopped`, judged as the console's sample deploy judges it: a failed
newest build or a failed gateway route is `failed`, and a running build is
`building`. An environment past the pipeline's start that the agent was never
deployed to is `not-deployed`, since no deploy lands there. `needsDeploy` is true when an LLM or MCP binding changed after the
environment was last deployed, so the agent does not have it yet; then the next
step is `choreo am agent deploy <agent> --wait`.

`agent create`, `agent show`, `agent deploy` and `agent deployment show` return
`consoleUrl`, the agent's page in the AI & Agent Management console. `agent deploy`
and `agent deployment show` also return `tryOutUrl`, the agent's Try It page in
that environment, but only while the agent is `running`. Both are left out when
the context does not know the console or the organization's handle, which a
Choreo Cloud login records when the environment names its console.

The lowest environment is where the context project's deployment pipeline
starts, or, with no project selected, where any of the organization's
pipelines starts.

The key a provider forwards upstream never goes on the command line. Export it
in your own terminal and name the variable:

```sh
export CHOREO_AM_LLM_API_KEY=<your API key>             # Windows: $env:CHOREO_AM_LLM_API_KEY = "<your API key>"
choreo am llm-provider create support-anthropic --template anthropic --api-key-variable CHOREO_AM_LLM_API_KEY --wait
```

The shell hands this module only `CHOREO_AM_*` variables, so a variable named
otherwise is refused as `am.api_key_variable_namespace`, and one that is unset
as `am.api_key_variable_unset`. Neither refusal, nor any result, carries the key.

Projects are the shell's (`choreo project list|use|current|create|delete`, ADR
0028), so this module has no project group. Its commands that act within a
project take `--project`, which defaults to the project the context selects.

Every failure keeps the API's own words. A missing product URL is
`am.product_not_recorded` (exit class 64). No answer at all is `am.unreachable`;
401 and 403 are `am.not_authorized`; 404 is `am.not_found`; any other 4xx is
`am.call_failed`, pointing at the command line; a 5xx is `am.product_failed`.

The provider commands add their own: `am.provider_not_found`,
`am.provider_exists` (the name is taken), `am.template_unknown`,
`am.no_gateway` and `am.gateway_ambiguous` (no default gateway, or more than
one; name one with `--gateway`), `am.gateway_not_egress`,
`am.provider_deploy_failed` (a `--wait` that saw a deployment fail, with
AI & Agent Management's reason), and `am.wait_timeout`. A create whose every
deployment fails is rolled back by AI & Agent Management, which answers it as a
5xx, so it reads `am.product_failed`.

The agent commands add `am.project_required` (no `--project` and no context
project), `am.agent_exists` (agent names are unique across the organization's
projects), `am.invalid_env_var`, `am.build_not_found`, `am.build_failed` (a
`build run --wait` that saw it fail), `am.observability_not_recorded` (no
observer to read logs from), `am.env_not_entry` (a deploy names an environment
other than the pipeline's start), `am.no_successful_build`,
`am.build_not_succeeded`, `am.deploy_failed` and `am.no_environment`.

The binding commands add `am.provider_not_deployed` (the provider has no
gateway where the agent runs; deploy it with `choreo am llm-provider deploy`),
`am.provider_not_in_catalog`, `am.proxy_not_found`, `am.proxy_not_deployed`,
`am.proxy_not_in_catalog`, `am.binding_exists`, `am.binding_not_found` and
`am.build_in_progress` (AI & Agent Management changes no binding while the agent
builds). No result carries a binding's gateway credential.

`agent chat` adds `am.not_chat_agent` (a custom or A2A agent, which answers on
its own API), `am.agent_not_running` (not deployed, or not running, in the
environment) and `am.chat_failed` (the agent answered with an error, quoted).
A gateway loads a new test key some seconds after it is issued, so the command
sends again with the same key for up to 45 seconds while the gateway answers
401; running the command again would issue a new key and start that wait over.
While the gateway answers that it cannot reach the agent, as it does for a few
minutes after a redeploy, the command sends again every 5 seconds for up to 2
minutes. A failure the agent itself answers is reported at once. A `deploy
--wait` whose endpoint never answers ends with `am.wait_timeout`, saying Agent
Management reads the agent running but its endpoint does not answer yet.

## What this module must not do

It must not import anything under the shell's `internal` tree, and it must not
print to standard output: that stream carries protocol frames, and anything
written there directly corrupts them. Diagnostics go to standard error. Both
rules are asserted for every module under `modules/`, including this one, by the
tests in `internal/boundaries`.
