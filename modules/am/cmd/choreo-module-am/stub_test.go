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
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// basePath is the path the Agent Manager API is served under on Choreo Cloud.
// The stub serves it too, so a client that dropped the base path from the
// recorded URL would reach nothing.
const basePath = "/agent-manager-service-agent-manager-api/api/v1"

// observerPath is where the stub serves the observer, beside the API on the
// same server, so one stub answers both hosts a context records.
const observerPath = "/observer"

// testOrganization is the organization the invocation context names.
const testOrganization = "acme"

// stubRoute is one canned answer: the status and the body. A route with
// then answers its own body first and each of then in turn after, repeating
// the last, so a test can script a wait.
type stubRoute struct {
	status int
	body   string
	then   []stubRoute
}

// productStub stands in for Agent Manager and its observer, recording each
// call and the token it was presented with.
type productStub struct {
	*httptest.Server
	mutex     sync.Mutex
	calls     []string
	presented []string
	bodies    map[string][]string
	served    map[string]int
}

// newProductStub answers each route with its canned status and body, and
// anything else with the 404 Agent Manager gives. A route is keyed by its
// path under basePath or observerPath, with the query when one path answers
// more than one, such as "/orgs/acme/projects?limit=50&offset=0", and with
// the method first when one path answers more than one method, such as
// "POST /orgs/acme/llm-providers". The most specific key wins.
func newProductStub(t *testing.T, routes map[string]stubRoute) *productStub {
	t.Helper()
	stub := &productStub{bodies: map[string][]string{}, served: map[string]int{}}
	stub.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stub.mutex.Lock()
		defer stub.mutex.Unlock()
		stub.calls = append(stub.calls, r.Method+" "+r.URL.RequestURI())
		stub.presented = append(stub.presented, r.Header.Get("Authorization"))
		route, found := stubRoute{}, false
		for _, prefix := range []string{basePath, observerPath} {
			if !strings.HasPrefix(r.URL.Path, prefix) {
				continue
			}
			relative := strings.TrimPrefix(r.URL.EscapedPath(), prefix)
			for _, key := range []string{r.Method + " " + relative + "?" + r.URL.RawQuery, r.Method + " " + relative,
				relative + "?" + r.URL.RawQuery, relative} {
				if route, found = routes[key]; found {
					stub.bodies[r.Method+" "+relative] = append(stub.bodies[r.Method+" "+relative], string(body))
					if served := stub.served[key]; served > 0 && len(route.then) > 0 {
						route = route.then[min(served, len(route.then))-1]
					}
					stub.served[key]++
					break
				}
			}
		}
		if !found {
			route = stubRoute{status: http.StatusNotFound,
				body: `{"message":"Resource not found","code":"NOT_FOUND"}`}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(route.status)
		_, _ = w.Write([]byte(route.body))
	}))
	t.Cleanup(stub.Close)
	return stub
}

// endpoint is the product URL a context records for the stub.
func (s *productStub) endpoint() string { return s.URL + basePath }

// observer is the gateway URL a context records for the stub.
func (s *productStub) observer() string { return s.URL + observerPath }

// sent is every body the stub was sent on "METHOD /path".
func (s *productStub) sent(call string) []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.bodies[call]...)
}

// tokens is every Authorization header the stub was presented with.
func (s *productStub) tokens() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.presented...)
}

// requests is every call the stub answered, as "METHOD /path?query".
func (s *productStub) requests() []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return append([]string(nil), s.calls...)
}

// granted is the access the tests' broker grants.
func granted() *testkit.Access { return &testkit.Access{Token: "test-token"} }

// invocation is a command line against a context recording the stub.
type invocation struct {
	command   []string
	arguments []string
	context   module.Context
	access    *testkit.Access
}

// run invokes one command of this module through the contract.
func run(call invocation) testkit.Outcome {
	return testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
		Command:   call.command,
		Arguments: call.arguments,
		Context:   call.context,
		Access:    call.access,
	})
}

// recording is the invocation context for a context that records the stub,
// in testOrganization, with no project.
func (s *productStub) recording() module.Context {
	return module.Context{Name: "wso2cloud", OrganizationID: testOrganization, Endpoint: s.endpoint()}
}

// field is the value of the named field, and whether the result has it.
func field(outcome testkit.Outcome, name string) (string, bool) {
	if outcome.Result == nil {
		return "", false
	}
	for _, candidate := range outcome.Result.Fields {
		if candidate.Name == name {
			return candidate.Value, true
		}
	}
	return "", false
}

// mustSucceed fails the test unless the invocation returned a result.
func mustSucceed(t *testing.T, outcome testkit.Outcome) {
	t.Helper()
	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem != nil {
		t.Fatalf("the command was refused: %s: %s (%s)", outcome.Problem.Code, outcome.Problem.Message,
			outcome.Problem.Recovery)
	}
	if outcome.Result == nil {
		t.Fatal("the command returned no result")
	}
}

// mustRefuse fails the test unless the invocation was refused with code and
// category, and returns the refusal.
func mustRefuse(t *testing.T, outcome testkit.Outcome, code string, category problem.Category) *problem.Problem {
	t.Helper()
	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem == nil {
		t.Fatalf("the command answered %+v, want the refusal %s", outcome.Result, code)
	}
	if outcome.Problem.Code != code || outcome.Problem.Category != category {
		t.Fatalf("refused with %s (%s): %s; want %s (%s)", outcome.Problem.Code, outcome.Problem.Category,
			outcome.Problem.Message, code, category)
	}
	if outcome.Problem.Recovery == "" {
		t.Errorf("the refusal %s names no recovery", code)
	}
	return outcome.Problem
}

// assertBearer fails the test unless every call the stub answered carried the
// brokered token.
func assertBearer(t *testing.T, stub *productStub) {
	t.Helper()
	tokens := stub.tokens()
	if len(tokens) == 0 {
		t.Fatal("the stub was never called")
	}
	for i, presented := range tokens {
		if presented != "Bearer test-token" {
			t.Errorf("call %d presented %q, want the brokered token", i, presented)
		}
	}
}
