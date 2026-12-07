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
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// GatewaysSchema and GatewaySchema identify the gateway listing and one
// gateway.
const (
	GatewaysSchema = "am.gateways/v1"
	GatewaySchema  = "am.gateway/v1"
)

// gatewayFields are one gateway's fields, in display order.
var gatewayFields = []string{"name", "id", "type", "environments", "status", NextField}

// gatewayListRecovery names the command that lists the gateway names.
const gatewayListRecovery = "Run choreo am gateway list to see the organization's gateways."

// gateway is one gateway as Agent Manager answers it.
type gateway struct {
	UUID         string `json:"uuid"`
	Name         string `json:"name"`
	Type         string `json:"gatewayType"`
	Status       string `json:"status"`
	Environments []struct {
		Name string `json:"name"`
	} `json:"environments"`
}

// egress reports whether the gateway may host an LLM provider: an EGRESS or
// BOTH gateway does, an INGRESS one only takes agent traffic in.
func (g gateway) egress() bool { return g.Type == "EGRESS" || g.Type == "BOTH" }

// environmentNames are the environments the gateway serves, in the API's
// order.
func (g gateway) environmentNames() []string {
	names := make([]string, 0, len(g.Environments))
	for _, environment := range g.Environments {
		names = append(names, environment.Name)
	}
	return names
}

// serves reports whether the gateway serves environment.
func (g gateway) serves(environment string) bool {
	return slices.Contains(g.environmentNames(), environment)
}

// listGateways reads every gateway of the organization.
func listGateways(ctx context.Context, client agentmanager.Client, request module.Request) ([]gateway, error) {
	gateways, err := readAll[gateway](ctx, client, orgPath(request)+"/gateways", "gateways")
	if err != nil {
		return nil, callFailed(err, "list the gateways", request.Context.Endpoint, gatewayListRecovery)
	}
	return gateways, nil
}

func gatewayReport(g gateway, next string) result.Result {
	return result.New(GatewaySchema).
		With("name", "Name", g.Name).
		With("id", "ID", g.UUID).
		With("type", "Type", orDash(g.Type)).
		With("environments", "Environments", orDash(strings.Join(g.environmentNames(), ", "))).
		With("status", "Status", orDash(g.Status)).
		With(NextField, "Next", next)
}

// gatewayList answers "choreo am gateway list".
func gatewayList(command *cobra.Command) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := noArguments(command.Flags().Args(), "Run choreo am gateway list."); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		gateways, err := listGateways(ctx, client, request)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(GatewaysSchema).
			With("count", "Gateways", strconv.Itoa(len(gateways))).
			WithColumn("name", "Name").
			WithColumn("type", "Type").
			WithColumn("environments", "Environments").
			WithColumn("status", "Status").
			WithColumn("id", "ID")
		for _, g := range gateways {
			report = report.WithRow(g.Name, orDash(g.Type), orDash(strings.Join(g.environmentNames(), ", ")),
				orDash(g.Status), g.UUID)
		}
		next := "Run choreo am gateway show <gateway> to see one gateway."
		if len(gateways) == 0 {
			next = "This organization has no gateways. An administrator registers them in the AI & Agent Management " +
				"console."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// gatewayShow answers "choreo am gateway show <gateway>". Agent Manager looks a
// gateway up by its name as well as its id, so one call answers.
func gatewayShow(command *cobra.Command) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the gateway to show", "choreo am gateway list",
			"Run choreo am gateway show <gateway>.")
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		var found gateway
		if err := client.Get(ctx, orgPath(request)+"/gateways/"+url.PathEscape(name), &found); err != nil {
			return result.Result{}, callFailed(err, "show the gateway "+name, request.Context.Endpoint,
				gatewayListRecovery)
		}
		next := "Run choreo am llm-provider create <name> --template <template> --api-key-variable <CHOREO_AM_*> " +
			"--gateway " + found.Name + " to place an LLM provider on it."
		if !found.egress() {
			next = "This gateway takes agent traffic in and hosts no LLM provider. Run choreo am gateway list to " +
				"find an EGRESS or BOTH one."
		}
		return gatewayReport(found, next), nil
	}
}

// pickGateways resolves the gateway an LLM provider is placed on: the one
// --gateway names, which must be egress-capable, or else the one
// egress-capable gateway of the lowest environment.
func pickGateways(ctx context.Context, client agentmanager.Client, request module.Request, named string,
	gateways []gateway) ([]gateway, error) {
	if named != "" {
		index := slices.IndexFunc(gateways, func(g gateway) bool { return g.Name == named || g.UUID == named })
		if index < 0 {
			return nil, problem.New(problem.CategoryNotFound, "am.not_found",
				"the organization has no gateway named "+named).WithRecovery(gatewayListRecovery)
		}
		found := gateways[index]
		if !found.egress() {
			return nil, problem.New(problem.CategoryUsage, "am.gateway_not_egress",
				"the gateway "+found.Name+" is "+found.Type+", which hosts no LLM provider").
				WithRecovery("Run choreo am gateway list and name an EGRESS or BOTH gateway with --gateway.")
		}
		return []gateway{found}, nil
	}

	lowest, err := lowestEnvironments(ctx, client, request)
	if err != nil {
		return nil, err
	}
	var candidates []gateway
	for _, g := range gateways {
		if g.egress() && (len(lowest) == 0 || slices.ContainsFunc(lowest, g.serves)) {
			candidates = append(candidates, g)
		}
	}
	where := "the organization"
	if len(lowest) > 0 {
		where = "the " + strings.Join(lowest, " or ") + " environment"
	}
	switch len(candidates) {
	case 0:
		return nil, problem.New(problem.CategoryUsage, "am.no_gateway",
			where+" has no EGRESS or BOTH gateway to place an LLM provider on").
			WithRecovery("Run choreo am gateway list, then name a gateway with --gateway <gateway>. If none is " +
				"EGRESS or BOTH, an administrator registers one in the AI & Agent Management console.")
	case 1:
		return candidates, nil
	default:
		names := make([]string, 0, len(candidates))
		for _, g := range candidates {
			names = append(names, g.Name)
		}
		return nil, problem.New(problem.CategoryUsage, "am.gateway_ambiguous",
			where+" has more than one gateway that can host an LLM provider: "+strings.Join(names, ", ")).
			WithRecovery("Name one with --gateway <gateway>, such as --gateway " + names[0] + ".")
	}
}

// pipeline is a deployment pipeline: its promotion paths, each from one
// environment to the next.
type pipeline struct {
	PromotionPaths []struct {
		Source  string `json:"sourceEnvironmentRef"`
		Targets []struct {
			Name string `json:"name"`
		} `json:"targetEnvironmentRefs"`
	} `json:"promotionPaths"`
}

// lowest are the environments the pipeline starts in: each a promotion
// source that is no promotion's target.
func (p pipeline) lowest() []string {
	targets := map[string]bool{}
	for _, path := range p.PromotionPaths {
		for _, target := range path.Targets {
			targets[target.Name] = true
		}
	}
	var lowest []string
	for _, path := range p.PromotionPaths {
		if !targets[path.Source] && !slices.Contains(lowest, path.Source) {
			lowest = append(lowest, path.Source)
		}
	}
	return lowest
}

// lowestEnvironments are where a new placement goes by default: the start of
// the context project's pipeline, or, with no project selected, the start of
// every pipeline the organization has. None, when no pipeline promotes
// anywhere, leaves every environment open.
func lowestEnvironments(ctx context.Context, client agentmanager.Client, request module.Request) ([]string,
	error) {
	if project := request.Context.Project; project != "" {
		return projectLowest(ctx, client, request, project)
	}
	pipelines, err := readAll[pipeline](ctx, client, orgPath(request)+"/deployment-pipelines", "deploymentPipelines")
	if err != nil {
		return nil, callFailed(err, "list the deployment pipelines", request.Context.Endpoint,
			"Name a gateway with --gateway <gateway>; choreo am gateway list shows them.")
	}
	var lowest []string
	for _, p := range pipelines {
		for _, environment := range p.lowest() {
			if !slices.Contains(lowest, environment) {
				lowest = append(lowest, environment)
			}
		}
	}
	return lowest, nil
}

// projectLowest are the environments the project's pipeline starts in.
func projectLowest(ctx context.Context, client agentmanager.Client, request module.Request, project string) (
	[]string, error) {
	var found pipeline
	if err := client.Get(ctx, projectPath(request, project)+"/deployment-pipeline", &found); err != nil {
		return nil, callFailed(err, "read the deployment pipeline of the "+project+" project",
			request.Context.Endpoint, projectListRecovery)
	}
	return found.lowest(), nil
}
