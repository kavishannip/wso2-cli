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
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/problem"
)

// sampleProxyID is the id ipaas gives the sample's MCP server's proxy.
const sampleProxyID = "mcp-products-mcp-mcp-1a2b3c4d"

// sampleProxy is the sample's MCP server's proxy as a list item, with its
// development deployment in status and reason.
func sampleProxy(status, reason string) string {
	return fmt.Sprintf(`{"id":%q,"name":"products-mcp - MCP","version":"v1.0","context":"/products-mcp",`+
		`"source":{"componentName":"products-mcp","endpointName":"mcp"},"environments":[`+
		`{"environmentName":"development","deploymentStatus":%q,"deploymentStatusReason":%q,`+
		`"publicUrl":"https://gw.example/products-mcp/mcp"}]}`, sampleProxyID, status, reason)
}

// proxyPage is a page of the project's proxy listing, which states its total
// as pagination.count.
func proxyPage(total int, items ...string) string {
	return fmt.Sprintf(`{"count":%d,"list":[%s],"pagination":{"count":%d,"limit":100,"offset":0}}`,
		len(items), strings.Join(items, ","), total)
}

const proxiesAPI = "/orgs/acme/projects/demo/mcp-proxies"

// proxyListRoutes serve the sample integration's proxy listing and the
// project's pipeline.
func proxyListRoutes(body string) map[string]stubRoute {
	return map[string]stubRoute{
		proxiesAPI + "?component=products-mcp&limit=100&offset=0": {status: http.StatusOK, body: body},
		"/orgs/acme/projects/demo/deployment-pipeline":            {status: http.StatusOK, body: demoPipeline},
	}
}

// listSample is the command line that polls for the sample's proxy.
var listSample = []string{"--project", "demo", "--integration", "products-mcp"}

func TestMCPProxyListOfADeployedProxyNamesTheBinding(t *testing.T) {
	stub := newProductStub(t, proxyListRoutes(proxyPage(1, sampleProxy("Deployed", ""))))

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: listSample,
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if outcome.Result.Schema != MCPProxiesSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, MCPProxiesSchema)
	}
	for name, want := range map[string]string{"project": "demo", "environment": "development", "count": "1"} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if len(outcome.Result.Rows) != 1 {
		t.Fatalf("rows = %v, want one", outcome.Result.Rows)
	}
	row := strings.Join(outcome.Result.Rows[0].Values, "|")
	if row != sampleProxyID+"|products-mcp|Deployed|development Deployed https://gw.example/products-mcp/mcp" {
		t.Errorf("row = %q", row)
	}
	next, _ := field(outcome, NextField)
	if !strings.Contains(next, "choreo am agent mcp create <agent> --name <NAME> --proxy "+sampleProxyID+
		" --project demo") {
		t.Errorf("next = %q, want the binding with the proxy's id", next)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestMCPProxyListWhileDeployingRepeatsItself(t *testing.T) {
	stub := newProductStub(t, proxyListRoutes(proxyPage(1, sampleProxy("Deploying", ""))))

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: listSample,
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	next, _ := field(outcome, NextField)
	if !strings.Contains(next, "choreo am mcp-proxy list --project demo --integration products-mcp again") ||
		!strings.Contains(next, "Deployed") {
		t.Errorf("next = %q, want the same list until Deployed", next)
	}
}

func TestMCPProxyListOfAFailedProxyShowsTheReason(t *testing.T) {
	stub := newProductStub(t, proxyListRoutes(proxyPage(1, sampleProxy("Failed", "gateway rejected the API"))))

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: listSample,
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if row := strings.Join(outcome.Result.Rows[0].Values, "|"); !strings.Contains(row,
		"development Failed (gateway rejected the API)") {
		t.Errorf("row = %q, want the reason", row)
	}
	next, _ := field(outcome, NextField)
	if !strings.HasPrefix(next, "Nothing to run") || strings.Contains(next, "agent mcp create") {
		t.Errorf("next = %q, want nothing to run", next)
	}
}

func TestMCPProxyListBeforeTheIntegrationDeploysWaits(t *testing.T) {
	stub := newProductStub(t, proxyListRoutes(proxyPage(0)))

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: listSample,
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "count"); got != "0" {
		t.Errorf("count = %q, want 0", got)
	}
	next, _ := field(outcome, NextField)
	if !strings.Contains(next, "has no MCP proxy") ||
		!strings.Contains(next, "choreo am mcp-proxy list --project demo --integration products-mcp again") {
		t.Errorf("next = %q, want the same list again", next)
	}
	for _, call := range stub.requests() {
		if strings.Contains(call, "deployment-pipeline") {
			t.Errorf("read the pipeline with no proxy to judge: %v", stub.requests())
		}
	}
}

func TestMCPProxyListOfAnEmptyProjectSuggestsDeployingAnIntegration(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		proxiesAPI + "?limit=100&offset=0": {status: http.StatusOK, body: proxyPage(0)},
	})

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: []string{"--project", "demo"},
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "count"); got != "0" {
		t.Errorf("count = %q, want 0", got)
	}
	next, _ := field(outcome, NextField)
	if !strings.Contains(next, "choreo intg integration deploy <integration> --project demo,") ||
		!strings.Contains(next, "choreo am mcp-proxy list --project demo again.") {
		t.Errorf("next = %q, want deploy command and repeat list command", next)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestMCPProxyListReadsEveryPage(t *testing.T) {
	var first []string
	for i := range pageSize {
		first = append(first, fmt.Sprintf(`{"id":"p%d","name":"p%d","environments":[]}`, i, i))
	}
	stub := newProductStub(t, map[string]stubRoute{
		proxiesAPI + "?limit=100&offset=0":             {status: http.StatusOK, body: proxyPage(101, first...)},
		proxiesAPI + "?limit=100&offset=100":           {status: http.StatusOK, body: proxyPage(101, sampleProxy("Deployed", ""))},
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
	})

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: []string{"--project", "demo"},
		context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "count"); got != "101" {
		t.Errorf("count = %q, want both pages", got)
	}
	if last := outcome.Result.Rows[len(outcome.Result.Rows)-1]; last.Values[0] != sampleProxyID {
		t.Errorf("last row = %v, want the second page's proxy", last)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am mcp-proxy show p0 --project demo") {
		t.Errorf("next = %q, want show with a real id", next)
	}
}

func TestMCPProxyListTakesTheContextProject(t *testing.T) {
	stub := newProductStub(t, proxyListRoutes(proxyPage(1, sampleProxy("Deployed", ""))))
	recording := stub.recording()
	recording.Project = "demo"

	outcome := run(invocation{command: []string{"mcp-proxy", "list"},
		arguments: []string{"--integration", "products-mcp"}, context: recording, access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "project"); got != "demo" {
		t.Errorf("project = %q, want the context's", got)
	}
}

func TestMCPProxyListWithoutAProjectIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, context: stub.recording(), access: granted()})

	_ = mustRefuse(t, outcome, "am.project_required", problem.CategoryUsage)
	if len(stub.requests()) != 0 {
		t.Errorf("called AI & Agent Management: %v", stub.requests())
	}
}

func TestMCPProxyListOfAMissingProjectIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: []string{"--project", "demo"},
		context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo project list") {
		t.Errorf("recovery = %q, want the project listing", refusal.Recovery)
	}
}

func TestMCPProxyListRefusedAccessIsNotAuthorized(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		proxiesAPI + "?limit=100&offset=0": {status: http.StatusForbidden, body: `{"message":"insufficient permissions"}`},
	})

	outcome := run(invocation{command: []string{"mcp-proxy", "list"}, arguments: []string{"--project", "demo"},
		context: stub.recording(), access: granted()})

	_ = mustRefuse(t, outcome, "am.not_authorized", problem.CategoryAuthPolicy)
}

func TestMCPProxyShowReadsOneProxy(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		proxiesAPI + "/" + sampleProxyID:               {status: http.StatusOK, body: sampleProxy("Deployed", "")},
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
	})

	outcome := run(invocation{command: []string{"mcp-proxy", "show"},
		arguments: []string{sampleProxyID, "--project", "demo"}, context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if outcome.Result.Schema != MCPProxySchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, MCPProxySchema)
	}
	for name, want := range map[string]string{"id": sampleProxyID, "name": "products-mcp - MCP", "project": "demo",
		"integration": "products-mcp", "environment": "development", "status": "Deployed",
		"environments": "development Deployed https://gw.example/products-mcp/mcp"} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "--proxy "+sampleProxyID) {
		t.Errorf("next = %q, want the binding", next)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestMCPProxyShowWithNoDeploymentInTheEntryEnvironmentNamesTheIntegration(t *testing.T) {
	elsewhere := strings.Replace(sampleProxy("Deployed", ""), `"environmentName":"development"`,
		`"environmentName":"production"`, 1)
	stub := newProductStub(t, map[string]stubRoute{
		proxiesAPI + "/" + sampleProxyID:               {status: http.StatusOK, body: elsewhere},
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
	})

	outcome := run(invocation{command: []string{"mcp-proxy", "show"},
		arguments: []string{sampleProxyID, "--project", "demo"}, context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "status"); got != "-" {
		t.Errorf("status = %q, want none in development", got)
	}
	next, _ := field(outcome, NextField)
	if !strings.Contains(next, "no deployment in development") || !strings.Contains(next, "products-mcp") ||
		strings.Contains(next, "agent mcp create") {
		t.Errorf("next = %q, want the integration deployed to development first", next)
	}
}

func TestMCPProxyShowOfAnUnknownProxyIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"mcp-proxy", "show"}, arguments: []string{"nope", "--project", "demo"},
		context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am mcp-proxy list --project demo") {
		t.Errorf("recovery = %q, want the proxy listing", refusal.Recovery)
	}
}

func TestMCPProxyShowWithoutAnIDIsRefused(t *testing.T) {
	outcome := run(invocation{command: []string{"mcp-proxy", "show"}})

	_ = mustRefuse(t, outcome, "am.invalid_argument", problem.CategoryUsage)
}
