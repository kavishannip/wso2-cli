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

package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// The schemas of an agent's LLM and MCP bindings, one binding and the
// listing.
const (
	LLMBindingSchema  = "am.llmBinding/v1"
	LLMBindingsSchema = "am.llmBindings/v1"
	MCPBindingSchema  = "am.mcpBinding/v1"
	MCPBindingsSchema = "am.mcpBindings/v1"
)

// bindingKind is what differs between an agent's LLM bindings and its MCP
// bindings: Agent Manager serves both through one configuration shape, under
// two paths.
type bindingKind struct {
	// noun is the command group, "llm" or "mcp".
	noun string
	// what names one binding in prose.
	what string
	// path is the collection under the agent.
	path string
	// configType is the configuration's type, as create sends it.
	configType string
	// target is the field that names what the binding points at, and the
	// flag create takes it from.
	target      string
	targetLabel string
	// sendAs is the key of an environment's mapping that names the target.
	sendAs string
	// schema and listSchema identify one binding and the listing.
	schema, listSchema string
	// check refuses a target the binding could not use in the environment,
	// before anything is created.
	check func(ctx context.Context, client agentmanager.Client, request module.Request, project, environment,
		target string) error
	// targetMissing is the refusal when Agent Manager finds no target.
	targetMissing func(target, project string) error
}

// The words for what an LLM and an MCP binding point at.
const (
	llmProviderLabel = "LLM provider"
	mcpProxyLabel    = "MCP proxy"
)

var llmBinding = bindingKind{
	noun: "llm", what: "LLM binding", path: "model-configs", configType: "llm",
	target: "provider", targetLabel: llmProviderLabel, sendAs: "providerName",
	schema: LLMBindingSchema, listSchema: LLMBindingsSchema,
	check:         providerUsableIn,
	targetMissing: func(target, _ string) error { return providerNotFound(target) },
}

var mcpBinding = bindingKind{
	noun: "mcp", what: "MCP binding", path: "mcp-configs", configType: "mcp",
	target: "proxy", targetLabel: mcpProxyLabel, sendAs: "proxyName",
	schema: MCPBindingSchema, listSchema: MCPBindingsSchema,
	check:         proxyDeployedIn,
	targetMissing: proxyNotFound,
}

// bindingFields are one binding's fields, in display order; target is the
// kind's.
func bindingFields(kind bindingKind) []string {
	return []string{"agent", "name", kind.target, "environments", "variables", "updated", NextField}
}

// bindingDetail is one binding as Agent Manager answers it. An environment's
// mapping also carries the gateway's credential for an external agent; it is
// never read, so nothing here could show it.
type bindingDetail struct {
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
	EnvMappings map[string]struct {
		Configuration *struct {
			ProviderName string `json:"providerName"`
		} `json:"configuration"`
	} `json:"envMappings"`
	EnvironmentVariables []struct {
		Key  string `json:"key"`
		Name string `json:"name"`
	} `json:"environmentVariables"`
}

// environments are the environments the binding maps, sorted.
func (b bindingDetail) environments() []string {
	names := make([]string, 0, len(b.EnvMappings))
	for name := range b.EnvMappings {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// targets are what the binding points at across its environments, each once.
func (b bindingDetail) targets() string {
	var found []string
	for _, environment := range b.environments() {
		configuration := b.EnvMappings[environment].Configuration
		if configuration != nil && configuration.ProviderName != "" &&
			!slices.Contains(found, configuration.ProviderName) {
			found = append(found, configuration.ProviderName)
		}
	}
	return orDash(strings.Join(found, ", "))
}

// variables are the names of the variables Agent Manager injects into the
// agent for the binding, which is what the agent's code reads. Values are
// never part of a binding's answer.
func (b bindingDetail) variables() string {
	names := make([]string, 0, len(b.EnvironmentVariables))
	for _, variable := range b.EnvironmentVariables {
		names = append(names, variable.Name)
	}
	return orDash(strings.Join(names, ", "))
}

func bindingsPath(request module.Request, project, agentName string, kind bindingKind) string {
	return agentPath(request, project, agentName) + "/" + kind.path
}

// bindingReport is one binding with what to run next.
func bindingReport(kind bindingKind, agentName string, b bindingDetail, next string) result.Result {
	updated := b.UpdatedAt
	if updated == "" {
		updated = b.CreatedAt
	}
	return result.New(kind.schema).
		With("agent", "Agent", agentName).
		With("name", "Name", b.Name).
		With(kind.target, upperFirst(kind.targetLabel), b.targets()).
		With("environments", "Environments", orDash(strings.Join(b.environments(), ", "))).
		With("variables", "Variables", b.variables()).
		With("updated", "Updated", orDash(updated)).
		With(NextField, "Next", next)
}

func upperFirst(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// listBindings reads every binding of the kind, then each one, since the
// listing leaves out what a binding points at and the variables it injects.
func listBindings(ctx context.Context, client agentmanager.Client, request module.Request, project,
	agentName string, kind bindingKind) ([]bindingDetail, error) {
	path := bindingsPath(request, project, agentName, kind)
	listed, err := readAll[binding](ctx, client, path, "configs")
	if err != nil {
		return nil, callFailed(err, "list the "+kind.what+"s of the agent "+agentName, request.Context.Endpoint,
			agentListRecovery(project))
	}
	found := make([]bindingDetail, 0, len(listed))
	for _, b := range listed {
		var detail bindingDetail
		if err := client.Get(ctx, path+"/"+url.PathEscape(b.UUID), &detail); err != nil {
			return nil, callFailed(err, "read the "+kind.what+" "+b.Name+" of the agent "+agentName,
				request.Context.Endpoint, agentListRecovery(project))
		}
		found = append(found, detail)
	}
	return found, nil
}

// bindingFlags are a binding command's flags.
type bindingFlags struct {
	projectFlag
}

// bindingCreateFlags are create's flags.
type bindingCreateFlags struct {
	projectFlag
	name   string
	target string
	env    string
}

func (f *bindingCreateFlags) bind(command *cobra.Command, kind bindingKind) {
	f.projectFlag.bind(command)
	flags := command.Flags()
	injected := "<NAME>_URL and <NAME>_API_KEY"
	if kind.target == "provider" {
		injected = "<NAME>_URL, <NAME>_API_KEY and <NAME>_PROVIDER"
	}
	flags.StringVar(&f.name, "name", "",
		"The binding's name. Agent Management names the variables it injects after it: "+injected+".")
	switch kind.target {
	case "provider":
		flags.StringVar(&f.target, "provider", "",
			"The LLM provider to bind; wso2 am llm-provider list shows them.")
	default:
		flags.StringVar(&f.target, "proxy", "",
			"The id of the MCP proxy to bind; wso2 am mcp-proxy list shows them.")
	}
	flags.StringVar(&f.env, "env", "",
		"The environment to bind in. Only where the project's pipeline starts, which is the default.")
}

// bindingCreate answers "wso2 am agent llm create <agent>" and "wso2 am agent
// mcp create <agent>". The binding takes effect on the agent's next deploy.
func bindingCreate(command *cobra.Command, flags *bindingCreateFlags, kind bindingKind) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent to bind",
			"wso2 am agent list", "Run wso2 am agent "+kind.noun+" create <agent> --name <NAME> --"+kind.target+
				" <"+kind.target+">.")
		if err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		environment, err := entryEnvironment(ctx, client, request, project, flags.env)
		if err != nil {
			return result.Result{}, err
		}
		if err := kind.check(ctx, client, request, project, environment, flags.target); err != nil {
			return result.Result{}, err
		}
		body := map[string]any{
			"name": flags.name,
			"type": kind.configType,
			"envMappings": map[string]any{
				environment: map[string]any{kind.sendAs: flags.target, "configuration": map[string]any{}},
			},
		}
		var created bindingDetail
		if err := client.Post(ctx, bindingsPath(request, project, agentName, kind), body, &created); err != nil {
			return result.Result{}, bindingCreateFailed(err, kind, agentName, flags.name, flags.target, project,
				request.Context.Endpoint)
		}
		if created.Name == "" {
			created.Name = flags.name
		}
		// Agent Management also patches the binding's variables into the
		// agent's release, but on dev the running agent got them only from
		// the next deploy (checked 2026-12-04).
		next := "It takes effect on the agent's next deploy. Run wso2 am agent deploy " + agentName + " --project " +
			project + " --wait."
		return bindingReport(kind, agentName, created, next), nil
	}
}

// bindingCreateFailed states a refused create. Agent Manager gives every
// refusal of one status the same code, so its message tells them apart.
func bindingCreateFailed(err error, kind bindingKind, agentName, name, target, project, endpoint string) error {
	var refusal agentmanager.Failure
	if !errors.As(err, &refusal) {
		return callFailed(err, "bind the agent "+agentName, endpoint, agentListRecovery(project))
	}
	message := strings.ToLower(refusal.Message)
	switch {
	case refusal.Status == http.StatusConflict && strings.Contains(message, "build"):
		return problem.New(problem.CategoryConflict, "am.build_in_progress",
			"Agent Management does not change the bindings of the agent "+agentName+" while it builds: "+
				refusalWords(refusal)).
			WithRecovery("Run wso2 am agent build list " + agentName + " --project " + project +
				" until its newest build has finished, then run this command again.")
	case refusal.Status == http.StatusConflict && strings.Contains(message, "already exists"):
		return problem.New(problem.CategoryConflict, "am.binding_exists",
			"the agent "+agentName+" already has an "+kind.what+" named "+name).
			WithRecovery("Run wso2 am agent " + kind.noun + " show " + agentName + " " + name + " --project " +
				project + " to see it, or pass another --name.")
	case refusal.Status == http.StatusNotFound && strings.Contains(message, "agent not found"):
		return problem.New(problem.CategoryNotFound, "am.not_found",
			"the "+project+" project has no agent named "+agentName).
			WithRecovery(agentListRecovery(project))
	case refusal.Status == http.StatusNotFound:
		return kind.targetMissing(target, project)
	case refusal.Status == http.StatusBadRequest && strings.Contains(message, "catalog"):
		return notInCatalog(target, kind.targetLabel, refusalWords(refusal))
	case refusal.Status == http.StatusBadRequest && strings.Contains(message, "not deployed"):
		return providerNotDeployed(target, refusalWords(refusal))
	}
	return callFailed(err, "create the "+kind.what+" "+name+" of the agent "+agentName, endpoint,
		agentListRecovery(project))
}

// bindingList answers "wso2 am agent llm list <agent>" and "wso2 am agent mcp
// list <agent>".
func bindingList(command *cobra.Command, flags *bindingFlags, kind bindingKind) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent whose "+kind.what+"s to list",
			"wso2 am agent list", "Run wso2 am agent "+kind.noun+" list <agent>.")
		if err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		// A listing of an agent that does not exist answers empty, so the
		// agent is read first to tell the two apart.
		if _, err := readAgent(ctx, client, request, project, agentName); err != nil {
			return result.Result{}, err
		}
		found, err := listBindings(ctx, client, request, project, agentName, kind)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(kind.listSchema).
			With("agent", "Agent", agentName).
			With("count", upperFirst(kind.what)+"s", strconv.Itoa(len(found))).
			WithColumn("name", "Name").
			WithColumn(kind.target, upperFirst(kind.targetLabel)).
			WithColumn("environments", "Environments").
			WithColumn("variables", "Variables")
		for _, b := range found {
			report = report.WithRow(b.Name, b.targets(), orDash(strings.Join(b.environments(), ", ")), b.variables())
		}
		next := "Run wso2 am agent " + kind.noun + " show " + agentName + " <name> --project " + project +
			" to see one."
		if len(found) == 0 {
			next = "The agent has no " + kind.what + "s. Run wso2 am agent " + kind.noun + " create " + agentName +
				" --project " + project + " --name <NAME> --" + kind.target + " <" + kind.target + ">."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// bindingShow answers "wso2 am agent llm show <agent> <name>" and "wso2 am
// agent mcp show <agent> <name>". Agent Manager reads a binding by its id,
// so the name is found in the listing.
func bindingShow(command *cobra.Command, flags *bindingFlags, kind bindingKind) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, name, err := exactlyTwoArguments(command.Flags().Args(),
			"name the agent and the "+kind.what+" to show",
			"Run wso2 am agent "+kind.noun+" show <agent> <name>.")
		if err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		if _, err := readAgent(ctx, client, request, project, agentName); err != nil {
			return result.Result{}, err
		}
		path := bindingsPath(request, project, agentName, kind)
		listed, err := readAll[binding](ctx, client, path, "configs")
		if err != nil {
			return result.Result{}, callFailed(err, "list the "+kind.what+"s of the agent "+agentName,
				request.Context.Endpoint, agentListRecovery(project))
		}
		index := slices.IndexFunc(listed, func(b binding) bool { return b.Name == name })
		if index < 0 {
			return result.Result{}, problem.New(problem.CategoryNotFound, "am.binding_not_found",
				"the agent "+agentName+" has no "+kind.what+" named "+name).
				WithRecovery("Run wso2 am agent " + kind.noun + " list " + agentName + " --project " + project +
					" to see its " + kind.what + "s.")
		}
		var detail bindingDetail
		if err := client.Get(ctx, path+"/"+url.PathEscape(listed[index].UUID), &detail); err != nil {
			return result.Result{}, callFailed(err, "read the "+kind.what+" "+name+" of the agent "+agentName,
				request.Context.Endpoint, agentListRecovery(project))
		}
		next := "Run wso2 am agent deployment show " + agentName + " --project " + project +
			" to see whether the running agent has it; needsDeploy says when it does not."
		return bindingReport(kind, agentName, detail, next), nil
	}
}

// providerNotFound refuses a provider the organization does not have.
func providerNotFound(name string) error {
	return problem.New(problem.CategoryNotFound, "am.provider_not_found",
		"the organization has no LLM provider named "+name).WithRecovery(providerListRecovery)
}

// providerNotDeployed refuses a provider with no gateway in the environment
// the agent runs in, where the agent's calls to it would go.
func providerNotDeployed(name, why string) error {
	return problem.New(problem.CategoryUsage, "am.provider_not_deployed",
		"the LLM provider "+name+" cannot be bound yet: "+why).
		WithRecovery("Run wso2 am llm-provider deploy " + name + " --wait, then run this command again.")
}

// notInCatalog refuses a target Agent Manager binds only once it is in the
// organization's catalog.
func notInCatalog(target, label, why string) error {
	code, lister := "am.provider_not_in_catalog", "wso2 am llm-provider list"
	if label == mcpProxyLabel {
		code, lister = "am.proxy_not_in_catalog", "wso2 am mcp-proxy list"
	}
	return problem.New(problem.CategoryUsage, code, "the "+label+" "+target+" cannot be bound: "+why).
		WithRecovery("Add it to the catalog in the Agent Management console, or run " + lister +
			" and bind another.")
}

// providerUsableIn refuses a provider an agent in the environment could not
// call: one that does not exist, is not in the catalog, or is placed on no
// gateway serving the environment. Agent Manager refuses the same, in the
// console's words.
func providerUsableIn(ctx context.Context, client agentmanager.Client, request module.Request, _, environment,
	name string) error {
	found, err := readProvider(ctx, client, request, name)
	if err != nil {
		return err
	}
	if found.InCatalog != nil && !*found.InCatalog {
		return notInCatalog(name, llmProviderLabel, "it is not in the organization's catalog")
	}
	gateways, err := listGateways(ctx, client, request)
	if err != nil {
		return err
	}
	where, err := readPlacements(ctx, client, request, found.ID, gateways)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(where, func(p placement) bool { return p.placed() && p.gateway.serves(environment) }) {
		return nil
	}
	return providerNotDeployed(name, "it is deployed to no gateway of "+environment)
}

// projectProxy is a project's MCP proxy, with its deployment in each
// environment.
type projectProxy struct {
	ID           string `json:"id"`
	Environments []struct {
		EnvironmentName        string `json:"environmentName"`
		DeploymentStatus       string `json:"deploymentStatus"`
		DeploymentStatusReason string `json:"deploymentStatusReason"`
	} `json:"environments"`
}

// proxyNotFound refuses a proxy Agent Manager does not have.
func proxyNotFound(id, project string) error {
	return problem.New(problem.CategoryNotFound, "am.proxy_not_found",
		"Agent Management has no MCP proxy with the id "+id+" for the "+project+" project").
		WithRecovery("Run wso2 am mcp-proxy list --project " + project + " to see the proxies' ids.")
}

// proxyDeployedIn refuses a project's MCP proxy that is not deployed in the
// environment. Agent Manager records such a binding anyway, and the agent
// gets variables that lead nowhere until the proxy is deployed, so the
// command waits for the proxy instead. A proxy the project does not own,
// one of the organization's, is left for Agent Manager to judge.
func proxyDeployedIn(ctx context.Context, client agentmanager.Client, request module.Request, project, environment,
	id string) error {
	var found projectProxy
	path := projectPath(request, project) + "/mcp-proxies/" + url.PathEscape(id)
	if err := client.Get(ctx, path, &found); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return nil
		}
		return callFailed(err, "read the MCP proxy "+id, request.Context.Endpoint,
			"Run wso2 am mcp-proxy list --project "+project+" to see the proxies' ids.")
	}
	recovery := "Run wso2 am mcp-proxy show " + id + " --project " + project + " until it reads Deployed in " +
		environment + ", then run this command again."
	for _, e := range found.Environments {
		if !strings.EqualFold(e.EnvironmentName, environment) {
			continue
		}
		if strings.EqualFold(e.DeploymentStatus, "Deployed") {
			return nil
		}
		why := "it is " + orDash(e.DeploymentStatus) + " in " + environment
		if e.DeploymentStatusReason != "" {
			why += " (" + e.DeploymentStatusReason + ")"
		}
		return problem.New(problem.CategoryUsage, "am.proxy_not_deployed",
			"the MCP proxy "+id+" cannot be bound yet: "+why).WithRecovery(recovery)
	}
	return problem.New(problem.CategoryUsage, "am.proxy_not_deployed",
		"the MCP proxy "+id+" cannot be bound yet: it has no deployment in "+environment).WithRecovery(recovery)
}
