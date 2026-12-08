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
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// runInProject invokes a command with a context that records project.
func runInProject(command []string, arguments []string, endpoint, project string) testkit.Outcome {
	return testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
		Command:   command,
		Arguments: arguments,
		Context:   module.Context{Name: "wso2cloud", Endpoint: endpoint, Project: project},
		Access:    &testkit.Access{Token: "t"},
	})
}

func TestIntegrationListDefaultsToTheContextsProject(t *testing.T) {
	stub := newPlatformStub(t, map[string]stubRoute{
		"/projects/orders/components":   {status: http.StatusOK, body: ordersIntegrations},
		"/projects/payments/components": {status: http.StatusOK, body: paymentsIntegrations},
	})

	outcome := runInProject([]string{"integration", "list"}, nil, stub.endpoint(), "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if strings.Join(stub.paths, ", ") != "GET "+basePath+"/projects/orders/components" {
		t.Errorf("calls = %v, want only the context's project", stub.paths)
	}
}

func TestAProjectFlagOverridesTheContextsProject(t *testing.T) {
	stub := newPlatformStub(t, map[string]stubRoute{
		"/projects/orders/components":   {status: http.StatusOK, body: ordersIntegrations},
		"/projects/payments/components": {status: http.StatusOK, body: paymentsIntegrations},
	})

	outcome := runInProject([]string{"integration", "list"}, []string{"--project", "payments"}, stub.endpoint(), "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if strings.Join(stub.paths, ", ") != "GET "+basePath+"/projects/payments/components" {
		t.Errorf("calls = %v, want the project the flag names", stub.paths)
	}
}

func TestIntegrationCreateTakesItsProjectFromTheContext(t *testing.T) {
	stub := newPlatformStub(t, map[string]stubRoute{
		"POST /projects/orders/components": {status: http.StatusCreated, body: `{"id":"order-api","projectId":"orders"}`},
	})

	outcome := runInProject([]string{"integration", "create"}, []string{"order-api", "--type", "integration-as-api",
		"--runtime", "wso2-integrator", "--repo", "https://github.com/acme/orders.git", "--branch", "main"},
		stub.endpoint(), "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration create failed: %v %v", outcome.Err, outcome.Problem)
	}
	owner := decodeBody(t, stub.body)["spec"].(map[string]any)["owner"].(map[string]any)
	if owner["projectName"] != "orders" {
		t.Errorf("the integration was owned by %v, want the context's project", owner["projectName"])
	}
}

// With a project on the context, the commands that find an integration's project
// do not search every project's listing for it.
func TestDeployWithTheContextsProjectSkipsTheSearch(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
	}))

	outcome := runInProject([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--build", "b2"},
		stub.endpoint(), "orders")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	for _, call := range stub.paths {
		if call == "GET "+basePath+"/projects" {
			t.Errorf("the deploy searched every project (%v)", stub.paths)
		}
	}
	if stub.query != "projectName=orders" {
		t.Errorf("the deploy was sent with %q, want the context's project", stub.query)
	}
}

func TestStatusReportsTheContextsProject(t *testing.T) {
	outcome := runInProject([]string{"status"}, nil, "https://api.example"+basePath, "orders")

	if field(outcome, "project") != "orders" {
		t.Errorf("project = %q, want the context's", field(outcome, "project"))
	}
	if outcome.Result.Fields[0].Name != "namespace" {
		t.Errorf("the first field is %q, want namespace", outcome.Result.Fields[0].Name)
	}
	assertEndsWithNext(t, outcome)
}

// Two projects where one integration's display name is another's ID, as WSO2
// Cloud makes them: create products-api in rh-b while caa1 already holds an
// integration whose ID is products-api, and the platform names the new one
// products-api-c4e3.
const (
	rhBIntegrations  = `{"items":[{"projectId":"rh-b","id":"products-api-c4e3","name":"products-api"}]}`
	caa1Integrations = `{"items":[{"projectId":"caa1","id":"products-api","name":"Products API"}]}`
)

// sameNameRoutes answers both projects, and every call that would act on
// either integration, so a test can tell which one a command acted on.
func sameNameRoutes() map[string]stubRoute {
	routes := map[string]stubRoute{
		"/environments":                 {status: http.StatusOK, body: twoEnvironments},
		"/projects":                     {status: http.StatusOK, body: `{"items":[{"id":"caa1"},{"id":"rh-b"}]}`},
		"/projects/rh-b/components":     {status: http.StatusOK, body: rhBIntegrations},
		"/projects/caa1/components":     {status: http.StatusOK, body: caa1Integrations},
		"/projects/payments/components": {status: http.StatusOK, body: paymentsIntegrations},
		"/projects/rh-b":                {status: http.StatusOK, body: `{"id":"rh-b","defaultDeploymentPipelineId":"default"}`},
		"/projects/caa1":                {status: http.StatusOK, body: `{"id":"caa1","defaultDeploymentPipelineId":"default"}`},
		"/deploymentpipelines/default": {status: http.StatusOK,
			body: `{"promotionPaths":[{"sourceEnvironment":"development","targetEnvironments":["production"]}]}`},
	}
	for _, id := range []string{"products-api-c4e3", "products-api", "refunds"} {
		routes["GET /components/"+id+"/builds"] = stubRoute{status: http.StatusOK, body: `{"items":[]}`}
		routes["POST /components/"+id+"/builds"] = stubRoute{status: http.StatusCreated, body: `{"message":"ok"}`}
		routes["POST /components/"+id+"/deployments"] = stubRoute{status: http.StatusOK, body: `{"message":"r1"}`}
		routes["PUT /components/"+id+"/deployments/stop"] = stubRoute{status: http.StatusOK, body: `{}`}
		routes["DELETE /components/"+id] = stubRoute{status: http.StatusNoContent}
		routes["GET /components/"+id+"/deployments?environmentId=development"] = stubRoute{status: http.StatusOK,
			body: activeDeployment}
		routes["GET /components/"+id+"/deployments?environmentId=production"] = stubRoute{status: http.StatusOK}
	}
	return routes
}

// assertNeverTouched fails when any call reached the integration id.
func assertNeverTouched(t *testing.T, stub *platformStub, id string) {
	t.Helper()
	for _, call := range stub.paths {
		_, path, _ := strings.Cut(call, " ")
		if path == basePath+"/components/"+id || strings.HasPrefix(path, basePath+"/components/"+id+"/") {
			t.Errorf("the command reached %s, an integration outside the project in use (%v)", id, stub.paths)
		}
	}
}

// The case seen on Choreo Cloud: with rh-b selected, products-api is the display
// name of rh-b's products-api-c4e3 and the ID of caa1's products-api. Every
// command acts on rh-b's.
func TestARefIsResolvedInTheSelectedProjectBeforeAnotherProjectsID(t *testing.T) {
	for _, c := range []struct {
		command   []string
		arguments []string
		acted     string
	}{
		{[]string{"integration", "deploy"}, []string{"products-api", "--env", "development"},
			"POST " + basePath + "/components/products-api-c4e3/deployments"},
		{[]string{"integration", "build", "list"}, []string{"products-api"},
			"GET " + basePath + "/components/products-api-c4e3/builds"},
		{[]string{"integration", "build", "run"}, []string{"products-api"},
			"POST " + basePath + "/components/products-api-c4e3/builds"},
		{[]string{"integration", "stop"}, []string{"products-api", "--env", "development"},
			"PUT " + basePath + "/components/products-api-c4e3/deployments/stop"},
		{[]string{"integration", "deployment", "list"}, []string{"products-api"},
			"GET " + basePath + "/components/products-api-c4e3/deployments"},
		{[]string{"integration", "delete"}, []string{"products-api", "--yes"},
			"DELETE " + basePath + "/components/products-api-c4e3"},
	} {
		t.Run(strings.Join(c.command, " "), func(t *testing.T) {
			stub := newPlatformStub(t, sameNameRoutes())

			outcome := runInProject(c.command, c.arguments, stub.endpoint(), "rh-b")

			if outcome.Err != nil || outcome.Problem != nil {
				t.Fatalf("%v failed: %v %v", c.command, outcome.Err, outcome.Problem)
			}
			if !slices.Contains(stub.paths, c.acted) {
				t.Errorf("calls = %v, want %s", stub.paths, c.acted)
			}
			assertNeverTouched(t, stub, "products-api")
			if slices.Contains(stub.paths, "GET "+basePath+"/projects/caa1/components") {
				t.Errorf("the command searched another project (%v)", stub.paths)
			}
			if field(outcome, "integration") != "products-api-c4e3" {
				t.Errorf("integration = %q, want products-api-c4e3", field(outcome, "integration"))
			}
		})
	}
}

// The deploy names the project the integration was resolved in.
func TestADeployOfASharedNameGoesToTheSelectedProject(t *testing.T) {
	stub := newPlatformStub(t, sameNameRoutes())

	outcome := runInProject([]string{"integration", "deploy"}, []string{"products-api", "--env", "development"},
		stub.endpoint(), "rh-b")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.path != basePath+"/components/products-api-c4e3/deployments" || stub.query != "projectName=rh-b" {
		t.Errorf("the deploy was sent to %s?%s, want products-api-c4e3 in rh-b", stub.path, stub.query)
	}
}

// A ref the project in use does not hold is refused, even when another project
// holds it, and nothing is called on that other integration.
func TestARefOutsideTheProjectInUseIsRefused(t *testing.T) {
	for _, c := range []struct {
		command   []string
		arguments []string
	}{
		{[]string{"integration", "deploy"}, []string{"refunds", "--env", "development"}},
		{[]string{"integration", "build", "list"}, []string{"refunds"}},
		{[]string{"integration", "build", "run"}, []string{"refunds"}},
		{[]string{"integration", "stop"}, []string{"refunds", "--env", "development"}},
		{[]string{"integration", "deployment", "list"}, []string{"refunds"}},
		{[]string{"integration", "delete"}, []string{"refunds", "--yes"}},
	} {
		t.Run(strings.Join(c.command, " "), func(t *testing.T) {
			stub := newPlatformStub(t, sameNameRoutes())

			outcome := runInProject(c.command, c.arguments, stub.endpoint(), "rh-b")

			assertProblem(t, outcome, "intg.not_found", problem.CategoryProductService)
			if !strings.Contains(outcome.Problem.Message, "in the project rh-b") {
				t.Errorf("message = %q, want it to name the project rh-b", outcome.Problem.Message)
			}
			if !strings.Contains(outcome.Problem.Recovery, "choreo intg integration list --project rh-b") {
				t.Errorf("recovery = %q, want it to name choreo intg integration list --project rh-b",
					outcome.Problem.Recovery)
			}
			assertNoWrite(t, stub)
			assertNeverTouched(t, stub, "refunds")
		})
	}
}

// --project overrides the context's project for the search too.
func TestAProjectFlagChoosesWhereARefIsResolved(t *testing.T) {
	stub := newPlatformStub(t, sameNameRoutes())

	outcome := runInProject([]string{"integration", "build", "list"}, []string{"products-api", "--project", "caa1"},
		stub.endpoint(), "rh-b")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("build list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.path != basePath+"/components/products-api/builds" {
		t.Errorf("calls = %v, want caa1's products-api", stub.paths)
	}
	assertNeverTouched(t, stub, "products-api-c4e3")
}

// With no project in use, every project is searched: by ID first, then by a
// display name only one integration carries.
func TestWithNoProjectInUseARefIsResolvedAcrossTheOrganization(t *testing.T) {
	for _, c := range []struct {
		ref, want string
	}{
		{"products-api", "products-api"},
		{"Products API", "products-api"},
	} {
		stub := newPlatformStub(t, sameNameRoutes())

		outcome := run([]string{"integration", "build", "list"}, []string{c.ref}, stub.endpoint(), &testkit.Access{Token: "t"})

		if outcome.Err != nil || outcome.Problem != nil {
			t.Fatalf("build list %q failed: %v %v", c.ref, outcome.Err, outcome.Problem)
		}
		if stub.path != basePath+"/components/"+c.want+"/builds" || field(outcome, "integration") != c.want {
			t.Errorf("build list %q called %v and reported %q, want %s", c.ref, stub.paths,
				field(outcome, "integration"), c.want)
		}
	}
}

// A next step names the integration so that it resolves to the same one: with
// --project outside the context's project, the step carries --project, or it
// would resolve in the context's project, where the ID may be another
// integration's display name.
func TestANextStepOutsideTheContextsProjectNamesTheProject(t *testing.T) {
	for _, c := range []struct {
		command   []string
		arguments []string
	}{
		{[]string{"integration", "build", "list"}, []string{"products-api", "--project", "caa1"}},
		{[]string{"integration", "build", "run"}, []string{"products-api", "--project", "caa1"}},
		{[]string{"integration", "deployment", "list"}, []string{"products-api", "--project", "caa1"}},
		{[]string{"integration", "stop"}, []string{"products-api", "--env", "development", "--project", "caa1"}},
	} {
		t.Run(strings.Join(c.command, " "), func(t *testing.T) {
			stub := newPlatformStub(t, sameNameRoutes())

			outcome := runInProject(c.command, c.arguments, stub.endpoint(), "rh-b")

			if outcome.Err != nil || outcome.Problem != nil {
				t.Fatalf("%v failed: %v %v", c.command, outcome.Err, outcome.Problem)
			}
			if next := field(outcome, NextField); !strings.Contains(next, "products-api --project caa1") {
				t.Errorf("next = %q, want products-api --project caa1", next)
			}
		})
	}
}

// In the context's own project a next step stays as short as it was.
func TestANextStepInTheContextsProjectNamesNoProject(t *testing.T) {
	stub := newPlatformStub(t, sameNameRoutes())

	outcome := runInProject([]string{"integration", "build", "list"}, []string{"products-api"}, stub.endpoint(), "rh-b")

	if next := field(outcome, NextField); strings.Contains(next, "--project") {
		t.Errorf("next = %q, want no --project in the context's own project", next)
	}
}

// A refusal names the integration the way a next step does: with rh-b
// selected, a recovery that named caa1's products-api by its ID alone would
// reach rh-b's products-api-c4e3 instead, or nothing.
func TestARefusalOutsideTheContextsProjectNamesTheProject(t *testing.T) {
	unknownBuild := stubRoute{status: http.StatusInternalServerError, body: `{"message":"no such build"}`}
	linked := `{"kind":"ballerina","endpointLinks":{"wso2/products_mcp:productsApiUrl":"caa1/refunds/rest"}}`
	for _, c := range []struct {
		name      string
		command   []string
		arguments []string
		extra     map[string]stubRoute
		want      string
	}{
		{"build show of an unknown build", []string{"integration", "build", "show"},
			[]string{"products-api", "b9", "--project", "caa1"},
			map[string]stubRoute{"/components/products-api/builds/b9": unknownBuild},
			"build list products-api --project caa1"},
		{"build logs of an unknown build", []string{"integration", "build", "logs"},
			[]string{"products-api", "b9", "--project", "caa1"},
			map[string]stubRoute{"/components/products-api/builds/b9": unknownBuild},
			"build list products-api --project caa1"},
		{"deploy of an unknown build", []string{"integration", "deploy"},
			[]string{"products-api", "--env", "development", "--build", "b9", "--project", "caa1"},
			map[string]stubRoute{"/components/products-api/builds/b9": unknownBuild},
			"build list products-api --project caa1"},
		{"link list of a Micro Integrator integration", []string{"integration", "link", "list"},
			[]string{"products-api", "--project", "caa1"},
			map[string]stubRoute{"/components/products-api/links": {status: http.StatusOK, body: `{"kind":"mi"}`}},
			"integration show products-api --project caa1"},
		{"link delete of links from a workload.yaml", []string{"integration", "link", "delete"},
			[]string{"products-api", "--configurable", "wso2.products_mcp.productsApiUrl", "--yes", "--project", "caa1"},
			map[string]stubRoute{"/components/products-api/links": {status: http.StatusOK,
				body: `{"kind":"ballerina","sourceDefined":true}`}},
			"build run products-api --project caa1 --wait"},
		{"link delete the route refuses", []string{"integration", "link", "delete"},
			[]string{"products-api", "--configurable", "wso2.products_mcp.productsApiUrl", "--yes", "--project", "caa1"},
			map[string]stubRoute{
				"/components/products-api/links": {status: http.StatusOK, body: linked},
				"PUT /components/products-api/link": {status: http.StatusBadRequest,
					body: `{"error":"Bad Request","code":"ENV_VARS_ONLY","message":"env vars only"}`},
			},
			"integration show products-api --project caa1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			routes := sameNameRoutes()
			for path, route := range c.extra {
				routes[path] = route
			}
			stub := newPlatformStub(t, routes)

			// build logs reads its gateway before anything else, so every case
			// records one.
			outcome := testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
				Command:   c.command,
				Arguments: c.arguments,
				Context: module.Context{Name: "wso2cloud", Endpoint: stub.endpoint(), GatewayEndpoint: stub.endpoint(),
					Project: "rh-b"},
				Access: &testkit.Access{Token: "t"},
			})

			if outcome.Err != nil || outcome.Problem == nil {
				t.Fatalf("%s was not refused: %v %v", c.name, outcome.Err, outcome.Result)
			}
			if !strings.Contains(outcome.Problem.Recovery, c.want) {
				t.Errorf("recovery = %q, want it to name %q", outcome.Problem.Recovery, c.want)
			}
			assertNeverTouched(t, stub, "products-api-c4e3")
		})
	}
}

// build logs of a build with no output yet points at build show the same way.
func TestBuildLogsWithNoOutputOutsideTheContextsProjectNamesTheProject(t *testing.T) {
	routes := sameNameRoutes()
	routes["/components/products-api/builds/b2"] = stubRoute{status: http.StatusOK,
		body: `{"name":"b2","status":"Running","startedAt":"2026-10-27T10:00:00Z"}`}
	api := newPlatformStub(t, routes)
	obs := newStubAt(t, obsPrefix, map[string]stubRoute{"POST " + logsQueryPath: {status: http.StatusOK,
		body: `{"logs":[],"total":0,"tookMs":1}`}})

	outcome := testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
		Command:   []string{"integration", "build", "logs"},
		Arguments: []string{"products-api", "b2", "--project", "caa1"},
		Context: module.Context{Name: "wso2cloud", Endpoint: api.endpoint(), GatewayEndpoint: obs.endpoint(),
			Project: "rh-b"},
		Access: &testkit.Access{Token: "t"},
	})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("build logs failed: %v %v", outcome.Err, outcome.Problem)
	}
	if next := field(outcome, NextField); !strings.Contains(next, "build show products-api --project caa1 b2") {
		t.Errorf("next = %q, want build show of caa1's products-api", next)
	}
}
