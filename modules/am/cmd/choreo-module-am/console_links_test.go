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
	"testing"
)

const (
	testConsole = "https://console.example/agent-management"
	agentPage   = testConsole + "/organizations/acme-handle/projects/demo/agents/support-agent"
)

// withConsole is the invocation on a context that knows the AI & Agent Management
// console and the organization's handle.
func (c invocation) withConsole(console, handle string) invocation {
	c.context.ConsoleEndpoint = console
	c.context.OrganizationHandle = handle
	return c
}

func runningDeployment() map[string]stubRoute {
	return lifecycleRoutes(deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
		buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1")))
}

func TestAgentResultsLinkTheAgentsConsolePage(t *testing.T) {
	for _, tc := range []struct {
		name      string
		routes    map[string]stubRoute
		command   []string
		arguments []string
	}{
		{"create", map[string]stubRoute{
			"POST /orgs/acme/projects/demo/agents": {status: http.StatusAccepted, body: supportAgent},
		}, []string{"agent", "create"}, sampleCreate},
		{"show", map[string]stubRoute{
			"/orgs/acme/projects/demo/agents/support-agent": {status: http.StatusOK, body: supportAgent},
		}, []string{"agent", "show"}, []string{"support-agent"}},
		{"deployment show", runningDeployment(), []string{"agent", "deployment", "show"}, []string{"support-agent"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, tc.routes)

			outcome := run(stub.inProject().withConsole(testConsole, "acme-handle").running(tc.command...).with(tc.arguments...))

			mustSucceed(t, outcome)
			if got, _ := field(outcome, ConsoleURLField); got != agentPage {
				t.Errorf("consoleUrl = %q, want %q", got, agentPage)
			}
			assertEndsWithNext(t, outcome)
		})
	}
}

func TestAgentResultsLeaveTheLinksOutWhenTheConsoleOrHandleIsUnknown(t *testing.T) {
	for _, tc := range []struct{ name, console, handle string }{
		{"no console", "", "acme-handle"},
		{"no handle", testConsole, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, runningDeployment())

			outcome := run(stub.inProject().withConsole(tc.console, tc.handle).
				running("agent", "deployment", "show").with("support-agent"))

			mustSucceed(t, outcome)
			for _, name := range []string{ConsoleURLField, TryOutURLField} {
				if got, found := field(outcome, name); found {
					t.Errorf("%s = %q, want it left out", name, got)
				}
			}
		})
	}
}

func TestTryOutURLIsLinkedOnlyWhileTheAgentRuns(t *testing.T) {
	for _, tc := range []struct {
		name        string
		deployments string
		want        string
	}{
		{"running", deploymentsBody("active", "DEPLOYED", "2026-12-04T10:10:00Z", "img-1"),
			agentPage + "/environment/development/tryOut"},
		{"deploying", deploymentsBody("in-progress", "", "", "img-1"), ""},
		{"failed", deploymentsBody("active", "FAILED", "2026-12-04T10:10:00Z", "img-1"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, lifecycleRoutes(tc.deployments,
				buildsBody(agentBuildJSON("b1", "Succeeded", "2026-12-04T10:00:00Z", "img-1"))))

			outcome := run(stub.inProject().withConsole(testConsole, "acme-handle").
				running("agent", "deployment", "show").with("support-agent"))

			mustSucceed(t, outcome)
			got, found := field(outcome, TryOutURLField)
			if got != tc.want || found != (tc.want != "") {
				t.Errorf("tryOutUrl = %q (present %v), want %q", got, found, tc.want)
			}
			if got, _ := field(outcome, ConsoleURLField); got != agentPage {
				t.Errorf("consoleUrl = %q, want it whatever the state", got)
			}
		})
	}
}

func TestConsoleLinksEscapeTheirPathSegments(t *testing.T) {
	stub := newProductStub(t, runningDeployment())
	invocation := stub.inProject().withConsole(testConsole, "acme handle/x")

	outcome := run(invocation.running("agent", "deployment", "show").with("support-agent"))

	mustSucceed(t, outcome)
	want := testConsole + "/organizations/acme%20handle%2Fx/projects/demo/agents/support-agent"
	if got, _ := field(outcome, ConsoleURLField); got != want {
		t.Errorf("consoleUrl = %q, want %q", got, want)
	}
}
