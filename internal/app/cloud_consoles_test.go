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

package app_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/wso2-cli/internal/auth/fakeissuer"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/internal/modules/fixture"
)

const (
	amConsole   = "https://console.example/agent-management"
	intgConsole = "https://console.example/integration"
)

// devPlatformList is the shape dev's cloud console published on 2026-12-07.
const devPlatformList = `{
  "version": 1,
  "platforms": [
    { "id": "cloud-console", "name": "WSO2 Cloud", "url": "/" },
    { "id": "agent-manager", "name": "Agent Management", "url": "` + amConsole + `" },
    { "id": "api-platform", "name": "API Management", "url": "https://console.example/api-management/" },
    { "id": "integration-platform", "name": "Integration", "url": "` + intgConsole + `/" }
  ]
}`

// fakeConsole serves a cloud console's platforms.json, as set.
type fakeConsole struct {
	server *httptest.Server
	mutex  sync.Mutex
	status int
	body   string
	reads  int
}

func newFakeConsole(t *testing.T, body string) *fakeConsole {
	t.Helper()
	console := &fakeConsole{status: http.StatusOK, body: body}
	console.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		console.mutex.Lock()
		defer console.mutex.Unlock()
		if r.URL.Path != "/platforms.json" {
			http.NotFound(w, r)
			return
		}
		console.reads++
		w.WriteHeader(console.status)
		_, _ = w.Write([]byte(console.body))
	}))
	t.Cleanup(console.server.Close)
	return console
}

func (c *fakeConsole) serve(status int, body string) {
	c.mutex.Lock()
	defer c.mutex.Unlock()
	c.status, c.body = status, body
}

func installCloudAM(t *testing.T, login *cloudLogin) {
	t.Helper()
	installFixture(t, login.shell, fixture.Module{Namespace: "am", Version: "0.1.0",
		Product: &modules.ProductDescriptor{
			Audience: modules.AudienceResource, Grant: contexts.GrantExchange, Scopes: []string{"amp:agent:view"},
		}})
}

func installCloudIntg(t *testing.T, login *cloudLogin) {
	t.Helper()
	installFixture(t, login.shell, fixture.Module{Namespace: "intg", Version: "0.1.0",
		Product: &modules.ProductDescriptor{
			Audience: modules.AudienceResource, Grant: contexts.GrantExchange, Scopes: []string{"ipaas:view"},
		}})
}

// withConsole names the console in the dev environment file.
func (c *cloudLogin) withConsole(t *testing.T, console string) {
	t.Helper()
	writeCloudEnvironment(t, c.shell.StateRoot, "dev", cloudEnvironmentBody(c.issuer.URL)+"console: "+console+"\n")
}

func TestACloudLoginRecordsEachProductsConsoleFromTheConsoleList(t *testing.T) {
	login := newCloudLogin(t)
	console := newFakeConsole(t, devPlatformList)
	login.withConsole(t, console.server.URL+"/")
	installCloudAM(t, login)
	installCloudIntg(t, login)
	installCloudAPIM(t, login.shell)

	login.run(t, "login")

	recorded := cloudContext(t, login.shell).Products
	if got := recorded["am"].Console; got != amConsole {
		t.Errorf("am console = %q, want %q", got, amConsole)
	}
	if got := recorded["intg"].Console; got != intgConsole {
		t.Errorf("intg console = %q, want %q with no trailing slash", got, intgConsole)
	}
	if got := recorded["apim"].Console; got != "" {
		t.Errorf("apim console = %q; a product with no console id records none", got)
	}
	if console.reads != 1 {
		t.Errorf("the list was read %d times, want once", console.reads)
	}
}

func TestEachCloudLoginRefreshesTheConsolesAndAFailedReadKeepsThem(t *testing.T) {
	login := newCloudLogin(t)
	console := newFakeConsole(t, devPlatformList)
	login.withConsole(t, console.server.URL)
	installCloudAM(t, login)
	installCloudIntg(t, login)
	login.run(t, "login")

	moved := strings.ReplaceAll(devPlatformList, amConsole, "https://agents.example")
	moved = strings.ReplaceAll(moved, `"integration-platform"`, `"integration-later"`)
	console.serve(http.StatusOK, moved)
	login.run(t, "login")

	recorded := cloudContext(t, login.shell).Products
	if got := recorded["am"].Console; got != "https://agents.example" {
		t.Errorf("am console = %q, want the list's new one", got)
	}
	if got := recorded["intg"].Console; got != "" {
		t.Errorf("intg console = %q; the list no longer names it", got)
	}

	console.serve(http.StatusServiceUnavailable, "")
	login.run(t, "login")
	if got := cloudContext(t, login.shell).Products["am"].Console; got != "https://agents.example" {
		t.Errorf("am console = %q after a failed read, want the last one read kept", got)
	}
	if strings.Contains(login.errOut.String(), "console") {
		t.Errorf("a failed read was reported outside the debug log:\n%s", login.errOut)
	}
}

func TestACloudLoginRecordsNoConsoleItCannotTrust(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"missing list", http.StatusNotFound, ""},
		{"an HTML page instead of the list", http.StatusOK, "<!doctype html><html></html>"},
		{"another version", http.StatusOK, `{"version": 2, "platforms": []}`},
		{"no platforms", http.StatusOK, `{"version": 1}`},
		{"relative entries", http.StatusOK,
			`{"version": 1, "platforms": [{"id": "agent-manager", "url": "/agent-management"}]}`},
		{"plain http off loopback", http.StatusOK,
			`{"version": 1, "platforms": [{"id": "agent-manager", "url": "http://console.example/am"}]}`},
		{"credentials in the URL", http.StatusOK,
			`{"version": 1, "platforms": [{"id": "agent-manager", "url": "https://u:p@console.example/am"}]}`},
		{"an entry of another shape", http.StatusOK,
			`{"version": 1, "platforms": [{"id": "agent-manager", "url": 7}, "x"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			login := newCloudLogin(t)
			console := newFakeConsole(t, "")
			console.serve(tc.status, tc.body)
			login.withConsole(t, console.server.URL)
			installCloudAM(t, login)

			login.run(t, "login")

			if got := cloudContext(t, login.shell).Products["am"].Console; got != "" {
				t.Errorf("am console = %q, want none recorded", got)
			}
		})
	}
}

func TestACloudLoginWithoutAConsoleReadsNoList(t *testing.T) {
	login := newCloudLogin(t)
	installCloudAM(t, login)

	login.run(t, "login")

	if got := cloudContext(t, login.shell).Products["am"].Console; got != "" {
		t.Errorf("am console = %q, want none without the environment's console", got)
	}
}

func TestACloudLoginLeavesTheConsoleOfAHandEditedProductAlone(t *testing.T) {
	login := newCloudLogin(t)
	console := newFakeConsole(t, devPlatformList)
	login.withConsole(t, console.server.URL)
	installCloudAM(t, login)
	login.run(t, "login")

	edited := contexts.Product{Endpoint: "https://am.elsewhere.example", Audience: "https://am.elsewhere.example",
		Scopes: []string{"amp:agent:view"}, Console: "https://mine.example"}
	if err := contexts.Update(login.shell.StateRoot, func(document contexts.Document) (contexts.Document, error) {
		target, _ := document.Find("cloud-dev")
		target.Products = map[string]contexts.Product{"am": edited}
		return document.Put(target), nil
	}); err != nil {
		t.Fatal(err)
	}

	login.run(t, "login")

	if got := cloudContext(t, login.shell).Products["am"].Console; got != edited.Console {
		t.Errorf("am console = %q, want the hand-edited %q kept", got, edited.Console)
	}
}

// projectReport is a project command's JSON result.
type projectReport struct {
	Project    string `json:"project"`
	ConsoleURL string `json:"consoleUrl"`
}

func decodeProjectReport(t *testing.T, login *cloudLogin) projectReport {
	t.Helper()
	var report projectReport
	if err := json.Unmarshal(login.out.Bytes(), &report); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, login.out)
	}
	return report
}

func TestProjectResultsLinkToTheProjectInTheCloudConsole(t *testing.T) {
	login, _ := newSignedInProjectsWith(t, fakeissuer.Options{OrganizationUnits: []fakeissuer.OrganizationUnit{
		{ID: "0f3c", Name: "Tooling Team", Handle: "tooling-team"},
	}}, "retail", "Retail")
	login.withConsole(t, "https://console.example")
	const want = "https://console.example/organizations/tooling-team/projects/"

	for _, args := range [][]string{
		{"project", "create", "Customer Care"},
		{"project", "use", "retail"},
		{"project", "current"},
	} {
		login.out.Reset()
		login.run(t, append(args, "-o", "json")...)
		report := decodeProjectReport(t, login)
		if report.ConsoleURL != want+report.Project {
			t.Errorf("%v: consoleUrl = %q, want %q", args, report.ConsoleURL, want+report.Project)
		}
	}

	login.out.Reset()
	login.run(t, "project", "current")
	if !strings.Contains(login.out.String(), want+"retail") {
		t.Errorf("the human result does not show the link:\n%s", login.out)
	}
}

func TestProjectResultsCarryNoLinkWithoutTheConsoleOrTheHandle(t *testing.T) {
	withHandle := fakeissuer.Options{OrganizationUnits: []fakeissuer.OrganizationUnit{
		{ID: "0f3c", Name: "Tooling Team", Handle: "tooling-team"},
	}}
	for _, tc := range []struct {
		name    string
		options fakeissuer.Options
		console string
	}{
		{"no console", withHandle, ""},
		{"no organization handle", fakeissuer.Options{}, "https://console.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			login, _ := newSignedInProjectsWith(t, tc.options, "retail", "Retail")
			if tc.console != "" {
				login.withConsole(t, tc.console)
			}

			for _, args := range [][]string{{"project", "use", "retail"}, {"project", "current"}} {
				login.out.Reset()
				login.run(t, append(args, "-o", "json")...)
				if strings.Contains(login.out.String(), "consoleUrl") {
					t.Errorf("%v carried a link:\n%s", args, login.out)
				}
			}
		})
	}
}

func TestHelpListsTheProjectCommandsResultFields(t *testing.T) {
	shell, out, errOut := newLoginShell(t)
	if code := shell.Run([]string{"help", "project", "--output", "json"}); code != 0 {
		t.Fatalf("help failed: exit %d, stderr %s", code, errOut)
	}
	var document struct {
		Commands []struct {
			Path         []string `json:"path"`
			ResultFields []string `json:"resultFields"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(out.Bytes(), &document); err != nil {
		t.Fatalf("not one JSON document: %v\n%s", err, out)
	}
	declared := map[string][]string{}
	for _, command := range document.Commands {
		declared[strings.Join(command.Path, " ")] = command.ResultFields
	}
	for _, path := range []string{"project create", "project use", "project current"} {
		if !slices.Contains(declared[path], "consoleUrl") {
			t.Errorf("%s declares %v, want consoleUrl among them", path, declared[path])
		}
	}
	if fields := declared["project list"]; slices.Contains(fields, "consoleUrl") {
		t.Errorf("project list declares %v; no list result carries a link", fields)
	}
}
