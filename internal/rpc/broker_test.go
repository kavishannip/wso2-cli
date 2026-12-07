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

package rpc

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/protocol"
	"github.com/wso2/wso2-cli/sdk/protocol/contractv1"
)

var grantedUntil = time.Date(2026, time.July, 27, 10, 2, 0, 0, time.UTC)

// recordingBroker answers with a fixed outcome and records what it was asked.
type recordingBroker struct {
	grant     auth.Grant
	denial    error
	requested []auth.Request
}

func (b *recordingBroker) Acquire(request auth.Request) (auth.Grant, error) {
	b.requested = append(b.requested, request)
	if b.denial != nil {
		return auth.Grant{}, b.denial
	}
	return b.grant, nil
}

// accessRequest is the message a module sends to ask for access.
func accessRequest() *contractv1.Envelope {
	return &contractv1.Envelope{
		InvocationId:  testInvocationID,
		CorrelationId: "acquire-1",
		Message: &contractv1.Envelope_AcquireAccess{AcquireAccess: &contractv1.AcquireAccess{
			Audience: "reference-status",
			Scopes:   []string{"reference:status:read"},
		}},
	}
}

// runBrokered drives a session with a broker against a fixed module stream.
func runBrokered(t *testing.T, broker Broker, fromModule *bytes.Buffer) (Outcome, []*contractv1.Envelope, error) {
	t.Helper()
	var toModule bytes.Buffer
	session := testSession()
	session.Broker = broker
	outcome, err := session.Run(&toModule, fromModule, statusInvocation())
	return outcome, shellMessages(t, &toModule), err
}

func TestAnAccessRequestIsAnsweredWithTheBrokersGrant(t *testing.T) {
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}

	outcome, written, err := runBrokered(t, broker, moduleStream(t, conformingHello(), accessRequest(), statusResult()))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if outcome.Result.Schema != "reference.status/v1" {
		t.Errorf("the module's result did not survive the broker exchange: %+v", outcome.Result)
	}
	want := auth.Request{Audience: "reference-status", Scopes: []string{"reference:status:read"}}
	if !reflect.DeepEqual(broker.requested, []auth.Request{want}) {
		t.Fatalf("the broker was asked for %+v, want %+v", broker.requested, []auth.Request{want})
	}

	answer := lastAccessAnswer(t, written)
	granted := answer.GetAccessGranted()
	if granted == nil {
		t.Fatalf("the shell answered with %v, want a grant", answer.GetMessage())
	}
	if granted.GetToken() != "fixture-token" {
		t.Errorf("the shell granted token %q, want the broker's token", granted.GetToken())
	}
	if granted.GetExpiresAtUnix() != grantedUntil.Unix() {
		t.Errorf("the grant expires at %d, want %d", granted.GetExpiresAtUnix(), grantedUntil.Unix())
	}
	if answer.GetInvocationId() != testInvocationID {
		t.Errorf("the answer carries invocation %q, want %q", answer.GetInvocationId(), testInvocationID)
	}
	if answer.GetCorrelationId() != "acquire-1" {
		t.Errorf("the answer carries correlation %q, want the request's", answer.GetCorrelationId())
	}
}

func TestADeniedRequestIsAnsweredWithTheShellsProblem(t *testing.T) {
	denial := problem.New(problem.CategoryAuthPolicy, "auth.audience_not_declared",
		"the module asked for access its installation does not declare").
		WithRecovery("Reinstall the module.")
	broker := &recordingBroker{denial: denial}

	_, written, err := runBrokered(t, broker, moduleStream(t, conformingHello(), accessRequest(), statusResult()))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	answer := lastAccessAnswer(t, written)
	refused := answer.GetAccessDenied()
	if refused == nil {
		t.Fatalf("the shell answered with %v, want a denial", answer.GetMessage())
	}
	if got := refused.GetProblem(); got.GetCode() != denial.Code || got.GetCategory() != string(denial.Category) {
		t.Errorf("the denial arrived as %s/%s, want %s/%s",
			got.GetCategory(), got.GetCode(), denial.Category, denial.Code)
	}
	if refused.GetProblem().GetRecovery() != denial.Recovery {
		t.Errorf("the denial carries recovery %q, want %q",
			refused.GetProblem().GetRecovery(), denial.Recovery)
	}
	if answer.GetCorrelationId() != "acquire-1" {
		t.Errorf("the answer carries correlation %q, want the request's", answer.GetCorrelationId())
	}
}

func TestGuidanceTheModuleMayNotSeeReachesTheUserAnyway(t *testing.T) {
	// A denial can only tell a user what to do by naming where the credential
	// comes from, which is exactly what a module must not learn. The module is
	// sent the narrower refusal, and the shell reports its own when the module
	// returns that refusal as its outcome.
	const guidance = "Set CHOREO_REFERENCE_DEV_CREDENTIAL to the credential for this context."
	sent := problem.New(problem.CategoryAuthPolicy, "auth.credential_unavailable",
		"the credential source the \"reference-local\" context names is not set").
		WithRecovery("Set the credential source this context names, then retry the command.")
	broker := &recordingBroker{denial: auth.Denial{Problem: sent, Guidance: guidance}}

	outcome, written, err := runBrokered(t, broker,
		moduleStream(t, conformingHello(), accessRequest(), returnedProblem(sent)))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	refused := lastAccessAnswer(t, written).GetAccessDenied().GetProblem()
	if strings.Contains(refused.GetRecovery(), "CHOREO_REFERENCE_DEV_CREDENTIAL") {
		t.Errorf("the module was told where the credential comes from: %q", refused.GetRecovery())
	}
	if outcome.Problem == nil {
		t.Fatal("a denied invocation returned no problem")
	}
	if outcome.Problem.Recovery != guidance {
		t.Errorf("the user is told %q, want the shell's own guidance %q",
			outcome.Problem.Recovery, guidance)
	}
}

func TestAProblemTheShellNeverIssuedIsReportedAsTheModuleWroteIt(t *testing.T) {
	// Only a refusal this invocation actually issued is replaced, so a module
	// cannot borrow the shell's voice by returning a problem code it invented.
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}
	invented := problem.New(problem.CategoryAuthPolicy, "auth.credential_unavailable",
		"a message the module wrote").WithRecovery("Guidance the module wrote.")

	outcome, _, err := runBrokered(t, broker,
		moduleStream(t, conformingHello(), accessRequest(), returnedProblem(invented)))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if outcome.Problem == nil {
		t.Fatal("the module's problem did not reach the shell")
	}
	if *outcome.Problem != invented {
		t.Errorf("the problem arrived as %+v, want it as the module wrote it %+v", *outcome.Problem, invented)
	}
}

func TestAnUncorrelatedAccessRequestIsRefused(t *testing.T) {
	// A request that names no exchange cannot be answered: the module could
	// not tell this answer from any other.
	uncorrelated := accessRequest()
	uncorrelated.CorrelationId = ""
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}

	_, _, err := runBrokered(t, broker, moduleStream(t, conformingHello(), uncorrelated, statusResult()))

	if err == nil {
		t.Fatal("the shell answered an access request that named no exchange")
	}
	if len(broker.requested) != 0 {
		t.Errorf("the broker was consulted %d times for an uncorrelated request", len(broker.requested))
	}
}

func TestAnUntypedBrokerFailureStillDeniesAccess(t *testing.T) {
	// Whatever went wrong inside the shell, the module gets one typed answer:
	// an invocation that cannot be authorized is refused, never granted.
	broker := &recordingBroker{denial: errUnexpected{}}

	_, written, err := runBrokered(t, broker, moduleStream(t, conformingHello(), accessRequest(), statusResult()))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	refused := lastAccessAnswer(t, written).GetAccessDenied()
	if refused == nil {
		t.Fatal("an unexpected broker failure did not deny access")
	}
	if refused.GetProblem().GetCategory() != string(problem.CategoryAuthPolicy) {
		t.Errorf("the denial is in the %q class, want %q",
			refused.GetProblem().GetCategory(), problem.CategoryAuthPolicy)
	}
}

func TestAShellWithNoBrokerDeniesAccessRatherThanIgnoringIt(t *testing.T) {
	_, written, err := runBrokered(t, nil, moduleStream(t, conformingHello(), accessRequest(), statusResult()))

	if err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if lastAccessAnswer(t, written).GetAccessDenied() == nil {
		t.Fatal("a shell that brokered no access left the request unanswered or granted it")
	}
}

func TestAnAccessRequestBoundToAnotherInvocationIsRefused(t *testing.T) {
	// Every post-handshake message is bound to one invocation, and an access
	// request is no exception.
	foreign := accessRequest()
	foreign.InvocationId = "another-invocation"
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}

	_, _, err := runBrokered(t, broker, moduleStream(t, conformingHello(), foreign, statusResult()))

	if err == nil {
		t.Fatal("the shell answered an access request for another invocation")
	}
	if len(broker.requested) != 0 {
		t.Errorf("the broker was consulted %d times for a foreign invocation", len(broker.requested))
	}
}

// returnedProblem is a module ending the invocation with a typed problem.
func returnedProblem(failure problem.Problem) *contractv1.Envelope {
	return &contractv1.Envelope{
		InvocationId: testInvocationID,
		Message:      &contractv1.Envelope_Problem{Problem: protocol.EncodeProblem(failure)},
	}
}

// lastAccessAnswer returns the shell's answer to the module's access request.
func lastAccessAnswer(t *testing.T, written []*contractv1.Envelope) *contractv1.Envelope {
	t.Helper()
	for _, envelope := range written {
		if envelope.GetAccessGranted() != nil || envelope.GetAccessDenied() != nil {
			return envelope
		}
	}
	t.Fatal("the shell never answered the module's access request")
	return nil
}

// errUnexpected is a failure that is not a typed problem.
type errUnexpected struct{}

func (errUnexpected) Error() string { return "the broker failed unexpectedly" }

func TestTheRecordAnAccessRequestNamesReachesTheBroker(t *testing.T) {
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}
	request := accessRequest()
	request.GetAcquireAccess().Record = "gateway"
	if _, _, err := runBrokered(t, broker, moduleStream(t, conformingHello(), request, statusResult())); err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if len(broker.requested) != 1 || broker.requested[0].Record != "gateway" {
		t.Fatalf("the broker was asked for %+v, want the gateway record", broker.requested)
	}
}

func TestTheResourceAnAccessRequestNamesReachesTheBroker(t *testing.T) {
	broker := &recordingBroker{grant: auth.Grant{Token: "fixture-token", ExpiresAt: grantedUntil}}
	request := accessRequest()
	request.GetAcquireAccess().Record = "api"
	request.GetAcquireAccess().Resource = "https://gw.example/hello"
	if _, _, err := runBrokered(t, broker, moduleStream(t, conformingHello(), request, statusResult())); err != nil {
		t.Fatalf("Run returned %v", err)
	}
	if len(broker.requested) != 1 || broker.requested[0].Resource != "https://gw.example/hello" {
		t.Fatalf("the broker was asked for %+v, want the resource it named", broker.requested)
	}
}

func TestTheProjectReachesTheModuleWithTheInvocation(t *testing.T) {
	var toModule bytes.Buffer
	invocation := statusInvocation()
	invocation.Context.Project = "orders"
	if _, err := testSession().Run(&toModule, moduleStream(t, conformingHello(), statusResult()), invocation); err != nil {
		t.Fatalf("Run returned %v", err)
	}
	var invoked *contractv1.Invoke
	for _, envelope := range shellMessages(t, &toModule) {
		if envelope.GetInvoke() != nil {
			invoked = envelope.GetInvoke()
		}
	}
	if invoked == nil || invoked.GetContext().GetProject() != "orders" {
		t.Fatalf("the invoke carried %+v, want the project", invoked.GetContext())
	}
}

func TestTheConsoleAndOrganizationHandleReachTheModuleWithTheInvocation(t *testing.T) {
	var toModule bytes.Buffer
	invocation := statusInvocation()
	invocation.Context.ConsoleEndpoint = "https://console.example/agents"
	invocation.Context.OrganizationHandle = "acme-corp"
	if _, err := testSession().Run(&toModule, moduleStream(t, conformingHello(), statusResult()), invocation); err != nil {
		t.Fatalf("Run returned %v", err)
	}
	var invoked *contractv1.Invoke
	for _, envelope := range shellMessages(t, &toModule) {
		if envelope.GetInvoke() != nil {
			invoked = envelope.GetInvoke()
		}
	}
	if invoked == nil || invoked.GetContext().GetConsoleEndpoint() != "https://console.example/agents" ||
		invoked.GetContext().GetOrganizationHandle() != "acme-corp" {
		t.Fatalf("the invoke carried %+v, want the console and the organization handle", invoked.GetContext())
	}
}

func TestTheGatewayEndpointReachesTheModuleWithTheInvocation(t *testing.T) {
	var toModule bytes.Buffer
	session := testSession()
	invocation := statusInvocation()
	invocation.Context.GatewayEndpoint = "https://gw.example"
	if _, err := session.Run(&toModule, moduleStream(t, conformingHello(), statusResult()), invocation); err != nil {
		t.Fatalf("Run returned %v", err)
	}
	var invoked *contractv1.Invoke
	for _, envelope := range shellMessages(t, &toModule) {
		if envelope.GetInvoke() != nil {
			invoked = envelope.GetInvoke()
		}
	}
	if invoked == nil || invoked.GetContext().GetGatewayEndpoint() != "https://gw.example" {
		t.Fatalf("the invoke carried %+v, want the gateway endpoint", invoked.GetContext())
	}
}
