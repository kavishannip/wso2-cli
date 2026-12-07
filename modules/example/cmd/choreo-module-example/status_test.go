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
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

const (
	fixtureToken = "wso2-development-token.fixture"
	invocationID = "invocation-7f2a"
)

// serviceCall is what the module sent to the status service.
type serviceCall struct {
	method        string
	path          string
	authorization string
	invocation    string
}

// statusService answers as the local status service would, recording the call.
func statusService(t *testing.T, status int, body string) (*httptest.Server, *serviceCall) {
	t.Helper()
	seen := &serviceCall{}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		seen.method = request.Method
		seen.path = request.URL.Path
		seen.authorization = request.Header.Get("Authorization")
		seen.invocation = request.Header.Get(invocationHeader)
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(status)
		_, _ = writer.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, seen
}

const operational = `{"organization":"example-org","service":"example",` +
	`"status":"operational","checkedAt":"2026-07-27T10:00:00Z"}`

// runStatus invokes the module's status command against an endpoint.
func runCall(t *testing.T, endpoint string, access *testkit.Access) testkit.Outcome {
	t.Helper()
	// The whole tree is served, as the shell serves it, so the test exercises
	// the routing the module actually ships rather than one handler in
	// isolation.
	return testkit.Run(t.Context(), moduleOptions(), commandTree().Commands(),
		testkit.Invocation{
			Command:      []string{"call"},
			InvocationID: invocationID,
			Context: module.Context{
				Name:           "example-local",
				OrganizationID: "example-org",
				Endpoint:       endpoint,
			},
			Access: access,
		})
}

func granted() *testkit.Access {
	return &testkit.Access{Token: fixtureToken, ExpiresAt: time.Now().Add(2 * time.Minute)}
}

func TestCallReachesTheServiceWithTheBrokeredAccessOnly(t *testing.T) {
	service, seen := statusService(t, http.StatusOK, operational)

	outcome := runCall(t, service.URL, granted())

	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem != nil {
		t.Fatalf("the module returned a problem: %+v", *outcome.Problem)
	}
	if len(outcome.AccessRequests) != 1 {
		t.Fatalf("the module made %d access requests, want 1", len(outcome.AccessRequests))
	}
	asked := outcome.AccessRequests[0]
	if asked.Audience != StatusAudience {
		t.Errorf("the module asked for audience %q, want %q", asked.Audience, StatusAudience)
	}
	if len(asked.Scopes) != 1 || asked.Scopes[0] != StatusScope {
		t.Errorf("the module asked for scopes %v, want [%s]", asked.Scopes, StatusScope)
	}
	if seen.method != http.MethodGet {
		t.Errorf("the module called the service with %s, want a read", seen.method)
	}
	if seen.authorization != "Bearer "+fixtureToken {
		t.Errorf("the module presented %q, want the brokered token", seen.authorization)
	}
	if seen.invocation != invocationID {
		t.Errorf("the module named invocation %q, want %q", seen.invocation, invocationID)
	}
}

func TestCallReturnsTheServicesAnswerAsSemanticFields(t *testing.T) {
	service, _ := statusService(t, http.StatusOK, operational)

	outcome := runCall(t, service.URL, granted())

	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Result == nil {
		t.Fatalf("the module returned no result: %+v", outcome.Problem)
	}
	if outcome.Result.Schema != StatusSchema {
		t.Errorf("result schema is %q, want %q", outcome.Result.Schema, StatusSchema)
	}
	want := []struct{ name, value string }{
		{"organization", "example-org"},
		{"service", "example"},
		{"status", "operational"},
		{"checkedAt", "2026-07-27T10:00:00Z"},
	}
	if len(outcome.Result.Fields) != len(want) {
		t.Fatalf("the result carries %d fields, want %d", len(outcome.Result.Fields), len(want))
	}
	for index, field := range want {
		got := outcome.Result.Fields[index]
		if got.Name != field.name || got.Value != field.value {
			t.Errorf("field %d is %s=%q, want %s=%q", index, got.Name, got.Value, field.name, field.value)
		}
	}
}

func TestADeniedRequestEndsTheCommandWithTheShellsDenial(t *testing.T) {
	// The module adds nothing to a refusal that is the shell's to make.
	service, seen := statusService(t, http.StatusOK, operational)
	denial := problem.New(problem.CategoryAuthPolicy, "auth.credential_unavailable",
		"the credential source the \"example-local\" context names is not set").
		WithRecovery("Set CHOREO_REFERENCE_DEV_CREDENTIAL to the credential for this context.")

	outcome := runCall(t, service.URL, &testkit.Access{Deny: &denial})

	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem == nil {
		t.Fatal("a denied invocation returned no problem")
	}
	if *outcome.Problem != denial {
		t.Errorf("the module returned %+v, want the shell's denial %+v", *outcome.Problem, denial)
	}
	if seen.method != "" {
		t.Error("the module called the status service without access")
	}
}

func TestAFailingServiceBecomesAProductServiceProblem(t *testing.T) {
	service, _ := statusService(t, http.StatusInternalServerError,
		`{"code":"status_service.unavailable","message":"the service cannot read its status"}`)

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryProductService {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryProductService)
	}
	if failure.Code != "example.status_unavailable" {
		t.Errorf("code is %q, want example.status_unavailable", failure.Code)
	}
}

func TestAServiceThatRefusesTheAccessBecomesADistinctProblem(t *testing.T) {
	// The shell granted access and the service would not take it. That is the
	// service's answer, not shell policy, so it is reported apart from a
	// broker denial.
	service, _ := statusService(t, http.StatusForbidden,
		`{"code":"status_service.access_not_accepted","message":"not for this organization"}`)

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryProductService {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryProductService)
	}
	if failure.Code != "example.status_access_rejected" {
		t.Errorf("code is %q, want example.status_access_rejected", failure.Code)
	}
}

func TestAnUnreachableServiceBecomesAProductServiceProblem(t *testing.T) {
	service, _ := statusService(t, http.StatusOK, operational)
	// The service is stopped before the call, so the endpoint is well formed
	// and nothing is listening on it.
	endpoint := service.URL
	service.Close()

	outcome := runCall(t, endpoint, granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryProductService {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryProductService)
	}
	if failure.Recovery == "" {
		t.Error("an unreachable service offers no recovery guidance")
	}
}

func TestANotServedEndpointBecomesADistinctProblem(t *testing.T) {
	// The host answered and does not serve the path: retrying cannot change
	// that, so this must be reported apart from a service that merely failed.
	service, _ := statusService(t, http.StatusNotFound, "")

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryProductService {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryProductService)
	}
	if failure.Code != "example.status_not_served" {
		t.Errorf("code is %q, want example.status_not_served", failure.Code)
	}
	if !strings.Contains(failure.Recovery, "Retrying will not change this answer.") {
		t.Errorf("recovery %q does not say retrying is futile", failure.Recovery)
	}
}

func TestAServiceThatAnswersWithSomethingUnreadableBecomesAProductServiceProblem(t *testing.T) {
	service, _ := statusService(t, http.StatusOK, "not json")

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryProductService {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryProductService)
	}
	if failure.Code != "example.status_unavailable" {
		t.Errorf("code is %q, want example.status_unavailable", failure.Code)
	}
	if strings.Contains(failure.Recovery, "Retry the command.") {
		t.Errorf("an unreadable answer offers retry as recovery: %q", failure.Recovery)
	}
}

func TestAServiceThatAnswersWithoutAStatusBecomesAProductServiceProblem(t *testing.T) {
	service, _ := statusService(t, http.StatusOK, `{"organization":"example-org","service":"example"}`)

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if failure.Code != "example.status_unavailable" {
		t.Errorf("code is %q, want example.status_unavailable", failure.Code)
	}
}

func TestAContextWithNoEndpointCannotBeCalled(t *testing.T) {
	outcome := runCall(t, "", granted())

	failure := terminalProblem(t, outcome)
	if failure.Category != problem.CategoryUsage {
		t.Errorf("category is %q, want %q", failure.Category, problem.CategoryUsage)
	}
	if failure.Recovery == "" {
		t.Error("a context with no endpoint offers no recovery guidance")
	}
}

func TestNoFailureRepeatsTheAccessMaterial(t *testing.T) {
	// A problem is rendered verbatim by the shell, so nothing that could be
	// mistaken for access material may reach one.
	service, _ := statusService(t, http.StatusForbidden, `{"code":"status_service.access_not_accepted"}`)

	outcome := runCall(t, service.URL, granted())

	failure := terminalProblem(t, outcome)
	if strings.Contains(failure.Message+failure.Recovery, fixtureToken) {
		t.Fatalf("a problem repeats the access material: %+v", failure)
	}
}

func terminalProblem(t *testing.T, outcome testkit.Outcome) problem.Problem {
	t.Helper()
	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem == nil {
		t.Fatalf("the module returned no problem: %+v", outcome.Result)
	}
	if outcome.Problem.Message == "" || outcome.Problem.Code == "" {
		t.Errorf("the problem %+v is not reportable", *outcome.Problem)
	}
	return *outcome.Problem
}

// runReport invokes "choreo example status", the self-contained command.
//
// No endpoint is configured, because the command must not need one: proving it
// answers with the context deliberately naming no service is the point (#147).
func runReport(t *testing.T, access *testkit.Access) testkit.Outcome {
	t.Helper()
	return testkit.Run(t.Context(), moduleOptions(), commandTree().Commands(),
		testkit.Invocation{
			Command:      []string{"status"},
			InvocationID: invocationID,
			Context: module.Context{
				Name:           "example-local",
				OrganizationID: "example-org",
			},
			Access: access,
		})
}

func fieldsOf(t *testing.T, outcome testkit.Outcome) map[string]string {
	t.Helper()
	if outcome.Err != nil {
		t.Fatalf("the invocation failed: %v", outcome.Err)
	}
	if outcome.Problem != nil {
		t.Fatalf("the module returned a problem: %+v", *outcome.Problem)
	}
	if outcome.Result == nil {
		t.Fatal("the module returned no result")
	}
	values := make(map[string]string, len(outcome.Result.Fields))
	for _, field := range outcome.Result.Fields {
		values[field.Name] = field.Value
	}
	return values
}

func TestStatusReportsGrantedAccessWithoutCallingAnything(t *testing.T) {
	// No service is started. A command that needed one could not pass this.
	fields := fieldsOf(t, runReport(t, granted()))

	if fields["access"] != "granted" {
		t.Errorf("access = %q, want %q", fields["access"], "granted")
	}
	if fields["audience"] != StatusAudience {
		t.Errorf("audience = %q, want %q", fields["audience"], StatusAudience)
	}
	if fields["scopes"] != StatusScope {
		t.Errorf("scopes = %q, want %q", fields["scopes"], StatusScope)
	}
	if fields["context"] != "example-local" {
		t.Errorf("the report does not carry the invocation's context: %+v", fields)
	}
}

func TestStatusReportsARefusalAsAResultRatherThanAFailure(t *testing.T) {
	// The one command in the shell that answers "no" with exit 0, because
	// whether the broker granted anything is the question it exists to answer.
	// choreo example call keeps the ordinary auth exit class.
	fields := fieldsOf(t, runReport(t, nil))

	if fields["access"] != "refused" {
		t.Errorf("access = %q, want %q", fields["access"], "refused")
	}
	if fields["reason"] == "" {
		t.Error("a refusal carries no reason")
	}
	if fields["audience"] != "" || fields["scopes"] != "" {
		t.Errorf("a refusal claims granted access: %+v", fields)
	}
}

func TestStatusReportsARefusalWhoseErrorIsNotTheShellsTypedProblem(t *testing.T) {
	// Access.Acquire returns a plain error, not a problem.Problem, when the
	// context is already done: this is the one path that exercises status's
	// fallback branch, which reports err.Error() verbatim because there is no
	// typed problem to relay.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	outcome := testkit.Run(ctx, moduleOptions(), commandTree().Commands(),
		testkit.Invocation{
			Command:      []string{"status"},
			InvocationID: invocationID,
			Context: module.Context{
				Name:           "example-local",
				OrganizationID: "example-org",
			},
			Access: granted(),
		})

	fields := fieldsOf(t, outcome)
	if fields["access"] != "refused" {
		t.Errorf("access = %q, want %q", fields["access"], "refused")
	}
	if fields["reason"] == "" {
		t.Error("a refusal carries no reason")
	}
}

func TestStatusReportsAnUnselectedContextAsNone(t *testing.T) {
	// A shell with no contexts configured invokes the module with an empty
	// context name. The report renders "(none)" — a marker no creatable
	// context can be named, since the shell only accepts names of lower-case
	// letters, digits and hyphens — rather than a blank cell or an invented
	// name the user could try to select and be refused.
	outcome := testkit.Run(t.Context(), moduleOptions(), commandTree().Commands(),
		testkit.Invocation{
			Command:      []string{"status"},
			InvocationID: invocationID,
			Context:      module.Context{},
		})

	fields := fieldsOf(t, outcome)
	if fields["context"] != "(none)" {
		t.Errorf("context = %q, want %q", fields["context"], "(none)")
	}
}

func TestTheStatusReportNeverCarriesTheAccessMaterial(t *testing.T) {
	// The token is what the module holds and what a reader must never see. It
	// is checked here as well as on the failure paths, because this command
	// reports the access itself and is the likeliest place to leak it.
	for _, field := range fieldsOf(t, runReport(t, granted())) {
		if strings.Contains(field, fixtureToken) {
			t.Fatalf("the report repeats the access material: %q", field)
		}
	}
}
