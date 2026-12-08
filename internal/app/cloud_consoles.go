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

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/issuertrust"
	"github.com/wso2/wso2-cli/internal/auth/trustedhttp"
	"github.com/wso2/wso2-cli/internal/contexts"
)

// platformListPath is where a Choreo Cloud console publishes the consoles of
// its environment, the list every console's app switcher reads.
const platformListPath = "/platforms.json"

// platformListTimeout bounds the read, so a console that does not answer
// delays a login by no more than this.
const platformListTimeout = 5 * time.Second

// platformListLimit is the most of the list read: it names a handful of
// consoles, so anything larger is not the list.
const platformListLimit = 1 << 20

// consoleOrigin is an address's origin when it is one: http or https, served
// securely, with a host and no path, query, fragment or user information. The
// trailing slash is dropped.
func consoleOrigin(address string) (string, bool) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" ||
		strings.TrimSuffix(parsed.Path, "/") != "" || !issuertrust.Secure(parsed) {
		return "", false
	}
	return parsed.Scheme + "://" + parsed.Host, true
}

// consoleAddress is a console address the list gives, when it is one this
// shell would link to: an absolute URL served securely, with no user
// information. A path stays, since a product console may be served under
// one; the trailing slash is dropped.
func consoleAddress(address string) (string, bool) {
	parsed, err := url.Parse(address)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil || !issuertrust.Secure(parsed) {
		return "", false
	}
	parsed.RawQuery, parsed.Fragment = "", ""
	return strings.TrimSuffix(parsed.String(), "/"), true
}

// parsePlatformList reads a console list (Choreo Cloud's platforms.json,
// version 1) into each console's address by id. An entry that is relative,
// not served securely, or not shaped as an entry is left out; a document that
// is not a version 1 list is refused whole.
func parsePlatformList(body []byte) (map[string]string, error) {
	var list struct {
		Version   int               `json:"version"`
		Platforms []json.RawMessage `json:"platforms"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("not a console list: %w", err)
	}
	if list.Version != 1 || list.Platforms == nil {
		return nil, fmt.Errorf("not a version 1 console list")
	}
	consoles := map[string]string{}
	for _, raw := range list.Platforms {
		var entry struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &entry) != nil || entry.ID == "" {
			continue
		}
		if address, ok := consoleAddress(entry.URL); ok {
			consoles[entry.ID] = address
		}
	}
	return consoles, nil
}

// readPlatformList reads the console list the cloud console publishes.
func readPlatformList(ctx context.Context, client *http.Client, console string) (map[string]string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, console+platformListPath, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the console answered %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, platformListLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > platformListLimit {
		return nil, errors.New("the console list is larger than any list")
	}
	return parsePlatformList(body)
}

// cloudConsoles is the environment's console list, or nil when the
// environment names no console or the list cannot be read. Neither fails a
// login: the reason is a debug line, and nothing is recorded.
func (s Shell) cloudConsoles(environment cloudEnvironment) map[string]string {
	if environment.Console == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), platformListTimeout)
	defer cancel()
	consoles, err := readPlatformList(ctx, trustedhttp.Client(nil), environment.Console)
	if err != nil {
		s.log.Debug("recorded no product consoles: the console list could not be read",
			"console", environment.Console, "error", err.Error())
		return nil
	}
	return consoles
}

// withCloudConsoles records on each Cloud product the login wrote itself
// where its console is, as the list says: a product the list leaves out
// records none. A nil list changes nothing, so a list that could not be read
// leaves the last one read standing. It reports whether anything changed.
func withCloudConsoles(target contexts.Context, environment cloudEnvironment,
	consoles map[string]string) (contexts.Context, bool) {
	if consoles == nil {
		return target, false
	}
	changed := false
	products := maps.Clone(target.Products)
	for _, namespace := range slices.Sorted(maps.Keys(cloudProducts)) {
		known := cloudProducts[namespace]
		recorded, found := products[namespace]
		if known.console == "" || !found || !writtenByCloudLogin(namespace, recorded, environment) {
			continue
		}
		if console := consoles[known.console]; recorded.Console != console {
			recorded.Console = console
			products[namespace] = recorded
			changed = true
		}
	}
	if changed {
		target.Products = products
	}
	return target, changed
}

// projectConsoleURL is the project's page in the cloud console, or empty when
// the console or the organization's handle is not known.
func projectConsoleURL(console, organizationHandle, project string) string {
	if console == "" || organizationHandle == "" || project == "" {
		return ""
	}
	return console + "/organizations/" + url.PathEscape(organizationHandle) + "/projects/" +
		url.PathEscape(project)
}

// cloudConsoleOf is the cloud console the selected context's environment
// names, or empty when it names none or its file cannot be read. It is read
// from the environment file, as the platform service's address is.
func (s Shell) cloudConsoleOf(root string, selected contexts.Selection) string {
	if selected.Context.CloudEnvironment == "" {
		return ""
	}
	environment, err := readCloudEnvironment(root, selected.Context.CloudEnvironment)
	if err != nil {
		return ""
	}
	return environment.Console
}

// organizationHandleOf is the handle of the organization a Choreo Cloud
// context's login session acts in, from its token, or empty when the context
// is not a Cloud one or no session names a handle.
func organizationHandleOf(root string, selected contexts.Selection) string {
	if !selected.Context.WSO2Cloud() {
		return ""
	}
	stored := loginSessionOf(root, selected)
	if stored == nil {
		return ""
	}
	return auth.TokenOrganization(stored.IDToken, stored.AccessToken).Handle
}
