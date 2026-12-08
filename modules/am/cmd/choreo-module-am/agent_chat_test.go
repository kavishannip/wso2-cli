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
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// issuedTestKey is the test API key the stub issues. No output may carry it.
const issuedTestKey = "amp-test-key-do-not-print"

// agentStub stands in for a deployed agent behind its gateway, answering its
// endpoint and /chat under it with its scripted answers in turn, and
// recording each request and message.
type agentStub struct {
	*httptest.Server
	mutex    sync.Mutex
	calls    []string
	headers  []http.Header
	messages []map[string]any
}

// requests is every call the agent stub answered, as "METHOD /path".
func (s *agentStub) requests() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.calls...)
}

// gatewayUnreachable is what the agent's gateway answers while the agent's
// pod is not up, as dev answered it during a redeploy.
var gatewayUnreachable = stubRoute{status: http.StatusServiceUnavailable,
	body: "upstream connect error or disconnect/reset before headers. reset reason: remote connection failure"}

func newAgentStub(t *testing.T, answers ...stubRoute) *agentStub {
	t.Helper()
	stub := &agentStub{}
	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stub.mutex.Lock()
		defer stub.mutex.Unlock()
		var message map[string]any
		_ = json.Unmarshal(body, &message)
		stub.calls = append(stub.calls, r.Method+" "+r.URL.Path)
		stub.headers = append(stub.headers, r.Header.Clone())
		stub.messages = append(stub.messages, message)
		answer := answers[min(len(stub.messages), len(answers))-1]
		if r.URL.Path != "/support-agent/chat" && r.URL.Path != "/support-agent" {
			answer = stubRoute{status: http.StatusNotFound, body: `{"detail":"Not Found"}`}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(answer.status)
		_, _ = w.Write([]byte(answer.body))
	}))
	t.Cleanup(stub.Close)
	return stub
}

// chatRoutes are the calls chat makes to Agent Manager, with the agent
// running in development at the agent stub.
func chatRoutes(agentURL, agentBody string) map[string]stubRoute {
	return map[string]stubRoute{
		agentAPI: {status: http.StatusOK, body: agentBody},
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
		agentAPI + "/deployments": {status: http.StatusOK, body: fmt.Sprintf(
			`{"development":{"imageId":"img","status":"active","gatewayStatus":"DEPLOYED",`+
				`"lastDeployed":"2026-12-04T10:00:00Z","endpoints":[{"name":"chat","url":%q,"visibility":"Public"}]}}`,
			agentURL+"/support-agent")},
		"POST " + agentAPI + "/environments/development/api-keys/test": {status: http.StatusOK,
			body: `{"status":"success","keyId":"k","apiKey":"` + issuedTestKey + `","expiresAt":"2026-12-04T10:10:00Z",` +
				`"gatewayConnected":true}`},
	}
}

// assertKeyNotShown fails the test if any field, row or refusal carries the
// issued test key.
func assertKeyNotShown(t *testing.T, outcome testkit.Outcome) {
	t.Helper()
	encoded, _ := json.Marshal(outcome.Result)
	if strings.Contains(string(encoded), issuedTestKey) {
		t.Errorf("the result shows the test API key: %s", encoded)
	}
	if outcome.Problem != nil && strings.Contains(outcome.Problem.Message+outcome.Problem.Recovery, issuedTestKey) {
		t.Errorf("the refusal shows the test API key: %+v", outcome.Problem)
	}
}

func TestChatSendsTheMessageWithTheTestKeyAndShowsTheReply(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusOK,
		body: `{"response":"Yes, size M is in stock.","session_id":"s-1"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "In stock?",
		"--session", "s-1"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != ChatSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, ChatSchema)
	}
	for name, want := range map[string]string{"agent": "support-agent", "environment": "development",
		"endpoint": agent.URL + "/support-agent/chat", "session": "s-1", "reply": "Yes, size M is in stock."} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "--session s-1") {
		t.Errorf("next = %q, want the same chat with --session s-1", next)
	}
	if len(agent.headers) != 1 {
		t.Fatalf("the agent got %d messages, want 1", len(agent.headers))
	}
	if got := agent.headers[0].Get("X-API-Key"); got != issuedTestKey {
		t.Errorf("X-API-Key = %q, want the issued test key", got)
	}
	if got := agent.headers[0].Get("Authorization"); got != "" {
		t.Errorf("the agent was sent the platform token: %q", got)
	}
	if got := agent.messages[0]; got["message"] != "In stock?" || got["session_id"] != "s-1" || got["context"] == nil {
		t.Errorf("message = %v, want {session_id, message, context}", got)
	}
	assertKeyNotShown(t, outcome)
	assertBearer(t, stub)
}

func TestChatStartsANewSessionWhenNoneIsNamed(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusOK, body: `{"response":"Hi"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	mustSucceed(t, outcome)
	session, _ := field(outcome, "session")
	if len(session) != 32 || agent.messages[0]["session_id"] != session {
		t.Errorf("session = %q, sent %v; want one new id, sent and shown", session, agent.messages[0]["session_id"])
	}
}

func TestChatSendsOnceMoreWhenTheGatewayHasNotLoadedTheKey(t *testing.T) {
	shortenKeyPropagation(t)
	agent := newAgentStub(t, stubRoute{status: http.StatusUnauthorized, body: `{"message":"Unauthorized"}`},
		stubRoute{status: http.StatusOK, body: `{"response":"Hi","session_id":"s-2"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	mustSucceed(t, outcome)
	if len(agent.messages) != 2 {
		t.Errorf("the agent got %d messages, want the retry", len(agent.messages))
	}
	if got, _ := field(outcome, "session"); got != "s-2" {
		t.Errorf("session = %q, want the agent's s-2", got)
	}
}

func TestChatRefusesAKeyTheGatewayNeverAccepts(t *testing.T) {
	shortenKeyPropagation(t)
	agent := newAgentStub(t, stubRoute{status: http.StatusUnauthorized,
		body: `{"error":"Unauthorized","message":"Valid API key required"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Recovery, "did not accept the test API key") {
		t.Errorf("recovery = %q, want the key's propagation named", refusal.Recovery)
	}
	if len(agent.messages) < 2 {
		t.Errorf("the agent got %d messages, want retries with the same key", len(agent.messages))
	}
	for i, headers := range agent.headers {
		if headers.Get("X-API-Key") != issuedTestKey {
			t.Errorf("message %d carried another key", i)
		}
	}
	if issued := len(stub.sent("POST " + agentAPI + "/environments/development/api-keys/test")); issued != 1 {
		t.Errorf("%d test keys were issued, want one for the whole wait", issued)
	}
	assertKeyNotShown(t, outcome)
}

// shortenKeyPropagation makes a chat's wait for its test key immediate and
// short.
func shortenKeyPropagation(t *testing.T) {
	t.Helper()
	delay, window := keyPropagationDelay, keyPropagationWindow
	keyPropagationDelay, keyPropagationWindow = time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { keyPropagationDelay, keyPropagationWindow = delay, window })
}

// shortenUpstreamRetry makes the wait for the gateway to reach the agent
// immediate and short.
func shortenUpstreamRetry(t *testing.T, window time.Duration) {
	t.Helper()
	delay, previous := upstreamRetryDelay, upstreamRetryWindow
	upstreamRetryDelay, upstreamRetryWindow = time.Millisecond, window
	t.Cleanup(func() { upstreamRetryDelay, upstreamRetryWindow = delay, previous })
}

// Right after a redeploy the gateway answers 503 until the new pod starts,
// which on dev was two minutes after Agent Manager read running.
func TestChatSendsAgainWhileTheGatewayCannotReachTheAgent(t *testing.T) {
	shortenUpstreamRetry(t, time.Minute)
	agent := newAgentStub(t, gatewayUnreachable, gatewayUnreachable,
		stubRoute{status: http.StatusOK, body: `{"response":"Hi","session_id":"s-3"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	mustSucceed(t, outcome)
	if len(agent.messages) != 3 {
		t.Errorf("the agent got %d messages, want two sent again", len(agent.messages))
	}
	if got, _ := field(outcome, "reply"); got != "Hi" {
		t.Errorf("reply = %q, want Hi", got)
	}
	if issued := len(stub.sent("POST " + agentAPI + "/environments/development/api-keys/test")); issued != 1 {
		t.Errorf("%d test keys were issued, want one", issued)
	}
}

func TestChatStopsSendingWhenTheGatewayNeverReachesTheAgent(t *testing.T) {
	shortenUpstreamRetry(t, 20*time.Millisecond)
	agent := newAgentStub(t, gatewayUnreachable)
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Message, "503") {
		t.Errorf("message = %q, want the gateway's 503", refusal.Message)
	}
	if !strings.Contains(refusal.Recovery, "could not reach the agent") {
		t.Errorf("recovery = %q, want the gateway's wait named", refusal.Recovery)
	}
}

// Only the gateway's own word that the agent is not there is waited out: what
// the agent itself answers, a failure included, is its reply.
func TestChatDoesNotSendAgainWhenTheAgentItselfFails(t *testing.T) {
	shortenUpstreamRetry(t, time.Minute)
	for name, answer := range map[string]stubRoute{
		"500":           {status: http.StatusInternalServerError, body: `{"detail":"agent invocation failed"}`},
		"503 from JSON": {status: http.StatusServiceUnavailable, body: `{"detail":"model provider unavailable"}`},
	} {
		t.Run(name, func(t *testing.T) {
			agent := newAgentStub(t, answer, stubRoute{status: http.StatusOK, body: `{"response":"Hi"}`})
			stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

			outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

			_ = mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
			if len(agent.messages) != 1 {
				t.Errorf("the agent got %d messages, want one", len(agent.messages))
			}
		})
	}
}

func TestChatQuotesTheAgentsRefusal(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusInternalServerError,
		body: `{"detail":"agent invocation failed"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
	if !strings.Contains(refusal.Message, "500") || !strings.Contains(refusal.Message, "agent invocation failed") {
		t.Errorf("message = %q, want the status and the agent's words", refusal.Message)
	}
	if !strings.Contains(refusal.Recovery, "choreo am agent logs support-agent") {
		t.Errorf("recovery = %q, want agent logs", refusal.Recovery)
	}
	assertKeyNotShown(t, outcome)
}

func TestChatRedactsTheKeyFromAnEchoedRefusal(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusBadRequest,
		body: `{"detail":"bad header X-API-Key: ` + issuedTestKey + `"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
	assertKeyNotShown(t, outcome)
}

func TestChatRefusesAnAgentThatIsNotAChatAgent(t *testing.T) {
	custom := strings.Replace(supportAgent, `"chat-api"`, `"custom-api"`, 1)
	stub := newProductStub(t, chatRoutes("https://unused.example", custom))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.not_chat_agent", problem.CategoryUsage)
	if !strings.Contains(refusal.Recovery, "choreo am agent deployment show support-agent") {
		t.Errorf("recovery = %q, want deployment show", refusal.Recovery)
	}
	for _, call := range stub.requests() {
		if strings.Contains(call, "api-keys") {
			t.Errorf("a test key was issued for an agent that cannot chat: %s", call)
		}
	}
}

func TestChatRefusesAnAgentThatIsNotRunning(t *testing.T) {
	routes := chatRoutes("https://unused.example", supportAgent)
	routes[agentAPI+"/deployments"] = stubRoute{status: http.StatusOK,
		body: deploymentsBody("failed", "DEPLOYING", "2026-12-04T10:00:00Z", "img")}
	stub := newProductStub(t, routes)

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.agent_not_running", problem.CategoryUsage)
	if !strings.Contains(refusal.Message, "failed") {
		t.Errorf("message = %q, want the state", refusal.Message)
	}
	if !strings.Contains(refusal.Recovery, "choreo am agent deployment show support-agent") {
		t.Errorf("recovery = %q, want deployment show", refusal.Recovery)
	}
}

func TestChatRefusesAnEmptyMessage(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "  "))

	mustRefuse(t, outcome, "am.invalid_argument", problem.CategoryUsage)
	if len(stub.requests()) != 0 {
		t.Errorf("the stub was called: %v", stub.requests())
	}
}

func TestChatShowsAnUnshapedAnswerAsItCame(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusOK, body: `{"answer":"Hi"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "reply"); got != `{"answer":"Hi"}` {
		t.Errorf("reply = %q, want the answer as it came", got)
	}
}

func TestAgentLogsReadsTheObserverForTheEntryEnvironment(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI: {status: http.StatusOK, body: supportAgent},
		"/orgs/acme/projects/demo/deployment-pipeline": {status: http.StatusOK, body: demoPipeline},
		"/api/v1/logs": {status: http.StatusOK,
			body: `{"logs":[{"timestamp":"t3","log":"three\n","logLevel":"ERROR"},` +
				`{"timestamp":"t2","log":"two","logLevel":"INFO"}],"totalCount":5}`},
	})
	invocation := stub.inProject()
	invocation.context.GatewayEndpoint = stub.observer()

	outcome := run(invocation.running("agent", "logs").with("support-agent", "--tail", "2", "--since", "15m"))

	mustSucceed(t, outcome)
	if outcome.Result.Schema != AgentLogsSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, AgentLogsSchema)
	}
	if got, _ := field(outcome, "log"); got != "t2 two\nt3 three" {
		t.Errorf("log = %q, want the newest two, oldest first", got)
	}
	if got, _ := field(outcome, "lines"); got != "2 of 5" {
		t.Errorf("lines = %q, want 2 of 5", got)
	}
	var query url.Values
	for _, call := range stub.requests() {
		if rest, found := strings.CutPrefix(call, "GET "+observerPath+"/api/v1/logs?"); found {
			query, _ = url.ParseQuery(rest)
		}
	}
	for name, want := range map[string]string{"organization": "acme", "project": "demo", "agent": "support-agent",
		"environment": "development", "limit": "2", "sortOrder": "desc"} {
		if got := query.Get(name); got != want {
			t.Errorf("observer %s = %q, want %q", name, got, want)
		}
	}
	if query.Get("startTime") == "" || query.Get("endTime") == "" {
		t.Errorf("observer query %v names no time window", query)
	}
	assertBearer(t, stub)
}

func TestAgentLogsWithNoLinesSaysWhereToLook(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI:       {status: http.StatusOK, body: supportAgent},
		"/api/v1/logs": {status: http.StatusOK, body: `{"logs":[],"totalCount":0}`},
	})
	invocation := stub.inProject()
	invocation.context.GatewayEndpoint = stub.observer()

	outcome := run(invocation.running("agent", "logs").with("support-agent", "--env", "development"))

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent deployment show support-agent") {
		t.Errorf("next = %q, want deployment show", next)
	}
}

func TestAgentLogsWithoutAnObserverIsRefusedBeforeAnyCall(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(stub.inProject().running("agent", "logs").with("support-agent"))

	mustRefuse(t, outcome, "am.observability_not_recorded", problem.CategoryUsage)
	if len(stub.requests()) != 0 {
		t.Errorf("the stub was called: %v", stub.requests())
	}
}

func TestAgentLogsRefusesAWindowTheObserverWouldNot(t *testing.T) {
	for _, since := range []string{"15 minutes", "0s", "400h"} {
		t.Run(since, func(t *testing.T) {
			stub := newProductStub(t, nil)
			invocation := stub.inProject()
			invocation.context.GatewayEndpoint = stub.observer()

			outcome := run(invocation.running("agent", "logs").with("support-agent", "--since", since))

			mustRefuse(t, outcome, "am.invalid_argument", problem.CategoryUsage)
		})
	}
}

// The next chat goes to the environment this one went to.
func TestChatNextKeepsTheEnvironment(t *testing.T) {
	agent := newAgentStub(t, stubRoute{status: http.StatusOK, body: `{"response":"Hi","session_id":"s-1"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello",
		"--env", "development"))

	mustSucceed(t, outcome)
	if next, _ := field(outcome, NextField); !strings.Contains(next, "--env development") {
		t.Errorf("next = %q, want --env development", next)
	}
}

// A 504 from the gateway means the agent got the message and was slow to
// answer: sending it again could have the agent handle it twice.
func TestChatDoesNotSendAgainWhenTheAgentWasSlowToAnswer(t *testing.T) {
	shortenUpstreamRetry(t, time.Minute)
	agent := newAgentStub(t, stubRoute{status: http.StatusGatewayTimeout, body: "upstream request timeout"},
		stubRoute{status: http.StatusOK, body: `{"response":"Hi","session_id":"s-3"}`})
	stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

	outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello"))

	refusal := mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
	if len(agent.messages) != 1 {
		t.Errorf("the agent got %d messages, want the one, not sent again", len(agent.messages))
	}
	if !strings.Contains(refusal.Recovery, "choreo am agent logs support-agent") {
		t.Errorf("recovery = %q, want the logs before sending again", refusal.Recovery)
	}
}

// Both next steps of logs stay in the environment it read.
func TestAgentLogsNextKeepsTheEnvironment(t *testing.T) {
	for name, logs := range map[string]string{
		"lines":    `{"logs":[{"timestamp":"t1","log":"one"}],"totalCount":1}`,
		"no lines": `{"logs":[],"totalCount":0}`,
	} {
		stub := newProductStub(t, map[string]stubRoute{
			agentAPI:       {status: http.StatusOK, body: supportAgent},
			"/api/v1/logs": {status: http.StatusOK, body: logs},
		})
		invocation := stub.inProject()
		invocation.context.GatewayEndpoint = stub.observer()

		outcome := run(invocation.running("agent", "logs").with("support-agent", "--env", "production"))

		mustSucceed(t, outcome)
		if next, _ := field(outcome, NextField); !strings.Contains(next, "--env production") {
			t.Errorf("%s: next = %q, want --env production", name, next)
		}
	}
}

// A --tail at or past the observer's limit still reads the newest lines.
func TestAgentLogsWithALargeTailReadsTheNewestLines(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		agentAPI:       {status: http.StatusOK, body: supportAgent},
		"/api/v1/logs": {status: http.StatusOK, body: `{"logs":[],"totalCount":0}`},
	})
	invocation := stub.inProject()
	invocation.context.GatewayEndpoint = stub.observer()

	outcome := run(invocation.running("agent", "logs").with("support-agent", "--env", "development",
		"--tail", "5000"))

	mustSucceed(t, outcome)
	var query url.Values
	for _, call := range stub.requests() {
		if rest, found := strings.CutPrefix(call, "GET "+observerPath+"/api/v1/logs?"); found {
			query, _ = url.ParseQuery(rest)
		}
	}
	if query.Get("sortOrder") != "desc" || query.Get("limit") != strconv.Itoa(logsQueryLimit) {
		t.Errorf("observer query = %v, want the newest %d lines", query, logsQueryLimit)
	}
}

// Every command a chat refusal names reads the environment and project the
// chat went to, not where the pipeline starts.
func TestChatRefusalsNameTheChatsEnvironmentAndProject(t *testing.T) {
	scope := " --project demo --env development"
	for name, answers := range map[string][]stubRoute{
		"slow agent":            {{status: http.StatusGatewayTimeout, body: "upstream request timeout"}},
		"gateway never reached": {gatewayUnreachable},
		"key never accepted":    {{status: http.StatusUnauthorized, body: `{"message":"Invalid API key"}`}},
		"agent's own refusal":   {{status: http.StatusBadRequest, body: `{"detail":"bad message"}`}},
	} {
		t.Run(name, func(t *testing.T) {
			shortenUpstreamRetry(t, 20*time.Millisecond)
			shortenKeyPropagation(t)
			agent := newAgentStub(t, answers...)
			stub := newProductStub(t, chatRoutes(agent.URL, supportAgent))

			outcome := run(stub.inProject().running("agent", "chat").with("support-agent", "--message", "Hello",
				"--env", "development"))

			refusal := mustRefuse(t, outcome, "am.chat_failed", problem.CategoryProductService)
			for _, command := range []string{"choreo am agent logs support-agent", "choreo am agent deployment show support-agent"} {
				if strings.Contains(refusal.Recovery, command) && !strings.Contains(refusal.Recovery, command+scope) {
					t.Errorf("recovery = %q, want %q to carry%s", refusal.Recovery, command, scope)
				}
			}
		})
	}
}
