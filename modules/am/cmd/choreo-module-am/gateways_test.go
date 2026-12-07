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
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/problem"
)

// threeGateways are a development egress gateway, a production one, and a
// development ingress gateway, which hosts no provider.
const threeGateways = `{"gateways":[` +
	`{"uuid":"g-dev","name":"dev-egress","gatewayType":"EGRESS","status":"ACTIVE","environments":[{"name":"development"}]},` +
	`{"uuid":"g-prod","name":"prod-egress","gatewayType":"BOTH","status":"ACTIVE","environments":[{"name":"production"}]},` +
	`{"uuid":"g-in","name":"dev-ingress","gatewayType":"INGRESS","status":"ACTIVE","environments":[{"name":"development"}]}` +
	`],"total":3,"limit":100,"offset":0}`

// onePipeline promotes development to production, so development is the
// lowest environment.
const onePipeline = `{"deploymentPipelines":[{"name":"default","promotionPaths":[` +
	`{"sourceEnvironmentRef":"development","targetEnvironmentRefs":[{"name":"production"}]}]}],"total":1}`

func TestGatewayListShowsEveryPage(t *testing.T) {
	var first []string
	for i := range pageSize {
		first = append(first, fmt.Sprintf(`{"uuid":"u%d","name":"gw-%d","gatewayType":"EGRESS","status":"ACTIVE"}`, i, i))
	}
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/gateways?limit=100&offset=0": {status: http.StatusOK,
			body: `{"gateways":[` + strings.Join(first, ",") + `],"total":101}`},
		"/orgs/acme/gateways?limit=100&offset=100": {status: http.StatusOK,
			body: `{"gateways":[{"uuid":"last","name":"gw-last","gatewayType":"BOTH","status":"ACTIVE",` +
				`"environments":[{"name":"development"},{"name":"production"}]}],"total":101}`},
	})

	outcome := run(invocation{command: []string{"gateway", "list"}, context: stub.recording(), access: granted()})

	mustSucceed(t, outcome)
	if outcome.Result.Schema != GatewaysSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, GatewaysSchema)
	}
	if got, _ := field(outcome, "count"); got != "101" {
		t.Errorf("count = %q, want both pages", got)
	}
	last := outcome.Result.Rows[len(outcome.Result.Rows)-1]
	if strings.Join(last.Values, "|") != "gw-last|BOTH|development, production|ACTIVE|last" {
		t.Errorf("last row = %v", last)
	}
	assertEndsWithNext(t, outcome)
	assertBearer(t, stub)
}

func TestGatewayShowPointsAnEgressGatewayAtProviderCreate(t *testing.T) {
	stub := newProductStub(t, map[string]stubRoute{
		"/orgs/acme/gateways/dev-egress": {status: http.StatusOK, body: `{"uuid":"g-dev","name":"dev-egress",` +
			`"gatewayType":"EGRESS","status":"ACTIVE","environments":[{"name":"development"}]}`},
		"/orgs/acme/gateways/dev-ingress": {status: http.StatusOK, body: `{"uuid":"g-in","name":"dev-ingress",` +
			`"gatewayType":"INGRESS","status":"ACTIVE","environments":[{"name":"development"}]}`},
	})

	egress := run(invocation{command: []string{"gateway", "show"}, arguments: []string{"dev-egress"},
		context: stub.recording(), access: granted()})
	ingress := run(invocation{command: []string{"gateway", "show"}, arguments: []string{"dev-ingress"},
		context: stub.recording(), access: granted()})

	mustSucceed(t, egress)
	for name, want := range map[string]string{"name": "dev-egress", "id": "g-dev", "type": "EGRESS",
		"environments": "development", "status": "ACTIVE"} {
		if got, _ := field(egress, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if next, _ := field(egress, NextField); !strings.Contains(next, "llm-provider create") ||
		!strings.Contains(next, "--gateway dev-egress") {
		t.Errorf("next = %q, want provider create on this gateway", next)
	}
	mustSucceed(t, ingress)
	if next, _ := field(ingress, NextField); !strings.Contains(next, "hosts no LLM provider") {
		t.Errorf("next = %q, want it to say an ingress gateway hosts no provider", next)
	}
}

func TestGatewayShowOfAnUnknownGatewayIsRefused(t *testing.T) {
	stub := newProductStub(t, nil)

	outcome := run(invocation{command: []string{"gateway", "show"}, arguments: []string{"nope"},
		context: stub.recording(), access: granted()})

	refusal := mustRefuse(t, outcome, "am.not_found", problem.CategoryNotFound)
	if !strings.Contains(refusal.Recovery, "choreo am gateway list") {
		t.Errorf("recovery = %q, want the gateway listing", refusal.Recovery)
	}
}

func TestGatewayShowWithoutANameIsRefused(t *testing.T) {
	outcome := run(invocation{command: []string{"gateway", "show"}})

	_ = mustRefuse(t, outcome, "am.invalid_argument", problem.CategoryUsage)
}
