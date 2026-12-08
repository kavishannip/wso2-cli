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
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/problem"
)

// supportAgent is the sample's agent as Agent Manager answers it.
const supportAgent = `{"uuid":"a-uuid","name":"support-agent","displayName":"Support Agent",` +
	`"createdAt":"2026-12-04T10:00:00Z","projectName":"demo",` +
	`"provisioning":{"type":"internal","repository":{"url":"https://github.com/wso2/cloud-samples",` +
	`"branch":"master","appPath":"/customer-support-agent/agent"}},` +
	`"agentType":{"type":"agent-api","subType":"chat-api"},` +
	`"build":{"type":"buildpack","buildpack":{"language":"python","languageVersion":"3.11"}}}`

// inProject is the stub's context with demo as its project.
func (s *productStub) inProject() invocation {
	recording := s.recording()
	recording.Project = "demo"
	return invocation{context: recording, access: granted()}
}

func (c invocation) running(command ...string) invocation {
	c.command = command
	return c
}

func (c invocation) with(arguments ...string) invocation {
	c.arguments = append(c.arguments, arguments...)
	return c
}

func TestAgentListShowsTheAgentsOfTheContextsProject(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects/demo/agents": {status: http.StatusOK,
			body: `{"agents":[` + supportAgent + `],"total":1,"limit":100,"offset":0}`},
	})

	outcome := run(stub.inProject().running("agent", "list"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != AgentsSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, AgentsSchema)
	}
	want := []string{"support-agent", "chat", "python 3.11", "/customer-support-agent/agent", "2026-12-04T10:00:00Z"}
	if len(outcome.Result.Rows) != 1 || !slices.Equal(outcome.Result.Rows[0].Values, want) {
		t.Errorf("rows = %v, want [%v]", outcome.Result.Rows, want)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestAgentListWithNoProjectIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"agent", "list"}, context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.project_required", problem.CategoryUsage)
	if !strings.Contains(refusal.Recovery, "choreo project use") {
		t.Errorf("recovery = %q, want the shell's project selection", refusal.Recovery)
	}
	if len(stub.requests()) != 0 {
		t.Errorf("the stub was called: %v", stub.requests())
	}
}

func TestAgentListProjectFlagWinsOverTheContexts(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects/other/agents": {status: http.StatusOK, body: `{"agents":[],"total":0}`},
	})

	outcome := run(stub.inProject().running("agent", "list").with("--project", "other"))

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent create <name> --project other") {
		t.Errorf("next = %q, want agent create in the named project", next)
	}
}

func TestAgentShowReportsItsSourceAndPointsAtItsDeployment(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects/demo/agents/support-agent": {status: http.StatusOK, body: supportAgent},
	})

	outcome := run(stub.inProject().running("agent", "show").with("support-agent"))

	mustSucceed(t, outcome)
	for name, want := range map[string]string{
		"interface": "chat", "repo": "https://github.com/wso2/cloud-samples", "branch": "master",
		"path": "/customer-support-agent/agent", "project": "demo",
	} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent deployment show support-agent") {
		t.Errorf("next = %q, want deployment show", next)
	}
}

func TestAgentShowOfAnUnknownAgentNamesTheListing(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "show").with("nope"))

	refusal := mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am agent list --project demo") {
		t.Errorf("recovery = %q, want agent list", refusal.Recovery)
	}
}

// sampleCreate is the sample's agent create command line.
var sampleCreate = []string{"support-agent", "--repo", "https://github.com/wso2/cloud-samples", "--branch",
	"master", "--path", "customer-support-agent/agent", "--language", "python", "--language-version", "3.11",
	"--run-command", "python main.py"}

func TestAgentCreateSendsTheConsolesPlatformHostedBody(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"POST /orgs/acme/projects/demo/agents": {status: http.StatusAccepted, body: supportAgent},
	})

	outcome := run(stub.inProject().running("agent", "create").with(sampleCreate...).
		with("--env-var", "LOG_LEVEL=info"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != AgentCreatedSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, AgentCreatedSchema)
	}
	if got, _ := field(outcome, "state"); got != stateBuilding {
		t.Errorf("state = %q, want building", got)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent deployment show support-agent") {
		t.Errorf("next = %q, want deployment show", next)
	}
	sent := stub.sent("POST /orgs/acme/projects/demo/agents")
	if len(sent) != 1 {
		t.Fatalf("sent %d creates, want 1", len(sent))
	}
	var body struct {
		Name         string `json:"name"`
		DisplayName  string `json:"displayName"`
		Provisioning struct {
			Type       string `json:"type"`
			Repository struct {
				URL, Branch, AppPath string
				SecretRef            *string `json:"secretRef"`
			} `json:"repository"`
		} `json:"provisioning"`
		AgentType      map[string]string `json:"agentType"`
		Build          map[string]any    `json:"build"`
		InputInterface map[string]any    `json:"inputInterface"`
		Configurations struct {
			Env []map[string]any `json:"env"`
		} `json:"configurations"`
	}
	if err := json.Unmarshal([]byte(sent[0]), &body); err != nil {
		t.Fatalf("the create body is not JSON: %v", err)
	}
	repository := body.Provisioning.Repository
	if body.Name != "support-agent" || body.DisplayName != "support-agent" || body.Provisioning.Type != "internal" ||
		repository.AppPath != "/customer-support-agent/agent" || repository.Branch != "master" ||
		repository.SecretRef != nil {
		t.Errorf("create body = %s", sent[0])
	}
	if body.AgentType["type"] != "agent-api" || body.AgentType["subType"] != "chat-api" {
		t.Errorf("agentType = %v, want the chat interface", body.AgentType)
	}
	if len(body.InputInterface) != 1 || body.InputInterface["type"] != "HTTP" {
		t.Errorf("inputInterface = %v, want HTTP with the platform's default port", body.InputInterface)
	}
	buildpack, _ := body.Build["buildpack"].(map[string]any)
	if body.Build["type"] != "buildpack" || buildpack["language"] != "python" || buildpack["languageVersion"] != "3.11" ||
		buildpack["runCommand"] != "python main.py" {
		t.Errorf("build = %v", body.Build)
	}
	if len(body.Configurations.Env) != 1 || body.Configurations.Env[0]["key"] != "LOG_LEVEL" ||
		body.Configurations.Env[0]["isSensitive"] != false {
		t.Errorf("env = %v, want LOG_LEVEL, not sensitive", body.Configurations.Env)
	}
}

func TestAgentCreateOfATakenNameIsRefused(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"POST /orgs/acme/projects/demo/agents": {status: http.StatusConflict,
			body: `{"message":"agent already exists","code":"CONFLICT"}`},
	})

	outcome := run(stub.inProject().running("agent", "create").with(sampleCreate...))

	refusal := mustRefuse(t, outcome, "am.agent_exists", problem.CategoryConflict)
	if !strings.Contains(refusal.Recovery, "choreo am agent list --project demo") {
		t.Errorf("recovery = %q, want agent list", refusal.Recovery)
	}
}

func TestAgentCreateWhoseEnvironmentHasNoGatewayIsNotATakenName(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"POST /orgs/acme/projects/demo/agents": {status: http.StatusConflict,
			body: `{"message":"no ingress gateway","code":"ENVIRONMENT_HAS_NO_GATEWAY"}`},
	})

	outcome := run(stub.inProject().running("agent", "create").with(sampleCreate...))

	refusal := mustRefuse(t, outcome, "am.call_failed", problem.CategoryUsage)
	if !strings.Contains(refusal.Message, "no ingress gateway") {
		t.Errorf("message = %q, want the product's words", refusal.Message)
	}
}

func TestAgentCreateRefusalsAskNothingOfTheProduct(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra []string
		code  string
	}{
		{"malformed env var", []string{"--env-var", "NOT A PAIR"}, "am.invalid_env_var"},
		{"env var key", []string{"--env-var", "1BAD=hidden-value"}, "am.invalid_env_var"},
		{"unknown interface", []string{"--interface", "grpc"}, "am.invalid_argument"},
		{"custom without a port", []string{"--interface", "custom"}, "am.invalid_argument"},
		{"no run command", []string{"--run-command", " "}, "am.invalid_argument"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub := newProductStub(t, nil)

			outcome := run(stub.inProject().running("agent", "create").with(sampleCreate...).with(tc.extra...))

			refusal := mustRefuse(t, outcome, tc.code, problem.CategoryUsage)
			if strings.Contains(refusal.Message+refusal.Recovery, "hidden-value") {
				t.Errorf("the refusal echoes the variable's value: %s", refusal.Message)
			}
			if len(stub.requests()) != 0 {
				t.Errorf("the stub was called: %v", stub.requests())
			}
		})
	}
}

func TestAgentCreateOfACustomInterfaceSendsItsPortAndBasePath(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"POST /orgs/acme/projects/demo/agents": {status: http.StatusAccepted, body: supportAgent},
	})

	outcome := run(stub.inProject().running("agent", "create").with(sampleCreate...).
		with("--interface", "custom", "--port", "9090", "--base-path", "/api"))

	mustSucceed(t, outcome)
	var body struct {
		AgentType      map[string]string `json:"agentType"`
		InputInterface map[string]any    `json:"inputInterface"`
	}
	_ = json.Unmarshal([]byte(stub.sent("POST /orgs/acme/projects/demo/agents")[0]), &body)
	if body.AgentType["subType"] != "custom-api" || body.InputInterface["port"] != float64(9090) ||
		body.InputInterface["basePath"] != "/api" {
		t.Errorf("agentType = %v, inputInterface = %v", body.AgentType, body.InputInterface)
	}
}
