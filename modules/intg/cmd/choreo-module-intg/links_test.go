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
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/testkit"
)

// The sample's shape: products-mcp calls products-api, both in the project
// shop, whose pipeline starts at development.

const shopLinks = `{"kind":"ballerina","sourceDefined":false,
  "endpointLinks":{"wso2/products_mcp:productsApiUrl":"shop/products-api/rest",
                   "wso2/products_mcp:legacyUrl":"shop/old-api/rest",
                   "wso2/products_mcp:otherUrl":"elsewhere/x/y"},
  "environments":[{"name":"development","linksNeedDeploy":false},{"name":"production","linksNeedDeploy":false}]}`

const shopConnectable = `[
  {"project":"shop","component":"products-api","endpoint":"rest","displayName":"Products REST","scope":"project",
   "environments":[{"name":"development","connectable":true},
                   {"name":"production","connectable":false,"reason":"not_deployed","detail":"not deployed there"}]},
  {"project":"shop","component":"orders-api","endpoint":"rest","displayName":"","scope":"project",
   "environments":[{"name":"development","connectable":true}]},
  {"project":"billing","component":"invoices","endpoint":"rest","scope":"organization","environments":[]}]`

// shopBuilds lists products-mcp's builds newest first: the newest failed, the
// one before it succeeded.
const shopBuilds = `{"items":[{"name":"products-mcp-b3","status":"Failed"},
  {"name":"products-mcp-b2","status":"Succeeded","image":"registry.example/products-mcp:b2"}]}`

// linkRoutes answers the reads every link command makes, with extra added.
func linkRoutes(extra map[string]stubRoute) map[string]stubRoute {
	routes := map[string]stubRoute{
		"/components/products-mcp/links":                 {status: http.StatusOK, body: shopLinks},
		"/components/products-mcp/connectable-endpoints": {status: http.StatusOK, body: shopConnectable},
		"/projects/shop":                                 {status: http.StatusOK, body: `{"id":"shop","defaultDeploymentPipelineId":"default"}`},
		"/projects/shop/components":                      {status: http.StatusOK, body: `{"items":[{"projectId":"shop","id":"products-mcp","name":"products-mcp"}]}`},
		"/deploymentpipelines/default":                   {status: http.StatusOK, body: `{"promotionPaths":[{"sourceEnvironment":"development","targetEnvironments":["production"]}]}`},
		"/components/products-mcp/builds":                {status: http.StatusOK, body: shopBuilds},
	}
	for path, route := range extra {
		routes[path] = route
	}
	return routes
}

func runLink(action string, arguments ...string) func(endpoint string) testkit.Outcome {
	return func(endpoint string) testkit.Outcome {
		return run([]string{"integration", "link", action}, append(arguments, "--project", "shop"), endpoint,
			&testkit.Access{Token: "t"})
	}
}

// --- link list --------------------------------------------------------------

func TestLinkListReportsEachEndpointWithWhatIsLinkedToIt(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(nil))

	outcome := runLink("list", "products-mcp")(stub.endpoint())

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("link list failed: %v %v", outcome.Err, outcome.Problem)
	}
	if outcome.Result.Schema != LinksSchema {
		t.Errorf("schema = %q, want %q", outcome.Result.Schema, LinksSchema)
	}
	assertColumns(t, outcome, "integration", "endpoint", "name", "configurable", "unavailable")
	// Another project's endpoint is not a link, so it is not offered; a link
	// to an endpoint no longer offered still shows, and one to another
	// project's endpoint does not.
	if len(outcome.Result.Rows) != 3 {
		t.Fatalf("rows = %v, want 3", outcome.Result.Rows)
	}
	assertRow(t, outcome, 0, "orders-api|rest|-|-|-")
	assertRow(t, outcome, 1, "products-api|rest|Products REST|wso2.products_mcp.productsApiUrl|production: not deployed there")
	assertRow(t, outcome, 2, "old-api|rest|-|wso2.products_mcp.legacyUrl|no longer offered")
	if field(outcome, "editable") != "yes" || field(outcome, "needsDeploy") != "no" {
		t.Errorf("editable = %q, needsDeploy = %q, want yes and no", field(outcome, "editable"), field(outcome, "needsDeploy"))
	}
	if next := field(outcome, NextField); !strings.Contains(next,
		"link create products-mcp --configurable <key> --endpoint orders-api/rest") {
		t.Errorf("next = %q, want it to name link create with the unlinked endpoint", next)
	}
	if stub.query != "projectName=shop" {
		t.Errorf("query = %q, want projectName=shop", stub.query)
	}
}

func TestLinkListNamesTheDeployWhenTheLinksAreNotYetRunning(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"/components/products-mcp/links": {status: http.StatusOK, body: `{"kind":"ballerina",
		  "endpointLinks":{"wso2/products_mcp:productsApiUrl":"shop/products-api/rest"},
		  "environments":[{"name":"development","linksNeedDeploy":true}]}`},
	}))

	outcome := runLink("list", "products-mcp")(stub.endpoint())

	if field(outcome, "needsDeploy") != "yes, in development" {
		t.Errorf("needsDeploy = %q", field(outcome, "needsDeploy"))
	}
	if next := field(outcome, NextField); !strings.Contains(next, "choreo intg integration deploy products-mcp --env development --build products-mcp-b2.") {
		t.Errorf("next = %q, want the deploy of the newest succeeded build", next)
	}
}

func TestLinkListRefusesAMicroIntegratorIntegration(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"/components/products-mcp/links": {status: http.StatusOK, body: `{"kind":"mi","env":{}}`},
	}))

	outcome := runLink("list", "products-mcp")(stub.endpoint())

	assertProblem(t, outcome, "intg.link_not_supported", problem.CategoryUsage)
}

// --- link create ------------------------------------------------------------

func TestLinkCreateWritesTheSamplesLinkAndNamesTheDeploy(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"next_deploy"}`},
	}))

	// The endpoint part is left out: products-api has one endpoint.
	outcome := runLink("create", "products-mcp", "--configurable", "wso2.products_mcp.productsApiUrl",
		"--endpoint", "products-api")(stub.endpoint())

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("link create failed: %v %v", outcome.Err, outcome.Problem)
	}
	// The builds are read after the write, to name the one to deploy.
	if stub.write != "PUT "+basePath+"/components/products-mcp/link?projectName=shop" {
		t.Fatalf("last write = %s, want the link write", stub.write)
	}
	var sent map[string]string
	if err := json.Unmarshal(stub.written, &sent); err != nil {
		t.Fatal(err)
	}
	if sent["configurable"] != "wso2/products_mcp:productsApiUrl" || sent["endpoint"] != "shop/products-api/rest" || len(sent) != 2 {
		t.Errorf("body = %v, want the configurable's link id and the project's endpoint", sent)
	}
	want := []struct{ name, value string }{
		{"integration", "products-mcp"}, {"configurable", "wso2.products_mcp.productsApiUrl"},
		{"endpoint", "products-api/rest"}, {"applied", "next-deploy"},
	}
	for i, w := range want {
		if got := outcome.Result.Fields[i]; got.Name != w.name || got.Value != w.value {
			t.Errorf("field %d = %s=%q, want %s=%q", i, got.Name, got.Value, w.name, w.value)
		}
	}
	if next := field(outcome, NextField); !strings.Contains(next,
		"choreo intg integration deploy products-mcp --env development --build products-mcp-b2 --wait") {
		t.Errorf("next = %q, want the deploy of the newest succeeded build to the pipeline's first environment", next)
	}
}

// Until a build succeeds, a deploy needs no --build, so the suggestion names
// none; nor does it when the builds cannot be read, since the link is written.
func TestLinkCreateNamesNoBuildWhenNoneSucceeded(t *testing.T) {
	for name, builds := range map[string]stubRoute{
		"none succeeded": {status: http.StatusOK, body: `{"items":[{"name":"products-mcp-b1","status":"Failed"}]}`},
		"unreadable":     {status: http.StatusInternalServerError, body: `{}`},
	} {
		stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
			"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"no_workload"}`},
			"/components/products-mcp/builds":   builds,
		}))

		outcome := runLink("create", "products-mcp", "--configurable", "wso2.products_mcp.productsApiUrl",
			"--endpoint", "products-api")(stub.endpoint())

		if outcome.Err != nil || outcome.Problem != nil {
			t.Fatalf("%s: link create failed: %v %v", name, outcome.Err, outcome.Problem)
		}
		if next := field(outcome, NextField); !strings.Contains(next,
			"choreo intg integration deploy products-mcp --env development --wait") {
			t.Errorf("%s: next = %q, want the deploy without --build", name, next)
		}
	}
}

func TestLinkDeleteNamesTheNewestSucceededBuildInTheDeploy(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"next_deploy"}`},
	}))

	outcome := runLinkDelete(stub.endpoint(), &testkit.Confirmation{}, "--configurable", "wso2.products_mcp.productsApiUrl")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("link delete failed: %v %v", outcome.Err, outcome.Problem)
	}
	if next := field(outcome, NextField); !strings.Contains(next,
		"choreo intg integration deploy products-mcp --env development --build products-mcp-b2 --wait") {
		t.Errorf("next = %q, want the deploy of the newest succeeded build", next)
	}
}

func TestLinkCreateReportsWhenTheLinkApplies(t *testing.T) {
	for workload, want := range map[string]string{
		"updated": "now", "unchanged": "unchanged", "no_workload": "first-deploy", "next_deploy": "next-deploy",
	} {
		stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
			"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"` + workload + `"}`},
		}))

		outcome := runLink("create", "products-mcp", "--configurable", "wso2.products_mcp.productsApiUrl",
			"--endpoint", "products-api/rest")(stub.endpoint())

		if field(outcome, "applied") != want {
			t.Errorf("%s: applied = %q, want %q", workload, field(outcome, "applied"), want)
		}
		deploys := strings.Contains(field(outcome, NextField), "integration deploy")
		if deploys != (want == "next-deploy" || want == "first-deploy") {
			t.Errorf("%s: next = %q", workload, field(outcome, NextField))
		}
	}
}

func TestLinkCreateRefusesWhatCannotBeLinkedBeforeWriting(t *testing.T) {
	ambiguous := `[{"project":"shop","component":"products-api","endpoint":"rest","scope":"project","environments":[{"name":"development","connectable":true}]},
	               {"project":"shop","component":"products-api","endpoint":"grpc","scope":"project","environments":[{"name":"development","connectable":true}]}]`
	notReady := `[{"project":"shop","component":"products-api","endpoint":"rest","scope":"project",
	               "environments":[{"name":"development","connectable":false,"reason":"not_deployed","detail":"products-api is not deployed in development"}]}]`
	cases := []struct {
		name, connectable, configurable, endpoint, code string
		category                                        problem.Category
	}{
		{"several endpoints", ambiguous, "wso2.products_mcp.productsApiUrl", "products-api", "intg.endpoint_ambiguous", problem.CategoryUsage},
		{"no such endpoint", shopConnectable, "wso2.products_mcp.productsApiUrl", "products-api/grpc", "intg.endpoint_not_found", problem.CategoryUsage},
		{"another project's endpoint", shopConnectable, "wso2.products_mcp.productsApiUrl", "invoices", "intg.endpoint_not_found", problem.CategoryUsage},
		{"not connectable in the first environment", notReady, "wso2.products_mcp.productsApiUrl", "products-api", "intg.endpoint_not_ready", problem.CategoryProductService},
		{"its own endpoint", shopConnectable, "wso2.products_mcp.productsApiUrl", "products-mcp", "intg.invalid_argument", problem.CategoryUsage},
		{"a key that is not dotted", shopConnectable, "productsApiUrl", "products-api", "intg.invalid_argument", problem.CategoryUsage},
		{"an endpoint with too many parts", shopConnectable, "wso2.products_mcp.productsApiUrl", "shop/products-api/rest", "intg.invalid_argument", problem.CategoryUsage},
	}
	for _, c := range cases {
		stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
			"/components/products-mcp/connectable-endpoints": {status: http.StatusOK, body: c.connectable},
		}))

		outcome := runLink("create", "products-mcp", "--configurable", c.configurable, "--endpoint", c.endpoint)(stub.endpoint())

		if outcome.Problem == nil || outcome.Problem.Code != c.code || outcome.Problem.Category != c.category {
			t.Errorf("%s: got %+v, want %s", c.name, outcome.Problem, c.code)
			continue
		}
		for _, path := range stub.paths {
			if strings.HasPrefix(path, "PUT") {
				t.Errorf("%s: wrote the link anyway", c.name)
			}
		}
	}
}

func TestLinkCreateRewordsTheRoutesRefusals(t *testing.T) {
	cases := []struct {
		name  string
		extra map[string]stubRoute
		code  string
	}{
		{"a Micro Integrator integration", map[string]stubRoute{
			"PUT /components/products-mcp/link": {status: http.StatusBadRequest,
				body: `{"error":"Bad Request","code":"ENV_VARS_ONLY","message":"products-mcp links env vars only."}`},
		}, "intg.link_not_supported"},
		{"links from a workload.yaml", map[string]stubRoute{
			"PUT /components/products-mcp/link": {status: http.StatusConflict,
				body: `{"error":"Conflict","message":"Links for products-mcp come from its workload.yaml."}`},
			"GET /components/products-mcp/links": {status: http.StatusOK, body: `{"kind":"ballerina","sourceDefined":true}`},
		}, "intg.link_source_defined"},
		{"another conflict", map[string]stubRoute{
			"PUT /components/products-mcp/link": {status: http.StatusConflict,
				body: `{"error":"Conflict","message":"key in use"}`},
		}, "intg.call_failed"},
	}
	for _, c := range cases {
		stub := newPlatformStub(t, linkRoutes(c.extra))

		outcome := runLink("create", "products-mcp", "--configurable", "wso2.products_mcp.productsApiUrl",
			"--endpoint", "products-api")(stub.endpoint())

		if outcome.Problem == nil || outcome.Problem.Code != c.code {
			t.Errorf("%s: got %+v, want %s", c.name, outcome.Problem, c.code)
		}
	}
}

func TestConfigurableKeysConvertBothWays(t *testing.T) {
	for dotted, id := range map[string]string{
		"wso2.products_mcp.productsApiUrl": "wso2/products_mcp:productsApiUrl",
		"acme.orders.sub.billingUrl":       "acme/orders.sub:billingUrl",
	} {
		got, err := configurableID(dotted)
		if err != nil || got != id {
			t.Errorf("configurableID(%q) = %q, %v, want %q", dotted, got, err, id)
		}
		if back := dottedConfigurable(id); back != dotted {
			t.Errorf("dottedConfigurable(%q) = %q, want %q", id, back, dotted)
		}
	}
	if got, err := configurableID("wso2/products_mcp:productsApiUrl"); err != nil || got != "wso2/products_mcp:productsApiUrl" {
		t.Errorf("a link id is not passed through: %q, %v", got, err)
	}
}

// --- link delete ------------------------------------------------------------

func runLinkDelete(endpoint string, confirmation *testkit.Confirmation, arguments ...string) testkit.Outcome {
	return testkit.Run(context.Background(), moduleOptions(), commands().Commands(), testkit.Invocation{
		Command:   []string{"integration", "link", "delete"},
		Arguments: append([]string{"products-mcp", "--project", "shop"}, arguments...),
		Context:   module.Context{Name: "wso2cloud", Endpoint: endpoint},
		Access:    &testkit.Access{Token: "t"},
		Confirm:   confirmation,
	})
}

func TestLinkDeleteAsksThenUnlinksTheConfigurable(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"updated"}`},
	}))

	outcome := runLinkDelete(stub.endpoint(), &testkit.Confirmation{}, "--configurable", "wso2.products_mcp.productsApiUrl")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("link delete failed: %v %v", outcome.Err, outcome.Problem)
	}
	if len(outcome.Confirmations) != 1 || !strings.Contains(outcome.Confirmations[0].Question,
		"Unlink wso2.products_mcp.productsApiUrl of products-mcp from products-api/rest?") {
		t.Errorf("asked %+v", outcome.Confirmations)
	}
	if stub.method != http.MethodPut || string(stub.body) != `{"configurable":"wso2/products_mcp:productsApiUrl"}` {
		t.Errorf("last call = %s with %s, want the unlink", stub.method, stub.body)
	}
	if field(outcome, "endpoint") != "products-api/rest" || field(outcome, "applied") != "now" {
		t.Errorf("fields = %+v", outcome.Result.Fields)
	}
	assertEndsWithNext(t, outcome)
}

func TestLinkDeleteRefusesAConfigurableNoEndpointFillsWithoutAsking(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(nil))

	outcome := runLinkDelete(stub.endpoint(), &testkit.Confirmation{}, "--configurable", "wso2.products_mcp.dbPassword")

	assertProblem(t, outcome, "intg.link_not_found", problem.CategoryUsage)
	if len(outcome.Confirmations) != 0 {
		t.Errorf("asked %+v before refusing", outcome.Confirmations)
	}
	for _, path := range stub.paths {
		if strings.HasPrefix(path, "PUT") {
			t.Error("unlinked anyway")
		}
	}
}

func TestLinkDeleteNotConfirmedWritesNothing(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(nil))
	refusal := testkit.NonInteractive("choreo intg integration link delete products-mcp --configurable wso2.products_mcp.productsApiUrl")

	outcome := runLinkDelete(stub.endpoint(), &testkit.Confirmation{Refuse: refusal},
		"--configurable", "wso2.products_mcp.productsApiUrl")

	assertProblem(t, outcome, refusal.Code, problem.CategoryUsage)
	for _, path := range stub.paths {
		if strings.HasPrefix(path, "PUT") {
			t.Error("unlinked without confirmation")
		}
	}
}

func TestLinkDeleteGivenYesAsksNothing(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"PUT /components/products-mcp/link": {status: http.StatusOK, body: `{"workload":"next_deploy"}`},
	}))

	outcome := runLinkDelete(stub.endpoint(), nil, "--configurable", "wso2.products_mcp.productsApiUrl", "--yes")

	if outcome.Err != nil || outcome.Problem != nil {
		t.Fatalf("link delete --yes failed: %v %v", outcome.Err, outcome.Problem)
	}
	if next := field(outcome, NextField); !strings.Contains(next, "deploy products-mcp --env development") {
		t.Errorf("next = %q, want the deploy", next)
	}
}

// On Choreo Cloud the link route can outlast the gateway, which answers 504
// while the write still lands; the links read afterwards say whether it did.
func TestALinkWriteTheGatewayGaveUpOnIsReadBack(t *testing.T) {
	landed := `{"kind":"ballerina","endpointLinks":{"wso2/products_mcp:productsApiUrl":"shop/products-api/rest"},
	  "environments":[{"name":"development","deployed":false}]}`
	notLanded := `{"kind":"ballerina","endpointLinks":{},"environments":[{"name":"development","deployed":false}]}`
	timedOut := stubRoute{status: http.StatusGatewayTimeout, body: `{"message":"upstream request timeout"}`}
	for _, c := range []struct {
		name, after, code, applied string
	}{
		{"landed", landed, "", "first-deploy"},
		{"did not land", notLanded, "intg.call_failed", ""},
	} {
		stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
			"PUT /components/products-mcp/link":  timedOut,
			"GET /components/products-mcp/links": {status: http.StatusOK, body: c.after},
		}))

		outcome := runLink("create", "products-mcp", "--configurable", "wso2.products_mcp.productsApiUrl",
			"--endpoint", "products-api")(stub.endpoint())

		if c.code == "" {
			if outcome.Problem != nil || field(outcome, "applied") != c.applied {
				t.Errorf("%s: got %+v, applied %q, want success with %q", c.name, outcome.Problem,
					field(outcome, "applied"), c.applied)
			}
			continue
		}
		if outcome.Problem == nil || outcome.Problem.Code != c.code {
			t.Errorf("%s: got %+v, want %s", c.name, outcome.Problem, c.code)
		}
	}
}

func TestAnUnlinkTheGatewayGaveUpOnIsReadBack(t *testing.T) {
	stub := newPlatformStub(t, linkRoutes(map[string]stubRoute{
		"PUT /components/products-mcp/link": {status: http.StatusGatewayTimeout, body: ``},
		"GET /components/products-mcp/links": {status: http.StatusOK, body: shopLinks, then: []stubRoute{{status: http.StatusOK,
			body: `{"kind":"ballerina","endpointLinks":{},"environments":[{"name":"development","deployed":true}]}`}}},
	}))

	outcome := runLinkDelete(stub.endpoint(), nil, "--configurable", "wso2.products_mcp.productsApiUrl", "--yes")

	if outcome.Problem != nil || field(outcome, "applied") != "now" {
		t.Errorf("got %+v, applied %q, want success with now", outcome.Problem, field(outcome, "applied"))
	}
}
