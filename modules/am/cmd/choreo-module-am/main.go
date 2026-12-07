// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

// Command choreo-module-am is the Choreo CLI product module for WSO2 Agent
// Management.
//
// It is built against the public SDK alone and imports no shell package, which
// is what lets it be released, installed, and updated on its own schedule.
//
// The shell owns rendering. A handler returns semantic fields in presentation
// order and never prints: the same handler answers a table run and a JSON run,
// and the field order here is the order both follow. See
// docs/adr/0003-shell-owned-output.md.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/sdk/cobratree"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// Namespace is the product namespace this module owns. It is the first word of
// every command the module answers.
const Namespace = "am"

// StatusSchema identifies the semantic shape of this module's status result.
// The shell renders it without interpreting it, so a consumer of JSON output
// can rely on the name to know what the fields mean.
const StatusSchema = "am.status/v1"

// NextField is the field name the shell renders as a trailing next-step line.
// Every result this module returns ends with it, so a user is never left
// wondering what to run.
const NextField = "next"

// AgentManagementAudience is the logical name of the AI & Agent Management API this
// module asks the shell for access to. It is the same against every
// deployment: a context maps it to whatever the deployment binds tokens to,
// which on Choreo Cloud is the shared resource server urn:wso2:cloud.
const AgentManagementAudience = "agent-management"

// moduleVersion is this module's own release version. A release injects it:
//
//	go build -ldflags "-X main.moduleVersion=0.1.0"
//
// It moves independently of the shell, protocol, and SDK versions.
var moduleVersion = "0.0.0-dev"

func main() {
	// Standard output carries protocol frames only. Anything this process wants
	// to say goes to standard error, where the shell captures it as bounded
	// diagnostics. See docs/adr/0002-module-transport.md.
	//
	// The tree is served, not its commands: Serve declares the tree to the
	// shell as well, which is what lets the shell answer --help, name a
	// mistyped command, and parse this module's flags before it is launched.
	if err := commands().Serve(context.Background(), moduleOptions()); err != nil {
		fmt.Fprintf(os.Stderr, "choreo-module-am: %v\n", err)
		os.Exit(1)
	}
}

// moduleOptions describe this module to the SDK.
//
// The audience here and in module.json must stay equal: the shell intersects a
// runtime request with what the module declared at installation. AuthScopes
// are the Choreo Cloud permissions the commands ask for, which module.json also
// states as the product's scopes.
func moduleOptions() module.Options {
	return module.Options{
		Namespace:     Namespace,
		Version:       moduleVersion,
		AuthAudiences: []string{AgentManagementAudience},
		AuthScopes:    declaredScopes,
	}
}

// commands builds this module's command tree and binds each command to its
// handler.
//
// Positional arguments are counted in the handler, never through
// cobra.Command.Args: the SDK parses flags but does not run Args validators,
// so one set here would never be consulted.
func commands() *cobratree.Tree {
	root := newCommand(Namespace, "Manage agents on Choreo AI & Agent Management.", "choreo am status")
	statusCommand := newCommand("status", "Report whether AI & Agent Management answers, and what to run first.",
		"choreo am status")
	cobratree.ResultFields(statusCommand, "endpoint", "organization", "project", "observer", "reachable",
		NextField)
	root.AddCommand(statusCommand)

	gatewayCommand := newCommand("gateway", "List the organization's gateways, where LLM providers are deployed.",
		"choreo am gateway list",
		"choreo am gateway show <gateway>")
	gatewayListCommand := newCommand("list", "List the organization's gateways and the environments they serve.",
		"choreo am gateway list")
	cobratree.ResultFields(gatewayListCommand, "count", "rows", NextField)
	gatewayShowCommand := newCommand("show <gateway>", "Show one gateway.", "choreo am gateway show <gateway>")
	cobratree.ResultFields(gatewayShowCommand, gatewayFields...)
	gatewayCommand.AddCommand(gatewayListCommand, gatewayShowCommand)
	root.AddCommand(gatewayCommand)

	providerCommand := newCommand("llm-provider", "Manage the organization's LLM providers and deploy them to gateways.",
		"choreo am llm-provider list",
		"choreo am llm-provider create <name> --template <template> --api-key-variable CHOREO_AM_LLM_API_KEY")
	providerListCommand := newCommand("list", "List the organization's LLM providers and where each is deployed.",
		"choreo am llm-provider list")
	cobratree.ResultFields(providerListCommand, "count", "rows", NextField)
	providerShowCommand := newCommand("show <provider>", "Show one LLM provider and where it is deployed.",
		"choreo am llm-provider show <provider>")
	cobratree.ResultFields(providerShowCommand, providerFields...)
	providerCreateCommand := newCommand("create <name>",
		"Create an LLM provider from a template and deploy it to a gateway.",
		"choreo am llm-provider create <name> --template anthropic --api-key-variable CHOREO_AM_LLM_API_KEY --wait")
	cobratree.ResultFields(providerCreateCommand, providerFields...)
	createFlags := &providerCreateFlags{}
	createFlags.bind(providerCreateCommand)
	markRequired(providerCreateCommand, "template", "api-key-variable")
	cobratree.WithTimeout(providerCreateCommand, waitDeadline)
	providerDeployCommand := newCommand("deploy <provider>",
		"Deploy an LLM provider to a gateway, keeping its other deployments.",
		"choreo am llm-provider deploy <provider> --gateway <gateway> --wait")
	cobratree.ResultFields(providerDeployCommand, providerFields...)
	deployFlags := &providerDeployFlags{}
	deployFlags.bind(providerDeployCommand)
	cobratree.WithTimeout(providerDeployCommand, waitDeadline)
	providerCommand.AddCommand(providerListCommand, providerShowCommand, providerCreateCommand,
		providerDeployCommand)
	root.AddCommand(providerCommand)

	proxyCommand := newCommand("mcp-proxy", "List a project's MCP proxies, the gateway's fronts for its MCP servers.",
		"choreo am mcp-proxy list --integration <integration>",
		"choreo am mcp-proxy show <proxy>")
	proxyListFlags := &mcpProxyListFlags{}
	proxyListCommand := newCommand("list",
		"List a project's MCP proxies and whether each is deployed where agents bind it.",
		"choreo am mcp-proxy list --project <project> --integration <integration>")
	cobratree.ResultFields(proxyListCommand, "project", "environment", "count", "rows", NextField)
	proxyListFlags.bind(proxyListCommand)
	proxyShowFlags := &projectFlag{}
	proxyShowCommand := newCommand("show <proxy>", "Show one MCP proxy and its deployment in each environment.",
		"choreo am mcp-proxy show <proxy>")
	cobratree.ResultFields(proxyShowCommand, mcpProxyFields...)
	proxyShowFlags.bindFor(proxyShowCommand, "the MCP proxy")
	proxyCommand.AddCommand(proxyListCommand, proxyShowCommand)
	root.AddCommand(proxyCommand)

	agentCommand := newCommand("agent", "Create, build and deploy the agents of a project.",
		"choreo am agent list",
		"choreo am agent deployment show <agent>")
	agentListFlags := &projectFlag{}
	agentListCommand := newCommand("list", "List the agents of a project.", "choreo am agent list --project <project>")
	cobratree.ResultFields(agentListCommand, "project", "count", "rows", NextField)
	agentListFlags.bind(agentListCommand)
	agentShowFlags := &projectFlag{}
	agentShowCommand := newCommand("show <agent>", "Show one agent and the source it builds from.",
		"choreo am agent show <agent>")
	cobratree.ResultFields(agentShowCommand, agentFields...)
	agentShowFlags.bind(agentShowCommand)
	agentCreateFlagsValue := &agentCreateFlags{}
	agentCreateCommand := newCommand("create <name>",
		"Create a platform-hosted agent from a GitHub repository, which starts its first build.",
		"choreo am agent create <name> --repo https://github.com/wso2/cloud-samples --branch master "+
			"--path customer-support-agent/agent --language python --language-version 3.11 --run-command \"python main.py\"")
	cobratree.ResultFields(agentCreateCommand, agentCreatedFields...)
	agentCreateFlagsValue.bind(agentCreateCommand)
	markRequired(agentCreateCommand, "repo", "branch", "path", "language")
	agentDeployFlagsValue := &agentDeployFlags{}
	agentDeployCommand := newCommand("deploy <agent>",
		"Deploy an agent's newest succeeded build where its project's pipeline starts, with its current bindings.",
		"choreo am agent deploy <agent> --wait")
	cobratree.ResultFields(agentDeployCommand, deploymentFields...)
	agentDeployFlagsValue.bind(agentDeployCommand)
	cobratree.WithTimeout(agentDeployCommand, waitDeadline)

	agentBuildCommand := newCommand("build", "Start an agent's builds and read their status and logs.",
		"choreo am agent build run <agent> --wait",
		"choreo am agent build logs <agent> <build>")
	buildRunFlagsValue := &buildRunFlags{}
	buildRunCommand := newCommand("run <agent>", "Start a build of the head of an agent's branch.",
		"choreo am agent build run <agent> --wait")
	cobratree.ResultFields(buildRunCommand, buildFields...)
	buildRunFlagsValue.bind(buildRunCommand)
	cobratree.WithTimeout(buildRunCommand, waitDeadline)
	buildListFlags := &projectFlag{}
	buildListCommand := newCommand("list <agent>", "List an agent's builds, newest first.",
		"choreo am agent build list <agent>")
	cobratree.ResultFields(buildListCommand, "agent", "count", "rows", NextField)
	buildListFlags.bind(buildListCommand)
	buildShowFlags := &projectFlag{}
	buildShowCommand := newCommand("show <agent> <build>", "Show one build's status and commit.",
		"choreo am agent build show <agent> <build>")
	cobratree.ResultFields(buildShowCommand, buildFields...)
	buildShowFlags.bind(buildShowCommand)
	buildLogsFlagsValue := &buildLogsFlags{}
	buildLogsCommand := newCommand("logs <agent> <build>", "Show one build's log, read from the observer.",
		"choreo am agent build logs <agent> <build> --tail 200")
	cobratree.ResultFields(buildLogsCommand, "build", "agent", "lines", "log", NextField)
	buildLogsFlagsValue.bind(buildLogsCommand)
	agentBuildCommand.AddCommand(buildRunCommand, buildListCommand, buildShowCommand, buildLogsCommand)

	agentDeploymentCommand := newCommand("deployment", "See where an agent runs and whether it is ready.",
		"choreo am agent deployment show <agent>")
	deploymentListFlags := &projectFlag{}
	deploymentListCommand := newCommand("list <agent>", "List an agent's deployment in every environment.",
		"choreo am agent deployment list <agent>")
	cobratree.ResultFields(deploymentListCommand, "agent", "rows", NextField)
	deploymentListFlags.bind(deploymentListCommand)
	deploymentShowFlagsValue := &deploymentShowFlags{}
	deploymentShowCommand := newCommand("show <agent>",
		"Show an agent's deployment in one environment, its state, and whether a binding awaits a deploy.",
		"choreo am agent deployment show <agent>")
	cobratree.ResultFields(deploymentShowCommand, deploymentFields...)
	deploymentShowFlagsValue.bind(deploymentShowCommand)
	// Agent Manager's deployments read has taken over 30 s on dev while a
	// deploy settles, past the shell's default deadline, which would end
	// the read as a bare rpc.timed_out instead of an answer.
	cobratree.WithTimeout(deploymentListCommand, readDeadline)
	cobratree.WithTimeout(deploymentShowCommand, readDeadline)
	agentDeploymentCommand.AddCommand(deploymentListCommand, deploymentShowCommand)

	llmGroup, llmHandlers := bindingCommands(llmBinding,
		"Manage an agent's LLM bindings, the LLM providers it calls through its gateway.",
		"choreo am agent llm create <agent> --name LLM_PROVIDER --provider <provider>")
	mcpGroup, mcpHandlers := bindingCommands(mcpBinding,
		"Manage an agent's MCP bindings, the MCP proxies it calls through its gateway.",
		"choreo am agent mcp create <agent> --name PRODUCTS_MCP --proxy <proxy-id>")

	chatFlagsValue := &chatFlags{}
	agentChatCommand := newCommand("chat <agent>",
		"Send one message to a running chat agent and show its reply, using a short-lived test API key.",
		"choreo am agent chat <agent> --message \"Is the Trailblazer jacket in stock in size M?\"",
		"choreo am agent chat <agent> --session <session> --message <text>")
	cobratree.ResultFields(agentChatCommand, chatFields...)
	chatFlagsValue.bind(agentChatCommand)
	markRequired(agentChatCommand, "message")
	// A reply is a model call and the tool calls it makes, which can pass the
	// shell's default deadline, after waits for the test key and for the
	// gateway to reach a starting agent.
	cobratree.WithTimeout(agentChatCommand, chatDeadline)
	agentLogsFlagsValue := &agentLogsFlags{}
	agentLogsCommand := newCommand("logs <agent>", "Show what an agent logs in one environment, read from the observer.",
		"choreo am agent logs <agent> --since 15m")
	cobratree.ResultFields(agentLogsCommand, "agent", "environment", "since", "lines", "log", NextField)
	agentLogsFlagsValue.bind(agentLogsCommand)

	agentCommand.AddCommand(agentListCommand, agentShowCommand, agentCreateCommand, agentDeployCommand,
		agentBuildCommand, agentDeploymentCommand, llmGroup, mcpGroup, agentChatCommand, agentLogsCommand)
	root.AddCommand(agentCommand)

	// Projects are the shell's (choreo project, ADR 0028), so this module has no
	// project group: a command that acts within one takes --project, which
	// defaults to the context's.
	tree := cobratree.New(root)
	for _, handler := range append(llmHandlers, mcpHandlers...) {
		tree = tree.Handle(handler.command, handler.handler)
	}
	return tree.
		Handle(statusCommand, status).
		Handle(gatewayListCommand, gatewayList(gatewayListCommand)).
		Handle(gatewayShowCommand, gatewayShow(gatewayShowCommand)).
		Handle(providerListCommand, llmProviderList(providerListCommand)).
		Handle(providerShowCommand, llmProviderShow(providerShowCommand)).
		Handle(providerCreateCommand, llmProviderCreate(providerCreateCommand, createFlags)).
		Handle(providerDeployCommand, llmProviderDeploy(providerDeployCommand, deployFlags)).
		Handle(proxyListCommand, mcpProxyList(proxyListCommand, proxyListFlags)).
		Handle(proxyShowCommand, mcpProxyShow(proxyShowCommand, proxyShowFlags)).
		Handle(agentListCommand, agentList(agentListCommand, agentListFlags)).
		Handle(agentShowCommand, agentShow(agentShowCommand, agentShowFlags)).
		Handle(agentCreateCommand, agentCreate(agentCreateCommand, agentCreateFlagsValue)).
		Handle(agentDeployCommand, agentDeploy(agentDeployCommand, agentDeployFlagsValue)).
		Handle(buildRunCommand, buildRun(buildRunCommand, buildRunFlagsValue)).
		Handle(buildListCommand, buildList(buildListCommand, buildListFlags)).
		Handle(buildShowCommand, buildShow(buildShowCommand, buildShowFlags)).
		Handle(buildLogsCommand, buildLogs(buildLogsCommand, buildLogsFlagsValue)).
		Handle(deploymentListCommand, deploymentList(deploymentListCommand, deploymentListFlags)).
		Handle(deploymentShowCommand, deploymentShow(deploymentShowCommand, deploymentShowFlagsValue)).
		Handle(agentChatCommand, agentChat(agentChatCommand, chatFlagsValue)).
		Handle(agentLogsCommand, agentLogs(agentLogsCommand, agentLogsFlagsValue))
}

// boundCommand is a command and the handler that answers it.
type boundCommand struct {
	command *cobra.Command
	handler module.Handler
}

// bindingCommands declares the create, list and show commands of one kind of
// agent binding, under the kind's group.
func bindingCommands(kind bindingKind, short, example string) (*cobra.Command, []boundCommand) {
	group := newCommand(kind.noun, short, example, "choreo am agent "+kind.noun+" list <agent>")
	createFlags := &bindingCreateFlags{}
	create := newCommand("create <agent>", "Create an agent's "+kind.what+", which its next deploy picks up.",
		example)
	cobratree.ResultFields(create, bindingFields(kind)...)
	createFlags.bind(create, kind)
	markRequired(create, "name", kind.target)
	listFlags := &bindingFlags{}
	list := newCommand("list <agent>", "List an agent's "+kind.what+"s and the variables each injects.",
		"choreo am agent "+kind.noun+" list <agent>")
	cobratree.ResultFields(list, "agent", "count", "rows", NextField)
	listFlags.bind(list)
	showFlags := &bindingFlags{}
	show := newCommand("show <agent> <name>", "Show one of an agent's "+kind.what+"s and the variables it injects.",
		"choreo am agent "+kind.noun+" show <agent> <name>")
	cobratree.ResultFields(show, bindingFields(kind)...)
	showFlags.bind(show)
	group.AddCommand(create, list, show)
	return group, []boundCommand{
		{create, bindingCreate(create, createFlags, kind)},
		{list, bindingList(list, listFlags, kind)},
		{show, bindingShow(show, showFlags, kind)},
	}
}

// markRequired marks flags a command cannot run without, so help marks them
// and the SDK refuses a command line that leaves one out.
func markRequired(command *cobra.Command, names ...string) {
	for _, name := range names {
		if err := command.MarkFlagRequired(name); err != nil {
			panic("am: marking an undeclared flag required: " + name)
		}
	}
}

// newCommand declares one command with its help examples, one runnable line
// each, which the shell shows on the command's help page and names in the
// recovery when a required flag is missing.
func newCommand(use, short string, examples ...string) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Example: strings.Join(examples, "\n")}
}

// organizationOf is the organization status reports: the context's when it
// names one. A Choreo Cloud context names none, and Agent Manager acts in the
// organization the token was issued for, which choreo whoami shows.
func organizationOf(request module.Request) string {
	if request.Context.OrganizationID != "" {
		return request.Context.OrganizationID
	}
	return "the signed-in one"
}

// status answers "choreo am status".
//
// Without a recorded product it answers from the context alone, so it says
// how to record one. With one, it reads a single project, the cheapest call
// that proves the API answers and this context's access is accepted.
func status(ctx context.Context, request module.Request) (result.Result, error) {
	observer := "not recorded"
	if request.Context.GatewayEndpoint != "" {
		observer = request.Context.GatewayEndpoint
	}
	report := func(endpoint, reachable, next string) result.Result {
		return result.New(StatusSchema).
			With("endpoint", "Endpoint", endpoint).
			With("organization", "Organization", organizationOf(request)).
			With("project", "Project", orDash(request.Context.Project)).
			With("observer", "Observer", observer).
			With("reachable", "Reachable", reachable).
			With(NextField, "Next", next)
	}
	if request.Context.Endpoint == "" {
		return report("-", "not checked", recordProductRecovery), nil
	}
	client, err := clientFor(ctx, request)
	if err != nil {
		return result.Result{}, err
	}
	// The answer itself is not read: that the API answered this context's
	// token for the organization is what status reports.
	if err := client.Get(ctx, orgPath(request)+"/projects?limit=1", nil); err != nil {
		return result.Result{}, callFailed(err, "list the projects", request.Context.Endpoint,
			replaceProductRecovery)
	}
	next := "Run choreo project use <project> to select the project the am commands act within."
	if request.Context.Project != "" {
		next = "Run choreo am agent list to see the agents of the " + request.Context.Project + " project."
	}
	return report(request.Context.Endpoint, "yes", next), nil
}
