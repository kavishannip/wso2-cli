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
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// testKey is the provider key the tests export. No output may carry it.
const testKey = "sk-ant-never-shown-1234"

// keyVariable is the variable the tests export testKey as.
const keyVariable = "CHOREO_AM_LLM_API_KEY"

const supportProvider = `{"uuid":"p-uuid","id":"support","name":"support","template":"anthropic",` +
	`"status":"pending","inCatalog":true,"upstream":{"main":{"url":"https://api.anthropic.com",` +
	`"auth":{"type":"api-key","header":"x-api-key","value":"****"}}}}`

// deployment is one deployment of the support provider as the API lists it.
func deployment(id, gatewayID, status, createdAt string) string {
	return fmt.Sprintf(`{"deploymentId":%q,"name":"support","artifactId":"p-uuid","gatewayId":%q,`+
		`"status":%q,"createdAt":%q}`, id, gatewayID, status, createdAt)
}

func deployments(items ...string) string { return "[" + strings.Join(items, ",") + "]" }

// providerRoutes are the reads every provider command makes: the provider,
// its deployments, the gateways and the organization's pipeline.
func providerRoutes(deploymentsBody string) map[string]stubRoute {
	return map[string]stubRoute{
		"/orgs/acme/llm-providers/support":             {status: http.StatusOK, body: supportProvider},
		"/orgs/acme/llm-providers/support/deployments": {status: http.StatusOK, body: deploymentsBody},
		"/orgs/acme/gateways":                          {status: http.StatusOK, body: threeGateways},
		"/orgs/acme/deployment-pipelines":              {status: http.StatusOK, body: onePipeline},
	}
}

// assertNoKey fails the test if the provider key appears anywhere in what
// the command returned.
func assertNoKey(t *testing.T, outcome testkit.Outcome) {
	t.Helper()
	if strings.Contains(fmt.Sprintf("%+v %+v", outcome.Result, outcome.Problem), testKey) {
		t.Error("the provider key appears in the command's output")
	}
}

func TestProviderListJoinsEachProvidersCurrentDeploymentsWithTheirGateways(t *testing.T) {
	routes := providerRoutes(deployments(
		deployment("d-old", "g-dev", "ARCHIVED", "2026-12-01T10:00:00Z"),
		deployment("d-new", "g-dev", "DEPLOYED", "2026-12-02T10:00:00Z"),
		deployment("d-prod", "g-prod", "FAILED", "2026-12-02T11:00:00Z")))
	routes["/orgs/acme/llm-providers"] = stubRoute{status: http.StatusOK,
		body: `{"providers":[{"uuid":"p-uuid","id":"support","name":"support","template":"anthropic",` +
			`"status":"deployed"}],"total":1,"limit":100,"offset":0}`}
	stub := newProductStub(t, routes)

	outcome := run(invocation{command: []string{"llm-provider", "list"}, context: stub.recording(),
		access: granted()})

	mustSucceed(t, outcome)
	if outcome.Result.Schema != ProvidersSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, ProvidersSchema)
	}
	want := []string{"support", "anthropic", "deployed",
		"development: dev-egress DEPLOYED; production: prod-egress FAILED"}
	if len(outcome.Result.Rows) != 1 || !slices.Equal(outcome.Result.Rows[0].Values, want) {
		t.Errorf("rows = %v, want [%v]", outcome.Result.Rows, want)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestProviderListWithNoProvidersSaysHowToCreateOne(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/llm-providers": {status: http.StatusOK, body: `{"providers":[],"total":0}`},
	})

	outcome := run(invocation{command: []string{"llm-provider", "list"}, context: stub.recording(),
		access: granted()})

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next, "--api-key-variable CHOREO_AM_LLM_API_KEY") {
		t.Errorf("next = %q, want provider create", next)
	}
}

func TestProviderShowNextFollowsTheLowestEnvironmentsDeployment(t *testing.T) {
	for _, tc := range []struct {
		name        string
		deployments string
		next        string
	}{
		{"none", deployments(), "choreo am llm-provider deploy support to place it on a gateway of development"},
		{"only in production", deployments(deployment("d1", "g-prod", "DEPLOYED", "2026-12-02T10:00:00Z")),
			"choreo am llm-provider deploy support"},
		{"deploying", deployments(deployment("d1", "g-dev", "DEPLOYING", "2026-12-02T10:00:00Z")),
			"choreo am llm-provider show support until it reads DEPLOYED"},
		{"failed", deployments(deployment("d1", "g-dev", "FAILED", "2026-12-02T10:00:00Z")),
			"choreo am llm-provider deploy support --gateway dev-egress"},
		{"deployed", deployments(deployment("d1", "g-dev", "DEPLOYED", "2026-12-02T10:00:00Z")),
			"can be bound to an agent"},
		{"undeployed", deployments(deployment("d1", "g-dev", "UNDEPLOYED", "2026-12-02T10:00:00Z")),
			"choreo am llm-provider deploy support"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, providerRoutes(tc.deployments))

			outcome := run(invocation{command: []string{"llm-provider", "show"}, arguments: []string{"support"},
				context: stub.recording(), access: granted()})

			mustSucceed(t, outcome)
			if next, _ := field(outcome, NextField); !strings.Contains(next, tc.next) {
				t.Errorf("next = %q, want it to contain %q", next, tc.next)
			}
		})
	}
}

func TestProviderShowReportsTheProviderWithoutItsCredential(t *testing.T) {
	stub := newProductStub(t, providerRoutes(deployments(
		deployment("d1", "g-dev", "DEPLOYED", "2026-12-02T10:00:00Z"))))

	outcome := run(invocation{command: []string{"llm-provider", "show"}, arguments: []string{"support"},
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	var names []string
	for _, f := range outcome.Result.Fields {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, providerFields) {
		t.Errorf("fields = %v, want %v", names, providerFields)
	}
	for name, want := range map[string]string{"name": "support", "template": "anthropic", "status": "pending",
		"inCatalog": "true", "environments": "development: dev-egress DEPLOYED",
		"upstream": "https://api.anthropic.com"} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if strings.Contains(fmt.Sprintf("%+v", outcome.Result), "****") {
		t.Error("the upstream credential, even masked, appears in the result")
	}
}

func TestProviderShowUsesTheContextProjectsPipeline(t *testing.T) {
	routes := providerRoutes(deployments(deployment("d1", "g-prod", "DEPLOYED", "2026-12-02T10:00:00Z")))
	routes["/orgs/acme/projects/support-demo/deployment-pipeline"] = stubRoute{status: http.StatusOK,
		body: `{"name":"p","promotionPaths":[{"sourceEnvironmentRef":"production","targetEnvironmentRefs":[]}]}`}
	stub := newProductStub(t, routes)
	recording := stub.recording()
	recording.Project = "support-demo"

	outcome := run(invocation{command: []string{"llm-provider", "show"}, arguments: []string{"support"},
		context: recording, access: granted()})

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next, "deployed on a gateway of production") {
		t.Errorf("next = %q, want the project's lowest environment, production", next)
	}
	if slices.ContainsFunc(stub.requests(), func(call string) bool { return strings.Contains(call, "deployment-pipelines") }) {
		t.Errorf("the organization's pipelines were read although the context selects a project: %v",
			stub.requests())
	}
}

func TestProviderShowOfAnUnknownProviderIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"llm-provider", "show"}, arguments: []string{"nope"},
		context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.provider_not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am llm-provider list") {
		t.Errorf("recovery = %q, want the provider listing", refusal.Recovery)
	}
}

// createRoutes answer a create of support that Agent Manager accepts, with
// the deployments it then lists.
func createRoutes(deploymentsRoute stubRoute) map[string]stubRoute {
	routes := providerRoutes("")
	routes["POST /orgs/acme/llm-providers"] = stubRoute{status: http.StatusCreated, body: supportProvider}
	routes["/orgs/acme/llm-providers/support/deployments"] = deploymentsRoute
	return routes
}

func TestProviderCreateSendsTheKeyToAgentManagementAndNowhereElse(t *testing.T) {
	t.Setenv(keyVariable, testKey)
	stub := newProductStub(t, createRoutes(stubRoute{status: http.StatusOK,
		body: deployments(deployment("d1", "g-dev", "DEPLOYING", "2026-12-02T10:00:00Z"))}))

	outcome := run(invocation{command: []string{"llm-provider", "create"},
		arguments: []string{"support", "--template", "anthropic", "--api-key-variable", keyVariable},
		context:   stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	assertNoKey(t, outcome)
	sent := stub.sent("POST /orgs/acme/llm-providers")
	if len(sent) != 1 {
		t.Fatalf("create bodies = %v, want one", sent)
	}
	var body struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		Version  string `json:"version"`
		Context  string `json:"context"`
		Template string `json:"template"`
		Upstream struct {
			Main struct {
				URL  string `json:"url"`
				Auth struct {
					Type  string `json:"type"`
					Value string `json:"value"`
				} `json:"auth"`
			} `json:"main"`
		} `json:"upstream"`
		Security struct {
			APIKey struct {
				Enabled bool   `json:"enabled"`
				In      string `json:"in"`
			} `json:"apiKey"`
		} `json:"security"`
		AccessControl struct {
			Mode string `json:"mode"`
		} `json:"accessControl"`
		Gateways []string `json:"gateways"`
	}
	if err := json.Unmarshal([]byte(sent[0]), &body); err != nil {
		t.Fatalf("the create body is not JSON: %v", err)
	}
	if body.ID != "support" || body.Name != "support" || body.Version != "v1.0" || body.Context != "/support" ||
		body.Template != "anthropic" {
		t.Errorf("body = %+v, want support's identity from the name", body)
	}
	if body.Upstream.Main.URL != "" {
		t.Errorf("upstream url = %q, want the template's, left for AI & Agent Management to fill", body.Upstream.Main.URL)
	}
	if body.Upstream.Main.Auth.Type != "api-key" || body.Upstream.Main.Auth.Value != testKey {
		t.Errorf("upstream auth = %+v, want the exported key", body.Upstream.Main.Auth)
	}
	if !body.Security.APIKey.Enabled || body.Security.APIKey.In != "header" || body.AccessControl.Mode != "allow_all" {
		t.Errorf("security = %+v, access = %+v, want the console's defaults", body.Security, body.AccessControl)
	}
	if !slices.Equal(body.Gateways, []string{"g-dev"}) {
		t.Errorf("gateways = %v, want the one egress gateway of development", body.Gateways)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am llm-provider show support") {
		t.Errorf("next = %q, want show while it deploys", next)
	}
	assertBearer(t, stub)
}

func TestProviderCreateWaitsUntilItsGatewayDeployed(t *testing.T) {
	shortenPolls(t)
	t.Setenv(keyVariable, testKey)
	stub := newProductStub(t, createRoutes(stubRoute{status: http.StatusOK,
		body: deployments(deployment("d1", "g-dev", "DEPLOYING", "2026-12-02T10:00:00Z")),
		then: []stubRoute{{status: http.StatusOK,
			body: deployments(deployment("d1", "g-dev", "DEPLOYED", "2026-12-02T10:00:00Z"))}}}))

	outcome := run(invocation{command: []string{"llm-provider", "create"},
		arguments: []string{"support", "--template", "anthropic", "--api-key-variable", keyVariable, "--wait"},
		context:   stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "environments"); got != "development: dev-egress DEPLOYED" {
		t.Errorf("environments = %q, want it deployed", got)
	}
	if got, _ := field(outcome, "status"); got != "pending" {
		t.Errorf("status = %q, want the provider's own, read again", got)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "can be bound to an agent") {
		t.Errorf("next = %q, want it ready to bind", next)
	}
}

func TestProviderCreateWaitStopsAtAFailedDeployment(t *testing.T) {
	shortenPolls(t)
	t.Setenv(keyVariable, testKey)
	stub := newProductStub(t, createRoutes(stubRoute{status: http.StatusOK,
		body: `[{"deploymentId":"d1","gatewayId":"g-dev","status":"FAILED","statusReason":"DEPLOYMENT_TIMEOUT",` +
			`"createdAt":"2026-12-02T10:00:00Z"}]`}))

	outcome := run(invocation{command: []string{"llm-provider", "create"},
		arguments: []string{"support", "--template", "anthropic", "--api-key-variable", keyVariable, "--wait"},
		context:   stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.provider_deploy_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Message, "DEPLOYMENT_TIMEOUT") ||
		!strings.Contains(refusal.Recovery, "--gateway dev-egress") {
		t.Errorf("refusal = %+v, want the reason and a redeploy on the gateway", refusal)
	}
	assertNoKey(t, outcome)
}

func TestProviderCreateWaitThatRunsOutSaysWhereItStands(t *testing.T) {
	shortenPolls(t)
	t.Setenv(keyVariable, testKey)
	stub := newProductStub(t, createRoutes(stubRoute{status: http.StatusOK,
		body: deployments(deployment("d1", "g-dev", "DEPLOYING", "2026-12-02T10:00:00Z"))}))

	outcome := run(invocation{command: []string{"llm-provider", "create"},
		arguments: []string{"support", "--template", "anthropic", "--api-key-variable", keyVariable, "--wait",
			"--wait-timeout", "1us"},
		context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.wait_timeout", problem.CategoryProductService)
	if !strings.Contains(refusal.Message, "dev-egress DEPLOYING") {
		t.Errorf("message = %q, want where it stands", refusal.Message)
	}
}

func TestProviderCreateRefusals(t *testing.T) {
	ambiguous := strings.Replace(threeGateways, `"gatewayType":"BOTH","status":"ACTIVE","environments":[{"name":"production"}]`,
		`"gatewayType":"BOTH","status":"ACTIVE","environments":[{"name":"development"}]`, 1)
	onlyIngress := `{"gateways":[{"uuid":"g-in","name":"dev-ingress","gatewayType":"INGRESS",` +
		`"environments":[{"name":"development"}]}],"total":1}`
	for _, tc := range []struct {
		name     string
		variable string
		set      bool
		extra    []string
		routes   map[string]stubRoute
		code     string
		category problem.Category
		said     string
	}{
		{name: "variable outside the namespace", variable: "ANTHROPIC_API_KEY", set: true,
			code: "am.api_key_variable_namespace", category: problem.CategoryUsage, said: "CHOREO_AM_"},
		{name: "variable unset", variable: keyVariable, code: "am.api_key_variable_unset",
			category: problem.CategoryUsage, said: "export " + keyVariable},
		{name: "two candidate gateways", variable: keyVariable, set: true,
			routes: map[string]stubRoute{"/orgs/acme/gateways": {status: http.StatusOK, body: ambiguous}},
			code:   "am.gateway_ambiguous", category: problem.CategoryUsage, said: "--gateway dev-egress"},
		{name: "no candidate gateway", variable: keyVariable, set: true,
			routes: map[string]stubRoute{"/orgs/acme/gateways": {status: http.StatusOK, body: onlyIngress}},
			code:   "am.no_gateway", category: problem.CategoryUsage, said: "choreo am gateway list"},
		{name: "an ingress gateway named", variable: keyVariable, set: true, extra: []string{"--gateway", "dev-ingress"},
			code: "am.gateway_not_egress", category: problem.CategoryUsage, said: "EGRESS or BOTH"},
		{name: "an unknown gateway named", variable: keyVariable, set: true, extra: []string{"--gateway", "nope"},
			code: "am.not_found", category: problem.CategoryNotFound, said: "choreo am gateway list"},
		{name: "name taken", variable: keyVariable, set: true,
			routes: map[string]stubRoute{"POST /orgs/acme/llm-providers": {status: http.StatusConflict,
				body: `{"message":"A provider with the ID \"support\" already exists"}`}},
			code: "am.provider_exists", category: problem.CategoryConflict, said: "choreo am llm-provider show support"},
		{name: "unknown template", variable: keyVariable, set: true,
			routes: map[string]stubRoute{"POST /orgs/acme/llm-providers": {status: http.StatusBadRequest,
				body: `{"message":"Referenced template not found"}`}},
			code: "am.template_unknown", category: problem.CategoryUsage, said: "anthropic, awsbedrock"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(tc.variable, testKey)
			}
			routes := createRoutes(stubRoute{status: http.StatusOK, body: deployments()})
			for key, route := range tc.routes {
				routes[key] = route
			}
			stub := newProductStub(t, routes)

			outcome := run(invocation{command: []string{"llm-provider", "create"},
				arguments: append([]string{"support", "--template", "anthropic", "--api-key-variable", tc.variable},
					tc.extra...),
				context: stub.recording(), access: granted()})

			refusal := mustRefuse(t, outcome, tc.code, tc.category)
			if !strings.Contains(refusal.Message+" "+refusal.Recovery, tc.said) {
				t.Errorf("refusal = %q / %q, want it to say %q", refusal.Message, refusal.Recovery, tc.said)
			}
			assertNoKey(t, outcome)
		})
	}
}

func TestProviderCreateRefusesATooLongWait(t *testing.T) {
	t.Setenv(keyVariable, testKey)

	outcome := run(invocation{command: []string{"llm-provider", "create"},
		arguments: []string{"support", "--template", "anthropic", "--api-key-variable", keyVariable, "--wait",
			"--wait-timeout", "2h"}})

	_ = mustRefuse(t, outcome, "am.invalid_argument", problem.CategoryUsage)
}

func TestProviderDeployPlacesItOnTheNamedGatewayAndWaitsForThatDeployment(t *testing.T) {
	shortenPolls(t)
	routes := providerRoutes("")
	routes["POST /orgs/acme/llm-providers/support/deployments"] = stubRoute{status: http.StatusCreated,
		body: `{"deploymentId":"d-new","gatewayId":"g-prod","status":"DEPLOYING","createdAt":"2026-12-03T10:00:00Z"}`}
	// The first read still shows the earlier deployment as current, which is
	// not the one this deploy began.
	routes["/orgs/acme/llm-providers/support/deployments"] = stubRoute{status: http.StatusOK,
		body: deployments(deployment("d-old", "g-prod", "DEPLOYED", "2026-12-01T10:00:00Z")),
		then: []stubRoute{
			{status: http.StatusOK, body: deployments(deployment("d-old", "g-prod", "ARCHIVED", "2026-12-01T10:00:00Z"),
				deployment("d-new", "g-prod", "DEPLOYING", "2026-12-03T10:00:00Z"))},
			{status: http.StatusOK, body: deployments(deployment("d-old", "g-prod", "ARCHIVED", "2026-12-01T10:00:00Z"),
				deployment("d-new", "g-prod", "DEPLOYED", "2026-12-03T10:00:00Z"))},
		}}
	stub := newProductStub(t, routes)

	outcome := run(invocation{command: []string{"llm-provider", "deploy"},
		arguments: []string{"support", "--gateway", "prod-egress", "--wait"},
		context:   stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if sent := stub.sent("POST /orgs/acme/llm-providers/support/deployments"); len(sent) != 1 ||
		sent[0] != `{"gatewayId":"g-prod"}` {
		t.Errorf("deploy bodies = %v, want one naming g-prod", sent)
	}
	reads := 0
	for _, call := range stub.requests() {
		if call == "GET "+basePath+"/orgs/acme/llm-providers/support/deployments" {
			reads++
		}
	}
	if reads != 3 {
		t.Errorf("deployment reads = %d, want the wait to pass over the earlier deployment", reads)
	}
	if got, _ := field(outcome, "environments"); got != "production: prod-egress DEPLOYED" {
		t.Errorf("environments = %q", got)
	}
	assertEndsWithNext(t, outcome)
}

func TestProviderDeployOfAnUnknownProviderIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"llm-provider", "deploy"}, arguments: []string{"nope"},
		context: stub.recording(), access: granted()})

	_ = mustRefuse(t, outcome, "am.provider_not_found", problem.CategoryNotFound)
	if calls := stub.requests(); len(calls) != 1 {
		t.Errorf("calls = %v, want only the provider read", calls)
	}
}

// shortenPolls makes a wait poll without pausing for the length of the test.
func shortenPolls(t *testing.T) {
	t.Helper()
	previous := pollInterval
	pollInterval = time.Millisecond
	t.Cleanup(func() { pollInterval = previous })
}

// shortenFailedSettle sets how long a deploy's wait lets a failed pod read stand.
func shortenFailedSettle(t *testing.T, settle time.Duration) {
	t.Helper()
	previous := failedSettle
	failedSettle = settle
	t.Cleanup(func() { failedSettle = previous })
}
