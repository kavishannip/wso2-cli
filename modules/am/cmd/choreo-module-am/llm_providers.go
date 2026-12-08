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
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// ProvidersSchema and ProviderSchema identify the LLM provider listing and
// one LLM provider, as show, create and deploy report it.
const (
	ProvidersSchema = "am.llmProviders/v1"
	ProviderSchema  = "am.llmProvider/v1"
)

// providerFields are one provider's fields, in display order.
var providerFields = []string{"name", "template", "status", "inCatalog", "environments", "upstream", NextField}

// providerListRecovery names the command that lists the provider names.
const providerListRecovery = "Run choreo am llm-provider list to see the organization's LLM providers."

// apiKeyVariablePrefix is what the variable holding a provider's key must
// start with. The shell hands a module only its own namespace's variables, so
// any other name would read as unset whatever the user exported.
const apiKeyVariablePrefix = "CHOREO_AM_"

// providerVersion is the version every provider this module creates carries,
// as the console and amctl give it.
const providerVersion = "v1.0"

// builtInTemplates are the provider templates every organization has. The
// list is only named in a refusal: Agent Manager judges the template itself.
const builtInTemplates = "anthropic, awsbedrock, azure-openai, azureai-foundry, gemini, mistralai, openai"

// provider is one LLM provider as Agent Manager answers it. The upstream's
// credential is never read: the API returns it masked, and nothing here
// would show it if it did not.
type provider struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Template  string `json:"template"`
	Status    string `json:"status"`
	InCatalog *bool  `json:"inCatalog"`
	Upstream  struct {
		Main struct {
			URL string `json:"url"`
		} `json:"main"`
	} `json:"upstream"`
}

// providerDeployment is one deployment of a provider to a gateway.
type providerDeployment struct {
	ID        string `json:"deploymentId"`
	GatewayID string `json:"gatewayId"`
	Status    string `json:"status"`
	Reason    string `json:"statusReason"`
	CreatedAt string `json:"createdAt"`
}

// placement is where a provider is deployed: the gateway, the environments
// it serves, and the status of the gateway's current deployment.
type placement struct {
	gateway gateway
	status  string
	reason  string
}

func (p placement) String() string {
	environments := strings.Join(p.gateway.environmentNames(), ", ")
	text := orDash(environments) + ": " + p.gateway.Name + " " + p.status
	if p.reason != "" {
		text += " (" + p.reason + ")"
	}
	return text
}

// placed reports whether the placement holds or is heading to a running
// deployment, rather than one taken down.
func (p placement) placed() bool { return p.status != "UNDEPLOYED" && p.status != "UNDEPLOYING" }

// placements are the gateways' current deployments of a provider, one per
// gateway, ordered by gateway name. A gateway keeps its earlier deployments
// as ARCHIVED; the newest other one is the current one.
func placements(deployments []providerDeployment, gateways []gateway) []placement {
	newest := map[string]providerDeployment{}
	for _, d := range deployments {
		if d.Status == "ARCHIVED" {
			continue
		}
		if current, found := newest[d.GatewayID]; !found || later(d.CreatedAt, current.CreatedAt) {
			newest[d.GatewayID] = d
		}
	}
	var found []placement
	for gatewayID, d := range newest {
		g := gateway{UUID: gatewayID, Name: gatewayID}
		if index := slices.IndexFunc(gateways, func(g gateway) bool { return g.UUID == gatewayID }); index >= 0 {
			g = gateways[index]
		}
		found = append(found, placement{gateway: g, status: d.Status, reason: d.Reason})
	}
	slices.SortFunc(found, func(a, b placement) int { return strings.Compare(a.gateway.Name, b.gateway.Name) })
	return found
}

// later reports whether timestamp a is after b. One that does not parse is
// never later, so a well-formed one wins.
func later(a, b string) bool {
	at, errA := time.Parse(time.RFC3339Nano, a)
	bt, errB := time.Parse(time.RFC3339Nano, b)
	return errA == nil && (errB != nil || at.After(bt))
}

func environmentsText(found []placement) string {
	parts := make([]string, 0, len(found))
	for _, p := range found {
		parts = append(parts, p.String())
	}
	return orDash(strings.Join(parts, "; "))
}

// readPlacements reads a provider's deployments and resolves their gateways.
func readPlacements(ctx context.Context, client agentmanager.Client, request module.Request, providerID string,
	gateways []gateway) ([]placement, error) {
	var deployments []providerDeployment
	if err := client.Get(ctx, providerPath(request, providerID)+"/deployments", &deployments); err != nil {
		return nil, callFailed(err, "read the deployments of the LLM provider "+providerID,
			request.Context.Endpoint, providerListRecovery)
	}
	return placements(deployments, gateways), nil
}

func providerPath(request module.Request, providerID string) string {
	return orgPath(request) + "/llm-providers/" + url.PathEscape(providerID)
}

// readProvider reads one provider, refusing a missing one as
// am.provider_not_found.
func readProvider(ctx context.Context, client agentmanager.Client, request module.Request, name string) (provider,
	error) {
	var found provider
	if err := client.Get(ctx, providerPath(request, name), &found); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return provider{}, problem.New(problem.CategoryNotFound, "am.provider_not_found",
				"the organization has no LLM provider named "+name).WithRecovery(providerListRecovery)
		}
		return provider{}, callFailed(err, "show the LLM provider "+name, request.Context.Endpoint,
			providerListRecovery)
	}
	return found, nil
}

// providerReport is one provider with its placements and what to run next.
func providerReport(p provider, found []placement, lowest []string) result.Result {
	inCatalog := "-"
	if p.InCatalog != nil {
		inCatalog = strconv.FormatBool(*p.InCatalog)
	}
	return result.New(ProviderSchema).
		With("name", "Name", p.ID).
		With("template", "Template", orDash(p.Template)).
		With("status", "Status", orDash(p.Status)).
		With("inCatalog", "In catalog", inCatalog).
		With("environments", "Environments", environmentsText(found)).
		With("upstream", "Upstream", orDash(p.Upstream.Main.URL)).
		With(NextField, "Next", providerNext(p.ID, found, lowest))
}

// providerNext is what to run after reading a provider, judged on its
// placements in the lowest environments, or on all of them when the
// pipelines name none.
func providerNext(name string, found []placement, lowest []string) string {
	where := "a gateway"
	if len(lowest) > 0 {
		where = "a gateway of " + strings.Join(lowest, " or ")
	}
	var relevant []placement
	for _, p := range found {
		if p.placed() && (len(lowest) == 0 || slices.ContainsFunc(lowest, p.gateway.serves)) {
			relevant = append(relevant, p)
		}
	}
	if len(relevant) == 0 {
		return "Run choreo am llm-provider deploy " + name + " to place it on " + where + "."
	}
	if slices.ContainsFunc(relevant, func(p placement) bool { return p.status == "DEPLOYING" }) {
		return "Run choreo am llm-provider show " + name + " until it reads DEPLOYED on " + where + "."
	}
	if index := slices.IndexFunc(relevant, func(p placement) bool { return p.status == "FAILED" }); index >= 0 {
		return "Run choreo am llm-provider deploy " + name + " --gateway " + relevant[index].gateway.Name +
			" to deploy it again."
	}
	return name + " is deployed on " + where + " and can be bound to an agent as its LLM provider."
}

// llmProviderList answers "choreo am llm-provider list".
func llmProviderList(command *cobra.Command) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := noArguments(command.Flags().Args(), "Run choreo am llm-provider list."); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		providers, err := readAll[provider](ctx, client, orgPath(request)+"/llm-providers", "providers")
		if err != nil {
			return result.Result{}, callFailed(err, "list the LLM providers", request.Context.Endpoint,
				providerListRecovery)
		}
		var gateways []gateway
		if len(providers) > 0 {
			if gateways, err = listGateways(ctx, client, request); err != nil {
				return result.Result{}, err
			}
		}
		report := result.New(ProvidersSchema).
			With("count", "LLM providers", strconv.Itoa(len(providers))).
			WithColumn("name", "Name").
			WithColumn("template", "Template").
			WithColumn("status", "Status").
			WithColumn("environments", "Environments")
		for _, p := range providers {
			found, err := readPlacements(ctx, client, request, p.ID, gateways)
			if err != nil {
				return result.Result{}, err
			}
			report = report.WithRow(p.ID, orDash(p.Template), orDash(p.Status), environmentsText(found))
		}
		next := "Run choreo am llm-provider show <provider> to see one provider and where it is deployed."
		if len(providers) == 0 {
			next = "This organization has no LLM providers. Export the provider's key as CHOREO_AM_LLM_API_KEY, " +
				"then run choreo am llm-provider create <name> --template <template> --api-key-variable " +
				"CHOREO_AM_LLM_API_KEY."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// llmProviderShow answers "choreo am llm-provider show <provider>".
func llmProviderShow(command *cobra.Command) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the LLM provider to show",
			"choreo am llm-provider list", "Run choreo am llm-provider show <provider>.")
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		found, err := readProvider(ctx, client, request, name)
		if err != nil {
			return result.Result{}, err
		}
		gateways, err := listGateways(ctx, client, request)
		if err != nil {
			return result.Result{}, err
		}
		where, err := readPlacements(ctx, client, request, found.ID, gateways)
		if err != nil {
			return result.Result{}, err
		}
		lowest, err := lowestEnvironments(ctx, client, request)
		if err != nil {
			return result.Result{}, err
		}
		return providerReport(found, where, lowest), nil
	}
}

// providerCreateFlags are llm-provider create's flags.
type providerCreateFlags struct {
	template       string
	apiKeyVariable string
	gateway        string
	upstreamURL    string
	description    string
	waitFlags
}

func (f *providerCreateFlags) bind(command *cobra.Command) {
	flags := command.Flags()
	flags.StringVar(&f.template, "template", "",
		"The provider template, such as anthropic or openai. It sets the upstream URL and how the key is sent.")
	flags.StringVar(&f.apiKeyVariable, "api-key-variable", "",
		"The environment variable holding the provider's API key. Its name starts with CHOREO_AM_.")
	bindGatewayFlag(command, &f.gateway)
	flags.StringVar(&f.upstreamURL, "upstream-url", "", "The provider's API URL. Defaults to the template's.")
	flags.StringVar(&f.description, "description", "", "A description of the provider.")
	f.waitFlags.bind(command, "the provider is deployed")
}

// apiKeyFrom reads the provider's key from the variable --api-key-variable
// names. Neither refusal carries the value.
func apiKeyFrom(variable string) (string, error) {
	if !strings.HasPrefix(variable, apiKeyVariablePrefix) || variable == apiKeyVariablePrefix {
		return "", problem.New(problem.CategoryUsage, "am.api_key_variable_namespace",
			"--api-key-variable names "+variable+", and this module can only read variables whose names start "+
				"with "+apiKeyVariablePrefix).
			WithRecovery("Export the key as CHOREO_AM_LLM_API_KEY and pass --api-key-variable CHOREO_AM_LLM_API_KEY.")
	}
	key, _ := os.LookupEnv(variable)
	if strings.TrimSpace(key) == "" {
		return "", problem.New(problem.CategoryUsage, "am.api_key_variable_unset",
			"the variable "+variable+" is not set in this shell, so there is no API key to give the provider").
			WithRecovery("Export it in this terminal, export " + variable + "=<your API key> (on Windows, " +
				"$env:" + variable + " = \"<your API key>\"), then run this command again.")
	}
	return strings.TrimSpace(key), nil
}

// createRequest is the body of POST /orgs/{org}/llm-providers, as the console
// sends it: the template supplies the upstream URL, the auth header and the
// key's prefix, the provider asks its callers for an API key in a header, and
// every route is open to them. The gateway serves it under /<name>.
func createRequest(name string, flags *providerCreateFlags, key string, gateways []gateway) map[string]any {
	main := map[string]any{"auth": map[string]any{"type": "api-key", "value": key}}
	if flags.upstreamURL != "" {
		main["url"] = flags.upstreamURL
	}
	ids := make([]string, 0, len(gateways))
	for _, g := range gateways {
		ids = append(ids, g.UUID)
	}
	body := map[string]any{
		"id":            name,
		"name":          name,
		"version":       providerVersion,
		"context":       "/" + name,
		"template":      flags.template,
		"upstream":      map[string]any{"main": main},
		"security":      map[string]any{"enabled": true, "apiKey": map[string]any{"enabled": true, "in": "header"}},
		"accessControl": map[string]any{"mode": "allow_all", "exceptions": []any{}},
		"gateways":      ids,
	}
	if flags.description != "" {
		body["description"] = flags.description
	}
	return body
}

// llmProviderCreate answers "choreo am llm-provider create <name>".
func llmProviderCreate(command *cobra.Command, flags *providerCreateFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the LLM provider to create",
			"choreo am llm-provider list", "Run choreo am llm-provider create <name> --template <template> "+
				"--api-key-variable <variable>.")
		if err != nil {
			return result.Result{}, err
		}
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		key, err := apiKeyFrom(flags.apiKeyVariable)
		if err != nil {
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
		picked, err := pickGateways(ctx, client, request, flags.gateway, gateways)
		if err != nil {
			return result.Result{}, err
		}
		var created provider
		if err := client.Post(ctx, orgPath(request)+"/llm-providers", createRequest(name, flags, key, picked),
			&created); err != nil {
			return result.Result{}, createFailed(err, name, flags.template, request.Context.Endpoint)
		}
		if created.ID == "" {
			created.ID = name
		}
		return reportPlacements(ctx, client, request, created, picked, gateways, nil, flags.waitFlags)
	}
}

// createFailed states a refused create, telling a taken name and an unknown
// template from the rest.
func createFailed(err error, name, template, endpoint string) error {
	var refusal agentmanager.Failure
	if errors.As(err, &refusal) {
		switch {
		case refusal.Status == http.StatusConflict:
			return problem.New(problem.CategoryConflict, "am.provider_exists",
				"the organization already has an LLM provider named "+name+": "+refusalWords(refusal)).
				WithRecovery("Run choreo am llm-provider show " + name + " to use it, or pick another name.")
		case refusal.Status == http.StatusBadRequest && strings.Contains(strings.ToLower(refusal.Message), "template"):
			return problem.New(problem.CategoryUsage, "am.template_unknown",
				"AI & Agent Management has no LLM provider template named "+template+": "+refusalWords(refusal)).
				WithRecovery("Give --template one of " + builtInTemplates + ", or a template the organization " +
					"added in the AI & Agent Management console.")
		}
	}
	return callFailed(err, "create the LLM provider "+name, endpoint, providerListRecovery)
}

// providerDeployFlags are llm-provider deploy's flags.
type providerDeployFlags struct {
	gateway string
	waitFlags
}

func (f *providerDeployFlags) bind(command *cobra.Command) {
	bindGatewayFlag(command, &f.gateway)
	f.waitFlags.bind(command, "the provider is deployed")
}

// bindGatewayFlag declares --gateway, which names the one gateway a command
// places a provider on. It takes one value, as the shell's own --gateway
// does; a second gateway is a second deploy.
func bindGatewayFlag(command *cobra.Command, into *string) {
	command.Flags().StringVar(into, "gateway", "",
		"The gateway to deploy the provider to; choreo am gateway list shows the names. Defaults to the one "+
			"EGRESS or BOTH gateway of the lowest environment.")
}

// llmProviderDeploy answers "choreo am llm-provider deploy <provider>". It adds
// a deployment on each gateway and takes none away.
func llmProviderDeploy(command *cobra.Command, flags *providerDeployFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the LLM provider to deploy",
			"choreo am llm-provider list", "Run choreo am llm-provider deploy <provider>.")
		if err != nil {
			return result.Result{}, err
		}
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		found, err := readProvider(ctx, client, request, name)
		if err != nil {
			return result.Result{}, err
		}
		gateways, err := listGateways(ctx, client, request)
		if err != nil {
			return result.Result{}, err
		}
		picked, err := pickGateways(ctx, client, request, flags.gateway, gateways)
		if err != nil {
			return result.Result{}, err
		}
		started := map[string]string{}
		for _, g := range picked {
			var deployment providerDeployment
			if err := client.Post(ctx, providerPath(request, found.ID)+"/deployments",
				map[string]string{"gatewayId": g.UUID}, &deployment); err != nil {
				return result.Result{}, callFailed(err, "deploy the LLM provider "+found.ID+" to the gateway "+g.Name,
					request.Context.Endpoint, providerListRecovery)
			}
			started[g.UUID] = deployment.ID
		}
		return reportPlacements(ctx, client, request, found, picked, gateways, started, flags.waitFlags)
	}
}

// reportPlacements reads where a provider now stands and reports it. With
// --wait it first polls until every picked gateway's deployment is DEPLOYED,
// failing as am.provider_deploy_failed on the first FAILED one. started maps
// a gateway to the deployment this command began on it, so an earlier one is
// not taken for it; a gateway it does not name accepts the current one.
func reportPlacements(ctx context.Context, client agentmanager.Client, request module.Request, p provider,
	picked, gateways []gateway, started map[string]string, wait waitFlags) (result.Result, error) {
	lowest, err := lowestEnvironments(ctx, client, request)
	if err != nil {
		return result.Result{}, err
	}
	var current []providerDeployment
	read := func() ([]placement, error) {
		if err := client.Get(ctx, providerPath(request, p.ID)+"/deployments", &current); err != nil {
			return nil, callFailed(err, "read the deployments of the LLM provider "+p.ID, request.Context.Endpoint,
				providerListRecovery)
		}
		return placements(current, gateways), nil
	}
	if !wait.wait {
		found, err := read()
		if err != nil {
			return result.Result{}, err
		}
		return providerReport(p, found, lowest), nil
	}
	var found []placement
	err = poll(ctx, wait.timeout, func() (bool, error) {
		if found, err = read(); err != nil {
			return false, err
		}
		for _, g := range picked {
			d, ok := deploymentOn(current, g.UUID, started[g.UUID])
			switch {
			case ok && d.Status == "FAILED":
				return false, problem.New(problem.CategoryProductService, "am.provider_deploy_failed",
					"the LLM provider "+p.ID+" failed to deploy on the gateway "+g.Name+": "+orDash(d.Reason)).
					WithRecovery("Run choreo am llm-provider deploy " + p.ID + " --gateway " + g.Name +
						" to try again. If it fails the same way, report the reason to the AI & Agent Management team.")
			case !ok || d.Status != "DEPLOYED":
				return false, nil
			}
		}
		return true, nil
	})
	if errors.Is(err, errWaitTimeout) {
		return result.Result{}, problem.New(problem.CategoryProductService, "am.wait_timeout",
			"the LLM provider "+p.ID+" was not deployed within "+wait.timeout.String()+
				"; it stands at "+environmentsText(found)).
			WithRecovery("Run choreo am llm-provider show " + p.ID + " to see where it stands.")
	}
	if err != nil {
		return result.Result{}, err
	}
	// The provider's own status moves with its deployments, so it is read
	// again rather than reported as it stood before the wait.
	if again, err := readProvider(ctx, client, request, p.ID); err == nil {
		p = again
	}
	return providerReport(p, found, lowest), nil
}

// deploymentOn finds the deployment a wait is for on one gateway: the one
// with id when id is given, or else the gateway's current one.
func deploymentOn(deployments []providerDeployment, gatewayID, id string) (providerDeployment, bool) {
	if id != "" {
		index := slices.IndexFunc(deployments, func(d providerDeployment) bool { return d.ID == id })
		if index < 0 {
			return providerDeployment{}, false
		}
		return deployments[index], true
	}
	for _, p := range placements(deployments, nil) {
		if p.gateway.UUID == gatewayID {
			return providerDeployment{GatewayID: gatewayID, Status: p.status, Reason: p.reason}, true
		}
	}
	return providerDeployment{}, false
}
