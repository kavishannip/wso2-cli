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
)

const agentAPI = "/orgs/acme/projects/demo/agents/support-agent"

// agentBuildJSON is one build of the support agent as Agent Manager answers
// it.
func agentBuildJSON(name, status, startedAt, image string) string {
	return fmt.Sprintf(`{"buildName":%q,"status":%q,"startedAt":%q,"imageId":%q,"agentName":"support-agent",`+
		`"projectName":"demo","buildParameters":{"commitId":"0123456789abcdef0123","branch":"master"}}`,
		name, status, startedAt, image)
}

func buildsBody(items ...string) string {
	return `{"builds":[` + strings.Join(items, ",") + `],"total":` + fmt.Sprint(len(items)) + `}`
}

// demoPipeline promotes development to production.
const demoPipeline = `{"name":"default","promotionPaths":[{"sourceEnvironmentRef":"development",` +
	`"targetEnvironmentRefs":[{"name":"production"}]}]}`

// deploymentsBody is the agent's deployments with one in development.
func deploymentsBody(status, gatewayStatus, lastDeployed, image string) string {
	return deploymentsAt("https://dev.example", status, gatewayStatus, lastDeployed, image)
}

// deploymentsAt is deploymentsBody with the agent's endpoint under base, such
// as an agent stub's URL.
func deploymentsAt(base, status, gatewayStatus, lastDeployed, image string) string {
	return fmt.Sprintf(`{"development":{"imageId":%q,"status":%q,"gatewayStatus":%q,"lastDeployed":%q,`+
		`"endpoints":[{"name":"chat","url":%q,"visibility":"Public"}]}}`,
		image, status, gatewayStatus, lastDeployed, base+"/support-agent")
}

// lifecycleRoutes are the reads deployment show makes, with no bindings.
func lifecycleRoutes(deployments, builds string) map[string]stubRoute {
	return map[string]stubRoute{
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
		agentAPI + "/deployments":                      {status: http.StatusOK, body: deployments},
		agentAPI + "/builds":                           {status: http.StatusOK, body: builds},
		agentAPI + "/model-configs":                    {status: http.StatusOK, body: `{"configs":[]}`},
		agentAPI + "/mcp-configs":                      {status: http.StatusOK, body: `{"configs":[]}`},
	}
}

func TestBuildListShowsNewestFirst(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI + "/builds": {status: http.StatusOK, body: buildsBody(
			agentBuildJSON("b-old", "Succeeded", "2026-12-04T09:00:00Z", "img-old"),
			agentBuildJSON("b-new", "Running", "2026-12-04T10:00:00Z", ""))},
	})

	outcome := run(stub.inProject().running("agent", "build", "list").with("support-agent"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != BuildsSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, BuildsSchema)
	}
	if len(outcome.Result.Rows) != 2 || outcome.Result.Rows[0].Values[0] != "b-new" ||
		outcome.Result.Rows[0].Values[2] != "0123456789ab" {
		t.Errorf("rows = %v, want b-new first with a short commit", outcome.Result.Rows)
	}
	assertBearer(t, stub)
}

func TestBuildShowNextFollowsItsStatus(t *testing.T) {
	for status, want := range map[string]string{
		"Running":   "choreo am agent build show support-agent b1 --project demo again",
		"Failed":    "choreo am agent build logs support-agent b1",
		"Succeeded": "choreo am agent deployment show support-agent",
	} {
		t.Run(status, func(t *testing.T) {
			stub := newProductStub(t, map[string]stubRoute{
				agentAPI + "/builds/b1": {status: http.StatusOK,
					body: agentBuildJSON("b1", status, "2026-12-04T10:00:00Z", "img")},
			})

			outcome := run(stub.inProject().running("agent", "build", "show").with("support-agent", "b1"))

			mustSucceed(t, outcome)
			if next, _ := field(outcome, NextField); !strings.Contains(next, want) {
				t.Errorf("next = %q, want %q", next, want)
			}
		})
	}
}

func TestBuildShowOfAnUnknownBuildIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "build", "show").with("support-agent", "nope"))

	refusal := mustRefuse(t, outcome, "am.build_not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am agent build list support-agent") {
		t.Errorf("recovery = %q, want build list", refusal.Recovery)
	}
}

func TestBuildRunWaitsForTheBuildItStarted(t *testing.T) {
	shortenPolls(t)
	stub := newProductStub(t, map[string]stubRoute{
		"POST " + agentAPI + "/builds": {status: http.StatusAccepted,
			body: agentBuildJSON("b2", "Pending", "2026-12-04T10:00:00Z", "")},
		agentAPI + "/builds/b2": {status: http.StatusOK,
			body: agentBuildJSON("b2", "Running", "2026-12-04T10:00:00Z", ""),
			then: []stubRoute{{status: http.StatusOK,
				body: agentBuildJSON("b2", "Succeeded", "2026-12-04T10:00:00Z", "img-2")}}},
	})

	outcome := run(stub.inProject().running("agent", "build", "run").with("support-agent", "--wait"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "status"); got != "Succeeded" {
		t.Errorf("status = %q, want Succeeded", got)
	}
}

func TestBuildRunWaitStopsAtAFailedBuild(t *testing.T) {
	shortenPolls(t)
	stub := newProductStub(t, map[string]stubRoute{
		"POST " + agentAPI + "/builds": {status: http.StatusAccepted,
			body: agentBuildJSON("b2", "Pending", "2026-12-04T10:00:00Z", "")},
		agentAPI + "/builds/b2": {status: http.StatusOK,
			body: agentBuildJSON("b2", "Failed", "2026-12-04T10:00:00Z", "")},
	})

	outcome := run(stub.inProject().running("agent", "build", "run").with("support-agent", "--wait"))

	refusal := mustRefuse(t, outcome, "am.build_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Recovery, "choreo am agent build logs support-agent b2") {
		t.Errorf("recovery = %q, want build logs", refusal.Recovery)
	}
}

func TestBuildLogsReadsTheObserverWithTheBrokeredToken(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI + "/builds/b1": {status: http.StatusOK,
			body: agentBuildJSON("b1", "Failed", "2026-12-04T10:00:00Z", "")},
		"/api/v1/build-logs?organization=acme&buildName=b1": {status: http.StatusOK,
			body: `{"logs":[{"timestamp":"t1","log":"one\n","logLevel":"INFO"},` +
				`{"timestamp":"t2","log":"two","logLevel":"INFO"},{"timestamp":"t3","log":"three","logLevel":"ERROR"}],` +
				`"totalCount":3}`},
	})
	invocation := stub.inProject()
	invocation.context.GatewayEndpoint = stub.observer()

	outcome := run(invocation.running("agent", "build", "logs").with("support-agent", "b1", "--tail", "2"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "log"); got != "t2 two\nt3 three" {
		t.Errorf("log = %q, want the last two lines", got)
	}
	if got, _ := field(outcome, "lines"); got != "2 of 3" {
		t.Errorf("lines = %q, want 2 of 3", got)
	}
	assertBearer(t, stub)
}

func TestBuildLogsWithoutAnObserverIsRefusedBeforeAnyCall(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "build", "logs").with("support-agent", "b1"))

	refusal := mustRefuse(t, outcome, "am.observability_not_recorded", problem.CategoryUsage)
	if !strings.Contains(refusal.Recovery, "--gateway <observer URL>") {
		t.Errorf("recovery = %q, want how to record the observer", refusal.Recovery)
	}
	if len(stub.requests()) != 0 {
		t.Errorf("the stub was called: %v", stub.requests())
	}
}

func TestDeploymentShowNormalizesTheState(t *testing.T) {
	for _, tc := range []struct {
		name        string
		deployments string
		builds      string
		state       string
		next        string
	}{
		{"building", `{}`, buildsBody(agentBuildJSON("b1", "Running", "2026-12-04T10:00:00Z", "")),
			stateBuilding, "choreo am agent deployment show support-agent --project demo again"},
		{"deploying", deploymentsBody("in-progress", "", "", "img-1"),
			buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")),
			stateDeploying, "again until it reads running"},
		{"running", deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
			buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")),
			stateRunning, "Run choreo am agent chat support-agent --project demo --env development"},
		{"failed build", deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
			buildsBody(agentBuildJSON("b2", "Failed", "2026-12-04T11:00:00Z", ""),
				agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")),
			stateFailed, "choreo am agent build logs support-agent b2"},
		{"failed route", deploymentsBody("active", "FAILED", "2026-12-04T10:10:00Z", "img-1"),
			buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")),
			stateFailed, "choreo am agent deploy support-agent --project demo --wait"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, lifecycleRoutes(tc.deployments, tc.builds))

			outcome := run(stub.inProject().running("agent", "deployment", "show").with("support-agent"))

			mustSucceed(t, outcome)
			if outcome.Result.Schema != DeploymentSchema {
				t.Errorf("schema = %q, want %q", outcome.Result.Schema, DeploymentSchema)
			}
			if got, _ := field(outcome, "state"); got != tc.state {
				t.Errorf("state = %q, want %q", got, tc.state)
			}
			if got, _ := field(outcome, "environment"); got != "development" {
				t.Errorf("environment = %q, want the pipeline's start", got)
			}
			if next, _ := field(outcome, NextField); !strings.Contains(next, tc.next) {
				t.Errorf("next = %q, want %q", next, tc.next)
			}
			if got, _ := field(outcome, "needsDeploy"); got != "false" {
				t.Errorf("needsDeploy = %q, want false with no bindings", got)
			}
			assertEndsWithNext(t, outcome)
		})
	}
}

func TestDeploymentShowNamesTheBuildItRunsAndItsEndpoint(t *testing.T) {
	stub := newProductStub(t, lifecycleRoutes(deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1"))))

	outcome := run(stub.inProject().running("agent", "deployment", "show").with("support-agent"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "build"); got != "b1" {
		t.Errorf("build = %q, want b1", got)
	}
	if got, _ := field(outcome, "endpoints"); got != "chat: https://dev.example/support-agent (Public)" {
		t.Errorf("endpoints = %q", got)
	}
}

func TestDeploymentShowNeedsDeployWhenABindingChangedAfterTheLastDeploy(t *testing.T) {
	for _, tc := range []struct {
		name      string
		updatedAt string
		mappings  string
		want      string
	}{
		{"changed after", "2026-12-04T10:20:00Z", `{}`, "true"},
		{"changed before", "2026-12-04T10:00:00Z", `{}`, "false"},
		{"for another environment", "2026-12-04T10:20:00Z", `{"production":{}}`, "false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := lifecycleRoutes(deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
				buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T09:00:00Z", "img-1")))
			routes[agentAPI+"/mcp-configs"] = stubRoute{status: http.StatusOK,
				body: `{"configs":[{"uuid":"m1","name":"PRODUCTS_MCP","createdAt":"2026-12-04T09:30:00Z"}]}`}
			routes[agentAPI+"/mcp-configs/m1"] = stubRoute{status: http.StatusOK,
				body: `{"uuid":"m1","name":"PRODUCTS_MCP","createdAt":"2026-12-04T09:30:00Z","updatedAt":"` +
					tc.updatedAt + `","envMappings":` + tc.mappings + `}`}
			stub := newProductStub(t, routes)

			outcome := run(stub.inProject().running("agent", "deployment", "show").with("support-agent"))

			mustSucceed(t, outcome)
			if got, _ := field(outcome, "needsDeploy"); got != tc.want {
				t.Errorf("needsDeploy = %q, want %s", got, tc.want)
			}
			next, _ := field(outcome, NextField)
			if wantDeploy := tc.want == "true"; wantDeploy != strings.Contains(next, "choreo am agent deploy support-agent") {
				t.Errorf("next = %q with needsDeploy %s", next, tc.want)
			}
		})
	}
}

func TestDeploymentListShowsEveryEnvironment(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI + "/deployments": {status: http.StatusOK, body: `{"production":{"status":"not-deployed"},` +
			`"development":{"imageId":"img-1","status":"active","gatewayStatus":"DEPLOYED","lastDeployed":"t"}}`},
		agentAPI + "/builds": {status: http.StatusOK,
			body: buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1"))},
	})

	outcome := run(stub.inProject().running("agent", "deployment", "list").with("support-agent"))

	mustSucceed(t, outcome)
	var environments []string
	for _, row := range outcome.Result.Rows {
		environments = append(environments, row.Values[0]+"="+row.Values[1])
	}
	if !slices.Equal(environments, []string{"development=running", "production=deploying"}) {
		t.Errorf("rows = %v", outcome.Result.Rows)
	}
}

// deployRoutes are the reads and the deploy agent deploy makes.
func deployRoutes() map[string]stubRoute {
	routes := lifecycleRoutes(deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		buildsBody(agentBuildJSON("b2", "Failed", "2026-12-04T11:00:00Z", ""),
			agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")))
	routes[agentAPI+"/configurations?environment=development"] = stubRoute{status: http.StatusOK,
		body: `{"environment":"development","configurations":{"env":[` +
			`{"key":"LOG_LEVEL","value":"debug","isSensitive":false},` +
			`{"key":"DB_PASSWORD","value":"","isSensitive":true,"secretRef":"agent-secrets"},` +
			`{"key":"LLM_PROVIDER_API_KEY","value":"","isSensitive":true,"secretRef":"sys","isSystem":true}],` +
			`"files":[]}}`}
	routes["POST "+agentAPI+"/deployments"] = stubRoute{status: http.StatusAccepted,
		body: `{"agentName":"support-agent","projectName":"demo","imageId":"img-1","environment":"development"}`}
	return routes
}

func TestAgentDeployCarriesTheAgentsConfigurationAndTheNewestSucceededImage(t *testing.T) {
	stub := newProductStub(t, deployRoutes())

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--env-var", "LOG_LEVEL=info"))

	mustSucceed(t, outcome)
	sent := stub.sent("POST " + agentAPI + "/deployments")
	if len(sent) != 1 {
		t.Fatalf("sent %d deploys, want 1", len(sent))
	}
	var body struct {
		ImageID string           `json:"imageId"`
		Env     []map[string]any `json:"env"`
	}
	if err := json.Unmarshal([]byte(sent[0]), &body); err != nil {
		t.Fatalf("the deploy body is not JSON: %v", err)
	}
	if body.ImageID != "img-1" {
		t.Errorf("imageId = %q, want the newest succeeded build's", body.ImageID)
	}
	want := `[{"isSensitive":true,"key":"DB_PASSWORD","secretRef":"agent-secrets"},` +
		`{"isSensitive":false,"key":"LOG_LEVEL","value":"info"}]`
	if got, _ := json.Marshal(body.Env); string(got) != want {
		t.Errorf("env = %s, want %s", got, want)
	}
	if outcome.Result.Schema != DeploymentSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, DeploymentSchema)
	}
}

// agentUp is what a running agent answers a GET on its endpoint's base: the
// agent's own 404, which shows the gateway reached it.
var agentUp = stubRoute{status: http.StatusNotFound, body: `{"detail":"Not Found"}`}

// waitRoutes are deployRoutes with the agent's endpoint at agent, a test key
// to probe it with, and a redeploy that reads running on the third read.
func waitRoutes(agent *agentStub) map[string]stubRoute {
	routes := deployRoutes()
	routes[agentAPI+"/deployments"] = stubRoute{status: http.StatusOK,
		body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		then: []stubRoute{
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1")},
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "in-progress", "DEPLOYING", "2026-12-04T12:00:00Z",
				"img-1")},
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T12:00:00Z", "img-1")},
		}}
	routes["POST "+agentAPI+"/environments/development/api-keys/test"] = stubRoute{status: http.StatusOK,
		body: `{"status":"success","apiKey":"` + issuedTestKey + `","gatewayConnected":true}`}
	return routes
}

func TestAgentDeployWaitsForTheNewDeployment(t *testing.T) {
	shortenPolls(t)
	agent := newAgentStub(t, agentUp)
	stub := newProductStub(t, waitRoutes(agent))

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "deployed"); got != "2026-12-04T12:00:00Z" {
		t.Errorf("deployed = %q, want the new deployment", got)
	}
	// The newest build failed, so deployment show reads failed: the deploy's
	// own wait judged the deployment alone.
	if got, _ := field(outcome, "state"); got != stateFailed {
		t.Errorf("state = %q, want the newest build's failure reported", got)
	}
}

func TestAgentDeployWaitStopsAtAFailedRoute(t *testing.T) {
	shortenPolls(t)
	routes := deployRoutes()
	routes[agentAPI+"/deployments"] = stubRoute{status: http.StatusOK,
		body: deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		then: []stubRoute{{status: http.StatusOK, body: deploymentsBody("active", "FAILED", "2026-12-04T12:00:00Z", "img-1")}}}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	_ = mustRefuse(t, outcome, "am.deploy_failed", problem.CategoryProductService)
}

// A redeploy can read failed while the previous pod, restarting without its
// LLM provider, is replaced: dev showed failed at once and running a minute
// later. A failed pod is the deploy's only once it stays failed.
func TestAgentDeployWaitRidesOutAFailedReadThatTurnsRunning(t *testing.T) {
	shortenPolls(t)
	shortenFailedSettle(t, time.Hour)
	agent := newAgentStub(t, agentUp)
	routes := waitRoutes(agent)
	routes[agentAPI+"/deployments"] = stubRoute{status: http.StatusOK,
		body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		then: []stubRoute{
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1")},
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "failed", "DEPLOYED", "2026-12-04T12:00:00Z", "img-1")},
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "failed", "DEPLOYED", "2026-12-04T12:00:00Z", "img-1")},
			{status: http.StatusOK, body: deploymentsAt(agent.URL, "active", "DEPLOYED", "2026-12-04T12:00:00Z", "img-1")},
		}}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "deployed"); got != "2026-12-04T12:00:00Z" {
		t.Errorf("deployed = %q, want the new deployment", got)
	}
}

// Agent Manager reads running once the gateway route is in place, but the
// pod a redeploy replaces can take minutes more to start, and the gateway
// answers 503 until it does. The wait is running only when the agent answers.
func TestAgentDeployWaitProbesTheEndpointUntilTheAgentAnswers(t *testing.T) {
	shortenPolls(t)
	shortenUpstreamRetry(t, time.Minute)
	agent := newAgentStub(t, gatewayUnreachable, gatewayUnreachable, agentUp)
	stub := newProductStub(t, waitRoutes(agent))

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "deployed"); got != "2026-12-04T12:00:00Z" {
		t.Errorf("deployed = %q, want the new deployment", got)
	}
	calls := agent.requests()
	if !slices.Equal(calls, []string{"GET /support-agent", "GET /support-agent", "GET /support-agent"}) {
		t.Errorf("the agent was sent %v, want three GETs on its endpoint and no message", calls)
	}
	for i, headers := range agent.headers {
		if headers.Get("X-API-Key") != issuedTestKey || headers.Get("Authorization") != "" {
			t.Errorf("probe %d carried X-API-Key %q and Authorization %q, want the test key alone", i,
				headers.Get("X-API-Key"), headers.Get("Authorization"))
		}
	}
	assertKeyNotShown(t, outcome)
}

func TestAgentDeployWaitThatTheEndpointNeverAnswersSaysAgentManagerReadsRunning(t *testing.T) {
	shortenPolls(t)
	shortenUpstreamRetry(t, time.Minute)
	agent := newAgentStub(t, gatewayUnreachable)
	stub := newProductStub(t, waitRoutes(agent))

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait", "--wait-timeout",
		(200 * time.Millisecond).String()))

	refusal := mustRefuse(t, outcome, "am.wait_timeout", problem.CategoryProductService)
	for _, want := range []string{"reports the agent support-agent running in development",
		"does not answer yet", "503"} {
		if !strings.Contains(refusal.Message, want) {
			t.Errorf("message = %q, want %q", refusal.Message, want)
		}
	}
	if !strings.Contains(refusal.Recovery, "choreo am agent logs support-agent") {
		t.Errorf("recovery = %q, want agent logs", refusal.Recovery)
	}
	if len(agent.requests()) < 2 {
		t.Errorf("the endpoint was probed %d times, want it probed again", len(agent.requests()))
	}
}

// An agent Agent Manager reports no endpoint for has nothing to probe, and
// is running as Agent Manager reads it.
func TestAgentDeployWaitWithNoEndpointEndsAtRunning(t *testing.T) {
	shortenPolls(t)
	routes := deployRoutes()
	noEndpoint := func(lastDeployed, status string) stubRoute {
		return stubRoute{status: http.StatusOK, body: `{"development":{"imageId":"img-1","status":"` + status +
			`","gatewayStatus":"","lastDeployed":"` + lastDeployed + `"}}`}
	}
	before := noEndpoint("2026-12-04T10:10:00Z", "active")
	before.then = []stubRoute{noEndpoint("2026-12-04T10:10:00Z", "active"), noEndpoint("2026-12-04T12:00:00Z", "active")}
	routes[agentAPI+"/deployments"] = before
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	mustSucceed(t, outcome)
	for _, call := range stub.requests() {
		if strings.Contains(call, "api-keys") {
			t.Errorf("a test key was issued for an agent with no endpoint: %s", call)
		}
	}
}

func TestAgentDeployWaitStopsAtAPodThatStaysFailed(t *testing.T) {
	shortenPolls(t)
	shortenFailedSettle(t, 5*time.Millisecond)
	routes := deployRoutes()
	routes[agentAPI+"/deployments"] = stubRoute{status: http.StatusOK,
		body: deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		then: []stubRoute{{status: http.StatusOK, body: deploymentsBody("failed", "DEPLOYED", "2026-12-04T12:00:00Z", "img-1")}}}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait"))

	refusal := mustRefuse(t, outcome, "am.deploy_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Message, "the deployment failed") {
		t.Errorf("message = %q, want the deployment's failure", refusal.Message)
	}
}

func TestAgentDeployWaitThatRunsOutSaysWhereItStands(t *testing.T) {
	shortenPolls(t)
	stub := newProductStub(t, deployRoutes())

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent", "--wait", "--wait-timeout",
		(5 * time.Millisecond).String()))

	refusal := mustRefuse(t, outcome, "am.wait_timeout", problem.CategoryProductService)
	if !strings.Contains(refusal.Recovery, "choreo am agent deployment show support-agent") {
		t.Errorf("recovery = %q, want deployment show", refusal.Recovery)
	}
}

func TestAgentDeployRefusals(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		builds   string
		code     string
		recovery string
	}{
		{"later environment", []string{"--env", "production"}, "", "am.env_not_entry", "--env development"},
		{"no succeeded build", nil, buildsBody(agentBuildJSON("b1", "Failed", "2026-12-04T10:00:00Z", "")),
			"am.no_successful_build", "choreo am agent build run support-agent"},
		{"named build failed", []string{"--build", "b2"}, "", "am.build_not_succeeded", "choreo am agent build list"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			routes := deployRoutes()
			if tc.builds != "" {
				routes[agentAPI+"/builds"] = stubRoute{status: http.StatusOK, body: tc.builds}
			}
			routes[agentAPI+"/builds/b2"] = stubRoute{status: http.StatusOK,
				body: agentBuildJSON("b2", "Failed", "2026-12-04T11:00:00Z", "")}
			stub := newProductStub(t, routes)

			outcome := run(stub.inProject().running("agent", "deploy").with("support-agent").with(tc.args...))

			refusal := mustRefuse(t, outcome, tc.code, problem.CategoryUsage)
			if !strings.Contains(refusal.Recovery, tc.recovery) {
				t.Errorf("recovery = %q, want %q", refusal.Recovery, tc.recovery)
			}
			if sent := stub.sent("POST " + agentAPI + "/deployments"); len(sent) != 0 {
				t.Errorf("the deploy was sent: %v", sent)
			}
		})
	}
}

func TestAgentDeployNeverShowsAConfigurationValue(t *testing.T) {
	routes := deployRoutes()
	routes[agentAPI+"/configurations?environment=development"] = stubRoute{status: http.StatusOK,
		body: `{"configurations":{"env":[{"key":"TOKEN","value":"plain-secret-value","isSensitive":true}],"files":[]}}`}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "deploy").with("support-agent"))

	mustSucceed(t, outcome)
	if strings.Contains(fmt.Sprintf("%+v", outcome.Result), "plain-secret-value") {
		t.Error("a configuration value appears in the command's output")
	}
}

// An environment past the pipeline's start that the agent was never deployed
// to is not-deployed, not deploying: no deploy will ever land there.
func TestDeploymentShowOfAnEnvironmentNeverDeployedToIsNotDeployed(t *testing.T) {
	stub := newProductStub(t, lifecycleRoutes(deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1"))))

	outcome := run(stub.inProject().running("agent", "deployment", "show").with("support-agent", "--env",
		"production"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "state"); got != stateNotDeployed {
		t.Errorf("state = %q, want %q", got, stateNotDeployed)
	}
	next, _ := field(outcome, NextField)
	if strings.Contains(next, "again until it reads running") || !strings.Contains(next, "--env development") {
		t.Errorf("next = %q, want no wait and the pipeline's start named", next)
	}
}
