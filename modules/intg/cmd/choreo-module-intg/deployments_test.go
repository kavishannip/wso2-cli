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
	"net/http"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

const twoEnvironments = `{"items":[
  {"id":"development","name":"Development","critical":false,"dpId":"dp-eu"},
  {"id":"production","name":"Production","critical":true,"dpId":"dp-eu"}]}`

const activeDeployment = `{"releaseId":"order-api-r3","deploymentStatusV2":"ACTIVE","cron":"",
  "build":{"buildId":"order-api-workflow-b2","deployedAt":"2026-10-27T11:00:00Z","commit":{"sha":"01234567"}}}`

// orderAPIBuildsWithASuccess lists order-api's builds newest first: b2 is the
// newest that succeeded.
const orderAPIBuildsWithASuccess = `{"items":[{"name":"b3","status":"Running"},
  {"name":"b2","status":"Succeeded","image":"registry.example/order-api:b2"},{"name":"b1","status":"Failed"}]}`

// deploymentRoutes is a deployment of order-api, in the project orders, whose
// pipeline promotes development to production. order-api runs in development
// and is not deployed in production; its build b3 is running, b2 succeeded
// and b1 failed.
func deploymentRoutes(extra map[string]stubRoute) map[string]stubRoute {
	routes := map[string]stubRoute{
		"/environments":                {status: http.StatusOK, body: twoEnvironments},
		"/projects/orders":             {status: http.StatusOK, body: `{"id":"orders","defaultDeploymentPipelineId":"default"}`},
		"/deploymentpipelines/default": {status: http.StatusOK, body: `{"name":"default","promotionPaths":[{"sourceEnvironment":"development","targetEnvironments":["production"]}]}`},
		"GET /components/order-api/deployments?environmentId=development": {status: http.StatusOK, body: activeDeployment},
		"GET /components/order-api/deployments?environmentId=production":  {status: http.StatusOK, body: ``},
		"/components/order-api/builds/b2":                                 {status: http.StatusOK, body: `{"name":"b2","status":"Succeeded","image":"registry.example/order-api:b2"}`},
		"/components/order-api/builds/b1":                                 {status: http.StatusOK, body: `{"name":"b1","status":"Failed","image":""}`},
		"/components/order-api/builds":                                    {status: http.StatusOK, body: orderAPIBuildsWithASuccess},
	}
	for path, route := range extra {
		routes[path] = route
	}
	return withOrdersListing(routes)
}

// withOrdersListing adds to routes an organization of the one project orders,
// whose integrations are ordersIntegrations, so a command can resolve
// order-api in the project in use or, with none, in every project. A route
// routes already has is kept.
func withOrdersListing(routes map[string]stubRoute) map[string]stubRoute {
	listing := map[string]stubRoute{
		"/projects":                   {status: http.StatusOK, body: `{"items":[{"id":"orders"}]}`},
		"/projects/orders/components": {status: http.StatusOK, body: ordersIntegrations},
	}
	for path, route := range listing {
		if _, given := routes[path]; !given {
			routes[path] = route
		}
	}
	return routes
}

// --- environment list -----------------------------------------------------

func TestEnvironmentListReportsEveryEnvironment(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"environment", "list"}, nil, stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("environment list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if outcome.Result.Schema != EnvironmentsSchema || field(outcome, "count") != "2" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
	assertColumns(t, outcome, "id", "name", "production", "dataPlane")
	assertRow(t, outcome, 0, "development|Development|no|dp-eu")
	assertRow(t, outcome, 1, "production|Production|yes|dp-eu")
	assertEndsWithNext(t, outcome)
}

// --- deployment list and show ---------------------------------------------

func TestDeploymentListReportsTheIntegrationInEveryEnvironment(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deployment", "list"}, []string{"order-api"}, stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("deployment list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if outcome.Result.Schema != DeploymentsSchema || field(outcome, "integration") != "order-api" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
	assertColumns(t, outcome, "environment", "status", "release", "build", "commit", "deployed")
	assertRow(t, outcome, 0, "development|ACTIVE|order-api-r3|order-api-workflow-b2|01234567|2026-10-27T11:00:00Z")
	assertRow(t, outcome, 1, "production|not deployed|-|-|-|-")
	assertEndsWithNext(t, outcome)
}

func TestDeploymentShowTakesAnEnvironmentByItsDisplayName(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "Development"}, stub.endpoint(),
		&testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("deployment show failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.query != "environmentId=development" {
		t.Errorf("the deployment was read with %q, want the environment's ID", stub.query)
	}
	want := []struct{ name, value string }{
		{"integration", "order-api"}, {"environment", "development"}, {"status", "ACTIVE"},
		{"release", "order-api-r3"}, {"build", "order-api-workflow-b2"}, {"commit", "01234567"},
		{"deployed", "2026-10-27T11:00:00Z"}, {"schedule", "-"},
	}
	for i, w := range want {
		got := outcome.Result.Fields[i]
		if got.Name != w.name || got.Value != w.value {
			t.Errorf("field %d = %s=%q, want %s=%q", i, got.Name, got.Value, w.name, w.value)
		}
	}
}

func TestDeploymentShowWhereNothingIsDeployedNamesHowToGetItThere(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "production"}, stub.endpoint(),
		&testkit.Access{Token: "t"})

	if field(outcome, "status") != "not deployed" {
		t.Errorf("status = %q, want not deployed", field(outcome, "status"))
	}
	if next := field(outcome, NextField); !strings.Contains(next, "choreo intg integration promote order-api") {
		t.Errorf("next = %q, want it to name integration promote", next)
	}
}

func TestAnUnknownEnvironmentIsRefusedNamingTheEnvironments(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deployment", "show"}, []string{"order-api", "--env", "staging"}, stub.endpoint(),
		&testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.invalid_argument", problem.CategoryUsage)
	for _, id := range []string{"development", "production"} {
		if !strings.Contains(outcome.Problem.Recovery, id) {
			t.Errorf("recovery = %q, want it to name %s", outcome.Problem.Recovery, id)
		}
	}
	if stub.calls != 1 {
		t.Errorf("calls = %v, want only the environment listing", stub.paths)
	}
}

// --- integration deploy -----------------------------------------------------

// With no build that succeeded there is none to name, so the platform
// releases the current image, as the console offers to.
func TestIntegrationDeployReleasesTheCurrentImageWhenNoBuildSucceeded(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"/components/order-api/builds":           {status: http.StatusOK, body: `{"items":[{"name":"b3","status":"Running"},{"name":"b1","status":"Failed"}]}`},
		"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
	}))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--project", "orders"},
		stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.method != http.MethodPost || stub.path != basePath+"/components/order-api/deployments" ||
		stub.query != "projectName=orders" {
		t.Errorf("last call = %s %s?%s", stub.method, stub.path, stub.query)
	}
	sent := decodeBody(t, stub.body)
	if sent["environmentId"] != "development" || sent["imageId"] != "" || len(sent) != 2 {
		t.Errorf("sent %v, want the environment and an empty image, which releases the current one", sent)
	}
	if outcome.Result.Schema != DeploySchema || field(outcome, "release") != "order-api-r4" ||
		field(outcome, "build") != "current image" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
	if next := field(outcome, NextField); !strings.Contains(next, "choreo intg integration deployment show order-api --env development") {
		t.Errorf("next = %q, want it to name deployment show", next)
	}
}

func TestIntegrationDeployOfASucceededBuildSendsItsName(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
	}))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--project", "orders",
		"--build", "b2"}, stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if sent := decodeBody(t, stub.body); sent["imageId"] != "b2" {
		t.Errorf("sent %v, want imageId b2", sent)
	}
}

// The platform refuses a deploy that names no build once one has succeeded,
// so that it never releases a build nobody chose. It is refused here first, to
// name the build to give.
func TestIntegrationDeployRefusesToGuessABuildOnceOneSucceeded(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--project", "orders"},
		stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.build_required", problem.CategoryUsage)
	for _, want := range []string{"choreo intg integration deploy order-api --env development --build b2",
		"choreo intg integration build list order-api"} {
		if !strings.Contains(outcome.Problem.Recovery, want) {
			t.Errorf("recovery = %q, want it to name %q", outcome.Problem.Recovery, want)
		}
	}
	assertNoWrite(t, stub)
}

// --env can only ever name where the pipeline starts, so it defaults to it.
func TestIntegrationDeployWithoutAnEnvironmentGoesWhereThePipelineStarts(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
	}))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--project", "orders", "--build", "b2"},
		stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if sent := decodeBody(t, stub.body); sent["environmentId"] != "development" {
		t.Errorf("sent %v, want the deploy to go to development, where the pipeline starts", sent)
	}
	if field(outcome, "environment") != "development" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
}

// Without a pipeline, or with one that has no promotion paths, nothing says
// where a deploy goes, so --env must.
func TestIntegrationDeployWithoutAnEnvironmentOrAPipelineStartIsRefused(t *testing.T) {
	for name, extra := range map[string]map[string]stubRoute{
		"no pipeline": {
			"/projects/orders": {status: http.StatusOK, body: `{"id":"orders","defaultDeploymentPipelineId":""}`},
		},
		"no promotion paths": {
			"/deploymentpipelines/default": {status: http.StatusOK, body: `{"name":"default","promotionPaths":[]}`},
		},
	} {
		stub := newPlatformStub(t, deploymentRoutes(extra))

		outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--project", "orders"},
			stub.endpoint(), &testkit.Access{Token: "t"})

		assertProblem(t, outcome, "intg.invalid_argument", problem.CategoryUsage)
		if !strings.Contains(outcome.Problem.Message, "--env is required") ||
			!strings.Contains(outcome.Problem.Recovery, "choreo intg integration deploy order-api --env <environment>") {
			t.Errorf("%s: problem = %q / %q", name, outcome.Problem.Message, outcome.Problem.Recovery)
		}
		assertNoWrite(t, stub)
	}
}

// The API falls back to the current image when a build cannot be resolved and
// still reports success, so a build that cannot be deployed is refused first.
func TestIntegrationDeployRefusesABuildThatDidNotSucceed(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--project", "orders",
		"--build", "b1"}, stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.build_not_deployable", problem.CategoryUsage)
	assertNoWrite(t, stub)
}

// A first deploy goes where the pipeline starts; later environments are
// reached by promotion, which is what the pipeline exists to enforce.
func TestIntegrationDeployRefusesAnEnvironmentThePipelineDoesNotStartAt(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "production", "--project", "orders"},
		stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.not_pipeline_entry", problem.CategoryUsage)
	for _, want := range []string{"choreo intg integration deploy order-api --env development",
		"choreo intg integration promote order-api --from development --to production"} {
		if !strings.Contains(outcome.Problem.Recovery, want) {
			t.Errorf("recovery = %q, want it to name %q", outcome.Problem.Recovery, want)
		}
	}
	assertNoWrite(t, stub)
}

func TestIntegrationDeployFindsTheProjectWhenNoneIsGiven(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"/projects":                              {status: http.StatusOK, body: `{"items":[{"id":"orders"}]}`},
		"/projects/orders/components":            {status: http.StatusOK, body: ordersIntegrations},
		"POST /components/order-api/deployments": {status: http.StatusOK, body: `{"message":"order-api-r4"}`},
	}))

	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", "development", "--build", "b2"},
		stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration deploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.query != "projectName=orders" {
		t.Errorf("the deploy was sent with %q, want the project the listing named", stub.query)
	}
}

// --- integration promote ----------------------------------------------------

func TestIntegrationPromoteSendsTheSourceReleaseAndThePipeline(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments/promote": {status: http.StatusOK, body: `{"message":"order-api-r3"}`},
	}))

	outcome := run([]string{"integration", "promote"}, []string{"order-api", "--from", "development", "--to", "Production",
		"--project", "orders"}, stub.endpoint(), &testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration promote failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.path != basePath+"/components/order-api/deployments/promote" || stub.query != "projectName=orders" {
		t.Errorf("last call = %s %s?%s", stub.method, stub.path, stub.query)
	}
	sent := decodeBody(t, stub.body)
	want := map[string]any{"sourceReleaseId": "order-api-r3", "sourceEnvironmentId": "development",
		"targetEnvironmentId": "production", "deploymentPipelineId": "default"}
	for key, value := range want {
		if sent[key] != value {
			t.Errorf("sent %s = %v, want %v", key, sent[key], value)
		}
	}
	if outcome.Result.Schema != PromotionSchema || field(outcome, "release") != "order-api-r3" ||
		field(outcome, "to") != "production" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
}

func TestIntegrationPromoteFromAnEnvironmentWithNothingDeployedIsRefused(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "promote"}, []string{"order-api", "--from", "production", "--to", "development",
		"--project", "orders"}, stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.not_deployed", problem.CategoryProductService)
	assertNoWrite(t, stub)
}

func TestIntegrationPromoteRefusesTheSameEnvironmentTwice(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(nil))

	outcome := run([]string{"integration", "promote"}, []string{"order-api", "--from", "development", "--to", "Development",
		"--project", "orders"}, stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.invalid_argument", problem.CategoryUsage)
	assertNoWrite(t, stub)
}

// The API answers a hop the pipeline does not allow with a 403, which here is
// a pipeline rule rather than a missing permission.
func TestIntegrationPromoteReportsAHopThePipelineRefuses(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments/promote": {status: http.StatusForbidden, body: `{"error":"Forbidden","message":"promotion from development to production is not allowed"}`},
	}))

	outcome := run([]string{"integration", "promote"}, []string{"order-api", "--from", "development", "--to", "production",
		"--project", "orders"}, stub.endpoint(), &testkit.Access{Token: "t"})

	assertProblem(t, outcome, "intg.promotion_refused", problem.CategoryAuthPolicy)
	if !strings.Contains(outcome.Problem.Message, "is not allowed") {
		t.Errorf("message = %q, want the API's words", outcome.Problem.Message)
	}
}

// --- integration stop and redeploy ------------------------------------------

func TestIntegrationStopStopsItInOneEnvironment(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"PUT /components/order-api/deployments/stop": {status: http.StatusOK, body: `{"message":"stopped"}`},
	}))

	outcome := run([]string{"integration", "stop"}, []string{"order-api", "--env", "development"}, stub.endpoint(),
		&testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration stop failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.method != http.MethodPut || stub.path != basePath+"/components/order-api/deployments/stop" {
		t.Errorf("last call = %s %s", stub.method, stub.path)
	}
	if sent := decodeBody(t, stub.body); sent["environment"] != "development" || len(sent) != 1 {
		t.Errorf("sent %v, want only the environment", sent)
	}
	if outcome.Result.Schema != StopSchema || field(outcome, "state") != "stopped" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
	if next := field(outcome, NextField); !strings.Contains(next, "choreo intg integration redeploy order-api --env development") {
		t.Errorf("next = %q, want it to name redeploy", next)
	}
}

func TestIntegrationRedeployRestartsTheDeployedRelease(t *testing.T) {
	stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
		"POST /components/order-api/deployments/redeploy": {status: http.StatusOK, body: `{"message":"redeployed"}`},
	}))

	outcome := run([]string{"integration", "redeploy"}, []string{"order-api", "--env", "development"}, stub.endpoint(),
		&testkit.Access{Token: "t"})

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("integration redeploy failed: %v %v", outcome.Err, outcome.Problem)
	}
	if stub.method != http.MethodPost || stub.query != "environment=development" {
		t.Errorf("last call = %s %s?%s", stub.method, stub.path, stub.query)
	}
	if outcome.Result.Schema != RedeploySchema || field(outcome, "environment") != "development" {
		t.Errorf("result = %+v", outcome.Result.Fields)
	}
}

func TestStopAndRedeployWhereNothingIsDeployedNameTheDeployments(t *testing.T) {
	for _, command := range []string{"stop", "redeploy"} {
		stub := newPlatformStub(t, deploymentRoutes(map[string]stubRoute{
			"PUT /components/order-api/deployments/stop":      {status: http.StatusNotFound, body: `{"error":"Not Found","message":"no deployment"}`},
			"POST /components/order-api/deployments/redeploy": {status: http.StatusNotFound, body: `{"error":"Not Found","message":"no deployment"}`},
		}))

		outcome := run([]string{"integration", command}, []string{"order-api", "--env", "production"}, stub.endpoint(),
			&testkit.Access{Token: "t"})

		assertProblem(t, outcome, "intg.not_found", problem.CategoryProductService)
		if !strings.Contains(outcome.Problem.Recovery, "choreo intg integration deployment list order-api") {
			t.Errorf("%s recovery = %q, want it to name deployment list", command, outcome.Problem.Recovery)
		}
	}
}

// --env is marked required on the commands that act on any environment, so
// the SDK refuses a command line without it before the handler runs; an empty
// --env, which Cobra counts as given, is the handler's own refusal. deploy
// defaults --env, but still refuses it given empty.
func TestDeploymentCommandsNeedAnEnvironment(t *testing.T) {
	stub := newPlatformStub(t, nil)
	outcome := run([]string{"integration", "deploy"}, []string{"order-api", "--env", ""}, stub.endpoint(),
		&testkit.Access{Token: "t"})
	assertProblem(t, outcome, "intg.invalid_argument", problem.CategoryUsage)
	if stub.calls != 0 {
		t.Errorf("deploy with an empty --env reached the API (%v)", stub.paths)
	}

	for _, command := range [][]string{{"integration", "stop"}, {"integration", "redeploy"},
		{"integration", "deployment", "show"}} {
		stub := newPlatformStub(t, nil)

		outcome := run(command, []string{"order-api"}, stub.endpoint(), &testkit.Access{Token: "t"})

		assertProblem(t, outcome, "module.flag_required", problem.CategoryUsage)
		if !strings.Contains(outcome.Problem.Recovery, "--env <environment>") {
			t.Errorf("%v recovery = %q, want the command's example", command, outcome.Problem.Recovery)
		}
		if stub.calls != 0 {
			t.Errorf("%v without --env reached the API (%v)", command, stub.paths)
		}

		outcome = run(command, []string{"order-api", "--env", ""}, stub.endpoint(), &testkit.Access{Token: "t"})

		assertProblem(t, outcome, "intg.invalid_argument", problem.CategoryUsage)
		if stub.calls != 0 {
			t.Errorf("%v without --env reached the API (%v)", command, stub.paths)
		}
	}
}

// assertNoWrite checks a refused command changed nothing: every call it made
// was a read.
func assertNoWrite(t *testing.T, stub *platformStub) {
	t.Helper()
	for _, call := range stub.paths {
		if isWrite(call) {
			t.Errorf("a refused command made the write %s", call)
		}
	}
}

// isWrite reports whether a recorded call is anything but a read.
func isWrite(call string) bool {
	return !strings.HasPrefix(call, "GET ")
}
