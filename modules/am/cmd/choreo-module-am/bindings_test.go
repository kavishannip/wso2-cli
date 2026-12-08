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

	"github.com/wso2/wso2-cli/sdk/problem"
)

// gatewayKey is the gateway credential Agent Manager can return in a
// binding's answer. No command may show it.
const gatewayKey = "gw-key-never-shown-5678"

// llmBindingJSON is the sample's LLM binding as Agent Manager answers it.
const llmBindingJSON = `{"uuid":"c-llm","name":"LLM_PROVIDER","type":"llm","agentId":"support-agent",` +
	`"projectName":"demo","envMappings":{"development":{"environmentName":"development","configuration":` +
	`{"providerName":"support","proxyUuid":"px","url":"https://gw.example/support-agent-llm",` +
	`"authInfo":{"type":"api-key","in":"header","name":"API-Key","value":"` + gatewayKey + `"},` +
	`"status":"active"}}},"environmentVariables":[{"key":"url","name":"LLM_PROVIDER_URL"},` +
	`{"key":"apikey","name":"LLM_PROVIDER_API_KEY"},{"key":"provider","name":"LLM_PROVIDER_PROVIDER"}],` +
	`"createdAt":"2026-12-04T12:00:00Z","updatedAt":"2026-12-04T12:00:00Z"}`

// mcpBindingJSON is the sample's MCP binding as Agent Manager answers it.
const mcpBindingJSON = `{"uuid":"c-mcp","name":"PRODUCTS_MCP","type":"mcp","agentId":"support-agent",` +
	`"projectName":"demo","envMappings":{"development":{"environmentName":"development","configuration":` +
	`{"providerName":"products-mcp-proxy","proxyName":"products-mcp-proxy","url":"https://gw.example/mcp",` +
	`"status":"active"}}},"environmentVariables":[{"key":"url","name":"PRODUCTS_MCP_URL"},` +
	`{"key":"apikey","name":"PRODUCTS_MCP_API_KEY"}],"createdAt":"2026-12-04T12:00:00Z",` +
	`"updatedAt":"2026-12-04T12:00:00Z"}`

// projectProxyJSON is the sample's MCP proxy, in status in development.
func projectProxyJSON(status string) string {
	return fmt.Sprintf(`{"id":"products-mcp-proxy","name":"products-mcp","projectName":"demo",`+
		`"environments":[{"environmentName":"development","deploymentStatus":%q,`+
		`"publicUrl":"https://gw.example/mcp"}]}`, status)
}

// llmCreateRoutes are the reads and the create of agent llm create, with the
// support provider placed per placed.
func llmCreateRoutes(placed string) map[string]stubRoute {
	routes := providerRoutes(placed)
	routes["/orgs/acme/projects/demo/deployment-pipeline"] = stubRoute{status: http.StatusOK, body: demoPipeline}
	routes["POST "+agentAPI+"/model-configs"] = stubRoute{status: http.StatusCreated, body: llmBindingJSON}
	return routes
}

// llmCreate is the sample's LLM binding command line.
var llmCreate = []string{"support-agent", "--name", "LLM_PROVIDER", "--provider", "support"}

// assertNoGatewayKey fails the test if the gateway credential appears in
// what the command returned.
func assertNoGatewayKey(t *testing.T, outcome fmt.Stringer) {
	t.Helper()
	if strings.Contains(outcome.String(), gatewayKey) {
		t.Error("the gateway credential appears in the command's output")
	}
}

type outcomeText struct{ text string }

func (o outcomeText) String() string { return o.text }

func TestAgentLLMCreateBindsTheProviderWhereThePipelineStarts(t *testing.T) {
	stub := newProductStub(t, llmCreateRoutes(deployments(
		deployment("d-dev", "g-dev", "DEPLOYED", "2026-12-04T10:00:00Z"))))

	outcome := run(stub.inProject().running("agent", "llm", "create").with(llmCreate...))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != LLMBindingSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, LLMBindingSchema)
	}
	sent := stub.sent("POST " + agentAPI + "/model-configs")
	if len(sent) != 1 {
		t.Fatalf("sent %d creates, want 1", len(sent))
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(sent[0]), &body); err != nil {
		t.Fatalf("the create body is not JSON: %v", err)
	}
	mapping, _ := body["envMappings"].(map[string]any)["development"].(map[string]any)
	if body["name"] != "LLM_PROVIDER" || body["type"] != "llm" || mapping["providerName"] != "support" {
		t.Errorf("sent %s, want LLM_PROVIDER of type llm on support in development", sent[0])
	}
	for name, want := range map[string]string{
		"name":         "LLM_PROVIDER",
		"provider":     "support",
		"environments": "development",
		"variables":    "LLM_PROVIDER_URL, LLM_PROVIDER_API_KEY, LLM_PROVIDER_PROVIDER",
	} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next,
		"choreo am agent deploy support-agent --project demo --wait") {
		t.Errorf("next = %q, want the deploy that picks the binding up", next)
	}
	assertNoGatewayKey(t, outcomeText{fmt.Sprintf("%+v %+v", outcome.Result, outcome.Problem)})
	assertBearer(t, stub)
}

func TestAgentLLMCreateRefusesAProviderThatCannotBeBound(t *testing.T) {
	notInCatalog := strings.Replace(supportProvider, `"inCatalog":true`, `"inCatalog":false`, 1)
	for _, tc := range []struct {
		name     string
		routes   func(map[string]stubRoute)
		code     string
		category problem.Category
		said     string
	}{
		{name: "deployed only in production", routes: func(map[string]stubRoute) {},
			code: "am.provider_not_deployed", category: problem.CategoryUsage,
			said: "choreo am llm-provider deploy support --wait"},
		{name: "unknown", routes: func(routes map[string]stubRoute) {
			delete(routes, "/orgs/acme/llm-providers/support")
		}, code: "am.provider_not_found", category: problem.CategoryNotFound, said: "choreo am llm-provider list"},
		{name: "not in the catalog", routes: func(routes map[string]stubRoute) {
			routes["/orgs/acme/llm-providers/support"] = stubRoute{status: http.StatusOK, body: notInCatalog}
		}, code: "am.provider_not_in_catalog", category: problem.CategoryUsage, said: "catalog"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := llmCreateRoutes(deployments(
				deployment("d-prod", "g-prod", "DEPLOYED", "2026-12-04T10:00:00Z")))
			tc.routes(routes)
			stub := newProductStub(t, routes)

			outcome := run(stub.inProject().running("agent", "llm", "create").with(llmCreate...))

			refusal := mustRefuse(t, outcome, tc.code, tc.category)
			if !strings.Contains(refusal.Recovery, tc.said) && !strings.Contains(refusal.Message, tc.said) {
				t.Errorf("refusal = %q (%q), want it to say %q", refusal.Message, refusal.Recovery, tc.said)
			}
			if sent := stub.sent("POST " + agentAPI + "/model-configs"); len(sent) != 0 {
				t.Errorf("sent %d creates, want none before the provider is usable", len(sent))
			}
		})
	}
}

func TestAgentBindingCreateStatesAgentManagersRefusals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answer   stubRoute
		code     string
		category problem.Category
		said     string
	}{
		{name: "exists", answer: stubRoute{status: http.StatusConflict,
			body: `{"message":"Agent configuration already exists","code":"CONFLICT"}`},
			code: "am.binding_exists", category: problem.CategoryConflict,
			said: "choreo am agent llm show support-agent LLM_PROVIDER"},
		{name: "build in progress", answer: stubRoute{status: http.StatusConflict,
			body: `{"message":"A build is already in progress for this agent; try again once it finishes",` +
				`"code":"CONFLICT"}`},
			code: "am.build_in_progress", category: problem.CategoryConflict,
			said: "choreo am agent build list support-agent"},
		{name: "not deployed", answer: stubRoute{status: http.StatusBadRequest,
			body: `{"message":"LLM provider \"support\" in environment development: invalid input: not deployed ` +
				`to a managed gateway in this environment","code":"BAD_REQUEST"}`},
			code: "am.provider_not_deployed", category: problem.CategoryUsage,
			said: "choreo am llm-provider deploy support"},
		{name: "agent not found", answer: stubRoute{status: http.StatusNotFound,
			body: `{"message":"Agent not found","code":"NOT_FOUND"}`},
			code: "am.not_found", category: problem.CategoryNotFound, said: "choreo am agent list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := llmCreateRoutes(deployments(
				deployment("d-dev", "g-dev", "DEPLOYED", "2026-12-04T10:00:00Z")))
			routes["POST "+agentAPI+"/model-configs"] = tc.answer
			stub := newProductStub(t, routes)

			outcome := run(stub.inProject().running("agent", "llm", "create").with(llmCreate...))

			refusal := mustRefuse(t, outcome, tc.code, tc.category)
			if !strings.Contains(refusal.Recovery, tc.said) {
				t.Errorf("recovery = %q, want it to name %q", refusal.Recovery, tc.said)
			}
		})
	}
}

func TestAgentBindingCreateNeedsANameAndATarget(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "mcp", "create").with("support-agent", "--name", "PRODUCTS_MCP"))

	if outcome.Problem == nil || outcome.Problem.Category != problem.CategoryUsage {
		t.Fatalf("outcome = %+v, want a usage refusal for the missing --proxy", outcome)
	}
	if len(stub.requests()) != 0 {
		t.Errorf("called %v, want nothing", stub.requests())
	}
}

// mcpCreateRoutes are the reads and the create of agent mcp create, with the
// proxy as proxy answers.
func mcpCreateRoutes(proxy stubRoute) map[string]stubRoute {
	return map[string]stubRoute{
		"/orgs/acme/projects/demo/deployment-pipeline":            {status: http.StatusOK, body: demoPipeline},
		"/orgs/acme/projects/demo/mcp-proxies/products-mcp-proxy": proxy,
		"POST " + agentAPI + "/mcp-configs":                       {status: http.StatusCreated, body: mcpBindingJSON},
	}
}

var mcpCreate = []string{"support-agent", "--name", "PRODUCTS_MCP", "--proxy", "products-mcp-proxy"}

func TestAgentMCPCreateBindsADeployedProxy(t *testing.T) {
	stub := newProductStub(t, mcpCreateRoutes(stubRoute{status: http.StatusOK, body: projectProxyJSON("Deployed")}))

	outcome := run(stub.inProject().running("agent", "mcp", "create").with(mcpCreate...))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != MCPBindingSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, MCPBindingSchema)
	}
	sent := stub.sent("POST " + agentAPI + "/mcp-configs")
	if len(sent) != 1 || !strings.Contains(sent[0], `"proxyName":"products-mcp-proxy"`) ||
		!strings.Contains(sent[0], `"development"`) {
		t.Fatalf("sent %v, want one create of the proxy in development", sent)
	}
	if got, _ := field(outcome, "proxy"); got != "products-mcp-proxy" {
		t.Errorf("proxy = %q", got)
	}
	if got, _ := field(outcome, "variables"); got != "PRODUCTS_MCP_URL, PRODUCTS_MCP_API_KEY" {
		t.Errorf("variables = %q", got)
	}
	assertBearer(t, stub)
}

func TestAgentMCPCreateRefusesAProxyNotYetDeployed(t *testing.T) {
	for status, proxy := range map[string]stubRoute{
		"Deploying": {status: http.StatusOK, body: projectProxyJSON("Deploying")},
		"elsewhere": {status: http.StatusOK, body: strings.Replace(projectProxyJSON("Deployed"),
			`"development"`, `"production"`, 1)},
	} {
		t.Run(status, func(t *testing.T) {
			stub := newProductStub(t, mcpCreateRoutes(proxy))

			outcome := run(stub.inProject().running("agent", "mcp", "create").with(mcpCreate...))

			refusal := mustRefuse(t, outcome, "am.proxy_not_deployed", problem.CategoryUsage)
			if !strings.Contains(refusal.Recovery, "choreo am mcp-proxy show products-mcp-proxy --project demo") {
				t.Errorf("recovery = %q, want mcp-proxy show", refusal.Recovery)
			}
			if sent := stub.sent("POST " + agentAPI + "/mcp-configs"); len(sent) != 0 {
				t.Errorf("sent %d creates, want none", len(sent))
			}
		})
	}
}

func TestAgentMCPCreateLeavesAProxyTheProjectDoesNotOwnToAgentManager(t *testing.T) {
	routes := mcpCreateRoutes(stubRoute{status: http.StatusNotFound,
		body: `{"message":"MCP proxy not found","code":"NOT_FOUND"}`})
	routes["POST "+agentAPI+"/mcp-configs"] = stubRoute{status: http.StatusNotFound,
		body: `{"message":"MCP proxy not found","code":"NOT_FOUND"}`}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "mcp", "create").with(mcpCreate...))

	refusal := mustRefuse(t, outcome, "am.proxy_not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am mcp-proxy list --project demo") {
		t.Errorf("recovery = %q", refusal.Recovery)
	}
	if sent := stub.sent("POST " + agentAPI + "/mcp-configs"); len(sent) != 1 {
		t.Errorf("sent %d creates, want Agent Manager asked once", len(sent))
	}
}

// bindingReadRoutes are the reads of agent llm list and show, with the
// sample's LLM binding.
func bindingReadRoutes() map[string]stubRoute {
	return map[string]stubRoute{
		agentAPI: {status: http.StatusOK, body: supportAgent},
		agentAPI + "/model-configs": {status: http.StatusOK,
			body: `{"configs":[{"uuid":"c-llm","name":"LLM_PROVIDER","type":"llm",` +
				`"createdAt":"2026-12-04T12:00:00Z"}],"pagination":{"count":1,"total":1,"limit":100,"offset":0}}`},
		agentAPI + "/model-configs/c-llm": {status: http.StatusOK, body: llmBindingJSON},
	}
}

func TestAgentLLMListShowsEachBindingsProviderAndVariables(t *testing.T) {
	stub := newProductStub(t, bindingReadRoutes())

	outcome := run(stub.inProject().running("agent", "llm", "list").with("support-agent"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != LLMBindingsSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, LLMBindingsSchema)
	}
	want := []string{"LLM_PROVIDER", "support", "development",
		"LLM_PROVIDER_URL, LLM_PROVIDER_API_KEY, LLM_PROVIDER_PROVIDER"}
	if len(outcome.Result.Rows) != 1 || !slices.Equal(outcome.Result.Rows[0].Values, want) {
		t.Errorf("rows = %v, want %v", outcome.Result.Rows, want)
	}
	assertNoGatewayKey(t, outcomeText{fmt.Sprintf("%+v", outcome.Result)})
	assertBearer(t, stub)
}

func TestAgentMCPListWithNoBindingsNamesCreate(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI:                  {status: http.StatusOK, body: supportAgent},
		agentAPI + "/mcp-configs": {status: http.StatusOK, body: `{"configs":[]}`},
	})

	outcome := run(stub.inProject().running("agent", "mcp", "list").with("support-agent"))

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next,
		"choreo am agent mcp create support-agent --project demo --name <NAME> --proxy <proxy>") {
		t.Errorf("next = %q, want create", next)
	}
}

func TestAgentBindingListOfAnUnknownAgentIsRefused(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI + "/model-configs": {status: http.StatusOK, body: `{"configs":[]}`},
	})

	outcome := run(stub.inProject().running("agent", "llm", "list").with("support-agent"))

	_ = mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
}

func TestAgentLLMShowFindsTheBindingByName(t *testing.T) {
	stub := newProductStub(t, bindingReadRoutes())

	outcome := run(stub.inProject().running("agent", "llm", "show").with("support-agent", "LLM_PROVIDER"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "variables"); !strings.Contains(got, "LLM_PROVIDER_PROVIDER") {
		t.Errorf("variables = %q, want the provider variable the sample reads", got)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent deployment show support-agent") {
		t.Errorf("next = %q, want deployment show", next)
	}
	assertNoGatewayKey(t, outcomeText{fmt.Sprintf("%+v", outcome.Result)})
}

func TestAgentLLMShowOfAnUnknownBindingIsRefused(t *testing.T) {
	stub := newProductStub(t, bindingReadRoutes())

	outcome := run(stub.inProject().running("agent", "llm", "show").with("support-agent", "OTHER"))

	refusal := mustRefuse(t, outcome, "am.binding_not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am agent llm list support-agent --project demo") {
		t.Errorf("recovery = %q", refusal.Recovery)
	}
}
