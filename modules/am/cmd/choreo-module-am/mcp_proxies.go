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
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// MCPProxiesSchema and MCPProxySchema identify the MCP proxy listing and one
// MCP proxy.
const (
	MCPProxiesSchema = "am.mcpProxies/v1"
	MCPProxySchema   = "am.mcpProxy/v1"
)

// mcpProxyFields are one MCP proxy's fields, in display order.
var mcpProxyFields = []string{"id", "name", "project", "integration", "environment", "status", "environments",
	NextField}

// The deployment states of a project MCP proxy in an environment, as Agent
// Manager names them.
const (
	proxyDeployed = "Deployed"
	proxyFailed   = "Failed"
)

// proxyListRecovery names the command that lists a project's MCP proxy ids.
func proxyListRecovery(project string) string {
	return "Run choreo am mcp-proxy list --project " + project + " to see the proxies' ids."
}

// proxyEnvironment is a project MCP proxy's deployment in one environment.
type proxyEnvironment struct {
	EnvironmentName        string `json:"environmentName"`
	DeploymentStatus       string `json:"deploymentStatus"`
	DeploymentStatusReason string `json:"deploymentStatusReason"`
	PublicURL              string `json:"publicUrl"`
}

func (e proxyEnvironment) String() string {
	text := e.EnvironmentName + " " + orDash(e.DeploymentStatus)
	if e.DeploymentStatusReason != "" {
		text += " (" + e.DeploymentStatusReason + ")"
	}
	if e.PublicURL != "" {
		text += " " + e.PublicURL
	}
	return text
}

// projectProxy is a project's MCP proxy, with its deployment in each
// environment. An integration's proxy names the integration as its source
// component.
type projectProxy struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Source *struct {
		ComponentName string `json:"componentName"`
	} `json:"source"`
	Environments []proxyEnvironment `json:"environments"`
}

// integration is the integration the proxy fronts, or a dash for a proxy
// with no source component.
func (p projectProxy) integration() string {
	if p.Source == nil {
		return "-"
	}
	return orDash(p.Source.ComponentName)
}

// in is the proxy's deployment in environment, and whether it has one.
func (p projectProxy) in(environment string) (proxyEnvironment, bool) {
	for _, e := range p.Environments {
		if strings.EqualFold(e.EnvironmentName, environment) {
			return e, true
		}
	}
	return proxyEnvironment{}, false
}

// status is the proxy's deployment state in environment, or a dash when it
// has none there.
func (p projectProxy) status(environment string) string {
	found, ok := p.in(environment)
	if !ok {
		return "-"
	}
	return orDash(found.DeploymentStatus)
}

func (p projectProxy) environmentsText() string {
	parts := make([]string, 0, len(p.Environments))
	for _, e := range p.Environments {
		parts = append(parts, e.String())
	}
	return orDash(strings.Join(parts, "; "))
}

// proxyNext is what to run once the proxy's state in environment is read:
// the same read while it deploys, the binding once it is deployed. again is
// the read to repeat.
func proxyNext(p projectProxy, project, environment, again string) string {
	found, ok := p.in(environment)
	switch {
	case environment == "":
		return "The " + project + " project's pipeline names no environment, so no agent can bind the proxy. " +
			"Ask an administrator to give the project a deployment pipeline in the AI & Agent Management console."
	case !ok:
		return "The proxy has no deployment in " + environment + " yet. Deploy the integration " + p.integration() +
			" there, then run " + again + " until it reads " + proxyDeployed + "."
	case strings.EqualFold(found.DeploymentStatus, proxyDeployed):
		return "Run choreo am agent mcp create <agent> --name <NAME> --proxy " + p.ID + " --project " + project +
			" to bind it to an agent."
	case strings.EqualFold(found.DeploymentStatus, proxyFailed):
		return "Nothing to run: AI & Agent Management could not deploy the proxy in " + environment +
			", for the reason in environments. Deploying the integration " + p.integration() + " again retries it."
	default:
		return "The proxy is " + orDash(found.DeploymentStatus) + " in " + environment + ". Run " + again +
			" again until it reads " + proxyDeployed + "."
	}
}

// proxyEnvironmentFor is the environment a proxy's readiness is judged in:
// where the project's pipeline starts, which is where agent mcp create binds
// it. Empty when the pipeline names none.
func proxyEnvironmentFor(ctx context.Context, client agentmanager.Client, request module.Request,
	project string) (string, error) {
	lowest, err := projectLowest(ctx, client, request, project)
	if err != nil || len(lowest) == 0 {
		return "", err
	}
	return lowest[0], nil
}

// mcpProxyListFlags are mcp-proxy list's flags.
type mcpProxyListFlags struct {
	projectFlag
	integration string
}

func (f *mcpProxyListFlags) bind(command *cobra.Command) {
	f.bindFor(command, "the MCP proxies are")
	command.Flags().StringVar(&f.integration, "integration", "",
		"Only the MCP proxy of this integration, by its name in choreo intg integration list.")
}

// mcpProxyList answers "choreo am mcp-proxy list".
func mcpProxyList(command *cobra.Command, flags *mcpProxyListFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := noArguments(command.Flags().Args(), "Run choreo am mcp-proxy list."); err != nil {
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
		path := projectPath(request, project) + "/mcp-proxies"
		again := "choreo am mcp-proxy list --project " + project
		if flags.integration != "" {
			path += "?component=" + url.QueryEscape(flags.integration)
			again += " --integration " + flags.integration
		}
		proxies, err := readAll[projectProxy](ctx, client, path, "list")
		if err != nil {
			return result.Result{}, callFailed(err, "list the MCP proxies of the "+project+" project",
				request.Context.Endpoint, projectListRecovery)
		}
		environment := ""
		if len(proxies) > 0 {
			if environment, err = proxyEnvironmentFor(ctx, client, request, project); err != nil {
				return result.Result{}, err
			}
		}

		report := result.New(MCPProxiesSchema).
			With("project", "Project", project).
			With("environment", "Environment", orDash(environment)).
			With("count", "MCP proxies", strconv.Itoa(len(proxies))).
			WithColumn("id", "ID").
			WithColumn("integration", "Integration").
			WithColumn("status", "Status").
			WithColumn("environments", "Environments")
		for _, p := range proxies {
			report = report.WithRow(p.ID, p.integration(), p.status(environment), p.environmentsText())
		}
		var next string
		switch {
		case len(proxies) == 0 && flags.integration != "":
			next = "The integration " + flags.integration + " has no MCP proxy in the " + project + " project yet. " +
				"AI & Agent Management adds one when an MCP server integration is deployed, so run " + again +
				" again after its deploy; an integration that is not an MCP server never gets one."
		case len(proxies) == 0:
			next = "The " + project + " project has no MCP proxies. Deploy an MCP server integration with " +
				"choreo intg integration deploy <integration> --project " + project + ", then run " +
				again + " again."
		case len(proxies) == 1:
			next = proxyNext(proxies[0], project, environment, again)
		default:
			next = "Run choreo am mcp-proxy show " + proxies[0].ID + " --project " + project + " to see one proxy."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// mcpProxyShow answers "choreo am mcp-proxy show <proxy>".
func mcpProxyShow(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		id, err := exactlyOneArgument(command.Flags().Args(), "name the MCP proxy to show by its id",
			"choreo am mcp-proxy list", "Run choreo am mcp-proxy show <proxy>.")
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
		var found projectProxy
		if err := client.Get(ctx, projectPath(request, project)+"/mcp-proxies/"+url.PathEscape(id),
			&found); err != nil {
			return result.Result{}, callFailed(err, "show the MCP proxy "+id+" in the "+project+" project",
				request.Context.Endpoint, proxyListRecovery(project))
		}
		environment, err := proxyEnvironmentFor(ctx, client, request, project)
		if err != nil {
			return result.Result{}, err
		}
		again := "choreo am mcp-proxy show " + found.ID + " --project " + project
		return result.New(MCPProxySchema).
			With("id", "ID", found.ID).
			With("name", "Name", orDash(found.Name)).
			With("project", "Project", project).
			With("integration", "Integration", found.integration()).
			With("environment", "Environment", orDash(environment)).
			With("status", "Status", found.status(environment)).
			With("environments", "Environments", found.environmentsText()).
			With(NextField, "Next", proxyNext(found, project, environment, again)), nil
	}
}
