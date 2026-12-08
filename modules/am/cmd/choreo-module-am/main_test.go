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
	"slices"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// accessDeniedWith is a testkit access that refuses every request with
// denial.
func accessDeniedWith(denial problem.Problem) *testkit.Access { return &testkit.Access{Deny: &denial} }

func TestStatusReportsAReachableProductAndPointsAtTheProjects(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects?limit=1": {status: http.StatusOK, body: onePage},
	})
	recording := stub.recording()
	recording.GatewayEndpoint = stub.observer()

	outcome := run(invocation{command: []string{"status"}, context: recording, access: granted()})

	mustSucceed(t, outcome)
	if outcome.Result.Schema != StatusSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, StatusSchema)
	}
	var names []string
	for _, f := range outcome.Result.Fields {
		names = append(names, f.Name)
	}
	if want := []string{"endpoint", "organization", "project", "observer", "reachable", NextField}; !slices.Equal(names,
		want) {
		t.Errorf("fields = %v, want %v", names, want)
	}
	for name, want := range map[string]string{"endpoint": stub.endpoint(), "organization": testOrganization,
		"project": "-", "observer": stub.observer(), "reachable": "yes"} {
		if got, _ := field(outcome, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo project use <project>") {
		t.Errorf("next = %q, want the shell's project selection", next)
	}
	if calls := stub.requests(); !slices.Equal(calls, []string{"GET " + basePath + "/orgs/acme/projects?limit=1"}) {
		t.Errorf("calls = %v, want one cheap project read", calls)
	}
	assertBearer(t, stub)
}

func TestStatusWithAContextProjectPointsAtIt(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects": {status: http.StatusOK, body: onePage},
	})
	recording := stub.recording()
	recording.Project = "support"

	outcome := run(invocation{command: []string{"status"}, context: recording, access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "observer"); got != "not recorded" {
		t.Errorf("observer = %q, want it reported as not recorded", got)
	}
	if got, _ := field(outcome, "project"); got != "support" {
		t.Errorf("project = %q, want the context's", got)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo am agent list") ||
		!strings.Contains(next, "support") {
		t.Errorf("next = %q, want the agents of the context's project", next)
	}
}

func TestStatusWithoutTheProductRecordedAnswersAndSaysHowToRecordIt(t *testing.T) {
	outcome := run(invocation{command: []string{"status"}})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "reachable"); got != "not checked" {
		t.Errorf("reachable = %q, want not checked", got)
	}
	if next, _ := field(outcome, NextField); !strings.Contains(next, "choreo login") {
		t.Errorf("next = %q, want the Cloud login", next)
	}
}

func TestStatusOfAnUnreachableProductIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)
	recording := stub.recording()
	stub.Close()

	outcome := run(invocation{command: []string{"status"}, context: recording, access: granted()})

	_ = mustRefuse(t, outcome, "am.unreachable", problem.CategoryUnreachable)
}

func TestStatusMapsEachRefusalKeepingTheProductsWords(t *testing.T) {
	for _, tc := range []struct {
		status   int
		code     string
		category problem.Category
	}{
		{http.StatusUnauthorized, "am.not_authorized", problem.CategoryAuthPolicy},
		{http.StatusForbidden, "am.not_authorized", problem.CategoryAuthPolicy},
		{http.StatusBadRequest, "am.call_failed", problem.CategoryUsage},
		{http.StatusNotFound, "am.not_found", problem.CategoryNotFound},
		{http.StatusInternalServerError, "am.product_failed", problem.CategoryProductService},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			stub := newProductStub(t, map[string]stubRoute{
				"/orgs/acme/projects": {status: tc.status, body: `{"message":"said by the product","code":"X"}`},
			})

			outcome := run(invocation{command: []string{"status"}, context: stub.recording(), access: granted()})

			refusal := mustRefuse(t, outcome, tc.code, tc.category)
			if !strings.Contains(refusal.Message, "said by the product") {
				t.Errorf("message = %q, want the product's own words", refusal.Message)
			}
		})
	}
}

// A 404 from status means the recorded URL is off. Recording the product
// again cannot fix it: a login leaves an existing record alone, product add
// refuses one without --replace, and remove refuses the login product, which
// am is on a fresh Cloud context. The recovery replaces the record.
func TestStatusNotFoundSaysHowToReplaceTheRecordedURL(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/projects": {status: http.StatusNotFound, body: `{"message":"no such route"}`},
	})

	outcome := run(invocation{command: []string{"status"}, context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
	for _, want := range []string{"choreo context show", "choreo context product add am --replace --url"} {
		if !strings.Contains(refusal.Recovery, want) {
			t.Errorf("recovery = %q, want it to name %q", refusal.Recovery, want)
		}
	}
	if strings.Contains(refusal.Recovery, "product remove") {
		t.Errorf("recovery = %q, want no remove: the login product cannot be removed", refusal.Recovery)
	}
	if refusal.Recovery == recordProductRecovery {
		t.Errorf("recovery = %q, want one for a recorded product", refusal.Recovery)
	}
}

func TestStatusSendsDefaultWhenTheContextNamesNoOrganization(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{"/orgs/default/projects": {status: http.StatusOK, body: onePage}})
	recording := stub.recording()
	recording.OrganizationID = ""

	outcome := run(invocation{command: []string{"status"}, context: recording, access: granted()})

	mustSucceed(t, outcome)
	if got, _ := field(outcome, "organization"); got != "the signed-in one" {
		t.Errorf("organization = %q, want the signed-in one", got)
	}
}

func TestStatusPassesTheShellsDenialThrough(t *testing.T) {
	stub := newProductStub(t, nil)
	denial := problem.New(problem.CategoryAuthPolicy, "auth.login_required", "not signed in").
		WithRecovery("Run choreo login.")

	outcome := run(invocation{command: []string{"status"}, context: stub.recording(),
		access: accessDeniedWith(denial)})

	_ = mustRefuse(t, outcome, "auth.login_required", problem.CategoryAuthPolicy)
	if len(stub.requests()) != 0 {
		t.Errorf("the stub was called: %v", stub.requests())
	}
}

// onePage is a project listing of one project, as Agent Manager answers
// limit=1.
const onePage = `{"projects":[{"uuid":"7f1c","name":"support","displayName":"Support",` +
	`"createdAt":"2026-12-01T10:00:00Z"}],"total":3,"limit":1,"offset":0}`

// An unknown command has to be refused by the module rather than answered, so
// the shell can tell a typo from a command that failed.
func TestAnUnknownCommandIsRefused(t *testing.T) {
	outcome := run(invocation{command: []string{"nosuchcommand"}})

	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem == nil {
		t.Fatalf("an unknown command was answered with %v", outcome.Result)
	}
}

// The tree this module serves is what the shell parses a command line against
// before the module is launched.
func TestTheCommandTreeIsDeclared(t *testing.T) {
	declared := commands().Declare()
	if len(declared.Commands) == 0 {
		t.Fatal("the module declares no commands")
	}
}

// assertEndsWithNext pins the rule every result of this module follows: the
// last field says what a user most likely runs next.
func assertEndsWithNext(t *testing.T, outcome testkit.Outcome) {
	t.Helper()
	if outcome.Result == nil || len(outcome.Result.Fields) == 0 {
		t.Fatal("no result to check")
	}
	last := outcome.Result.Fields[len(outcome.Result.Fields)-1]
	if last.Name != NextField || last.Value == "" {
		t.Errorf("the result does not end with a next step: %+v", outcome.Result.Fields)
	}
}
