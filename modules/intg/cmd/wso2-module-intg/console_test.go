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
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

const intgConsole = "https://console.example/integration"

// orderAPIPage is order-api's overview page in the stub organization acme.
const orderAPIPage = intgConsole + "/organizations/acme/projects/orders/components/order-api/overview"

// runWithConsole invokes a command with a context that knows the Integration
// Platform console and the organization's handle, as a Cloud login records
// them, and the given project.
func runWithConsole(command []string, arguments []string, endpoint, console, handle, project string) testkit.Outcome {
	return testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
		Command:   command,
		Arguments: arguments,
		Context: module.Context{Name: "wso2cloud", Endpoint: endpoint, Project: project,
			ConsoleEndpoint: console, OrganizationHandle: handle},
		Access: &testkit.Access{Token: "t"},
	})
}

// consoleCases are the four commands whose result links the integration, with
// what each needs from the API.
var consoleCases = []struct {
	name      string
	command   []string
	arguments []string
	routes    map[string]stubRoute
}{
	{
		name: "integration create", command: []string{"integration", "create"}, arguments: createArguments(),
		routes: map[string]stubRoute{"POST /projects/orders/components": {status: http.StatusCreated,
			body: `{"projectId":"orders","id":"order-api","name":"Order API","componentType":"service","buildpackType":"BI"}`}},
	},
	{
		name: "integration show", command: []string{"integration", "show"}, arguments: []string{"order-api", "--project", "orders"},
		routes: map[string]stubRoute{
			"/projects/orders/components":      {status: http.StatusOK, body: ordersIntegrations},
			"/components/order-api/repository": {status: http.StatusOK, body: orderAPIRepository},
		},
	},
	{
		name: "integration deploy", command: []string{"integration", "deploy"},
		arguments: []string{"order-api", "--env", "development", "--build", "b2", "--project", "orders"},
		routes: deploymentRoutes(map[string]stubRoute{
			"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
		}),
	},
	{
		name: "deployment show", command: []string{"integration", "deployment", "show"},
		arguments: []string{"order-api", "--env", "development"},
		routes: deploymentRoutes(map[string]stubRoute{
			"/projects/orders/components": {status: http.StatusOK, body: ordersIntegrations},
		}),
	},
}

func TestIntegrationResultsLinkTheIntegrationsConsolePage(t *testing.T) {
	for _, c := range consoleCases {
		t.Run(c.name, func(t *testing.T) {
			stub := newPlatformStub(t, c.routes)

			outcome := runWithConsole(c.command, c.arguments, stub.endpoint(), intgConsole, "acme", "orders")

			if outcome.Err != nil || outcome.Problem != nil {
				t.Fatalf("%s failed: %v %v", c.name, outcome.Err, outcome.Problem)
			}
			if got := field(outcome, ConsoleField); got != orderAPIPage {
				t.Errorf("consoleUrl = %q, want %q", got, orderAPIPage)
			}
			assertEndsWithNext(t, outcome)
		})
	}
}

func TestIntegrationResultsCarryNoLinkWithoutTheConsoleOrTheHandle(t *testing.T) {
	missing := []struct{ name, console, handle string }{
		{"no console", "", "acme"},
		{"no handle", intgConsole, ""},
	}
	for _, c := range consoleCases {
		for _, m := range missing {
			t.Run(c.name+"/"+m.name, func(t *testing.T) {
				stub := newPlatformStub(t, c.routes)

				outcome := runWithConsole(c.command, c.arguments, stub.endpoint(), m.console, m.handle, "orders")

				if outcome.Err != nil || outcome.Problem != nil {
					t.Fatalf("%s failed: %v %v", c.name, outcome.Err, outcome.Problem)
				}
				if hasField(outcome, ConsoleField) {
					t.Errorf("consoleUrl = %q, want none", field(outcome, ConsoleField))
				}
			})
		}
	}
}

func TestDeploymentShowReadsNoListingForALinkItCannotBuild(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := runWithConsole([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "development"},
		stub.endpoint(), "", "acme", "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("deployment show failed: %v %v", outcome.Err, outcome.Problem)
	}
	for _, path := range stub.paths {
		if strings.HasSuffix(path, "/components") || strings.HasSuffix(path, "/projects") {
			t.Errorf("read %s, want no listing without a console", path)
		}
	}
}

func TestDeploymentShowLinksAnIntegrationOutsideTheContextsProject(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"/projects":                      {status: http.StatusOK, body: twoProjectIDs},
		"/projects/orders/components":    {status: http.StatusOK, body: ordersIntegrations},
		"/projects/payments/components":  {status: http.StatusOK, body: paymentsIntegrations},
		"/projects/elsewhere/components": {status: http.StatusOK, body: `{"items":[]}`},
	}))

	outcome := runWithConsole([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "development"},
		stub.endpoint(), intgConsole, "acme", "elsewhere")

	if got := field(outcome, ConsoleField); got != orderAPIPage {
		t.Errorf("consoleUrl = %q, want %q", got, orderAPIPage)
	}
}

func TestDeploymentShowLeavesTheLinkOutWhenNoListingHasTheIntegration(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"/projects":                     {status: http.StatusOK, body: twoProjectIDs},
		"/projects/orders/components":   {status: http.StatusOK, body: `{"items":[]}`},
		"/projects/payments/components": {status: http.StatusOK, body: paymentsIntegrations},
	}))

	outcome := runWithConsole([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "development"},
		stub.endpoint(), intgConsole, "acme", "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("deployment show failed: %v %v", outcome.Err, outcome.Problem)
	}
	if hasField(outcome, ConsoleField) {
		t.Errorf("consoleUrl = %q, want none", field(outcome, ConsoleField))
	}
}

func TestIntegrationConsoleURLEscapesEachSegment(t *testing.T) {
	request := module.Request{Context: module.Context{ConsoleEndpoint: intgConsole, OrganizationHandle: "acme corp"}}

	got := integrationConsoleURL(request, "or/ders", "order-api")

	want := intgConsole + "/organizations/acme%20corp/projects/or%2Fders/components/order-api/overview"
	if got != want {
		t.Errorf("link = %q, want %q", got, want)
	}
}

func TestTheLinkingCommandsDeclareConsoleURL(t *testing.T) {
	linking := map[string]bool{
		"integration create": true, "integration show": true, "integration deploy": true,
		"integration deployment show": true,
	}
	for _, command := range commands().Declare().Commands {
		path := strings.Join(command.Path, " ")
		if declared := slices.Contains(command.ResultFields, ConsoleField); declared != linking[path] {
			t.Errorf("%q declares consoleUrl: %v, want %v", path, declared, linking[path])
		}
	}
}

func hasField(outcome testkit.Outcome, name string) bool {
	if outcome.Result == nil {
		return false
	}
	return slices.ContainsFunc(outcome.Result.Fields, func(f result.Field) bool { return f.Name == name })
}
