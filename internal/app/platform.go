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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/issuertrust"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/auth/trustedhttp"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/internal/rpc"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// platformPath is where Choreo Cloud's platform service answers on an
// environment's product gateway.
const platformPath = "/platform-api-service-platform-api-endpoint"

const platformTimeout = 30 * time.Second

// platformClient calls Choreo Cloud's platform service with one token.
type platformClient struct {
	endpoint string
	token    string
	client   *http.Client
}

// platform resolves the selected context's platform service and a token for
// it holding scopes, establishing the platform session when it has none.
// action names what the token is for, in a refusal: "list projects".
func (s Shell) platform(action string, scopes ...string) (platformClient, contexts.Selection, error) {
	root, err := s.stateRoot()
	if err != nil {
		return platformClient{}, contexts.Selection{}, err
	}
	selected, err := s.selection("")
	if err != nil {
		return platformClient{}, contexts.Selection{}, err
	}
	if err := requirePlatform(selected); err != nil {
		return platformClient{}, selected, err
	}
	endpoint, err := s.platformEndpoint(root, selected)
	if err != nil {
		return platformClient{}, selected, err
	}
	invocationID, err := rpc.NewInvocationID()
	if err != nil {
		return platformClient{}, selected, err
	}
	served := selected
	served.Identity = selected.Identity.WithPlatform(endpoint)
	broker := &auth.Broker{
		Namespace: contexts.PlatformKey,
		Capabilities: modules.Capabilities{
			AuthAudiences: []string{contexts.PlatformAudience},
			AuthScopes:    contexts.PlatformScopes,
		},
		Selection:    served,
		InvocationID: invocationID,
		StateRoot:    root,
	}
	broker.EstablishSession = s.sessionEstablisher(served, contexts.PlatformKey, false)
	// Every command asks for the whole record, narrowed to what the sign-in
	// was granted: a session renewed for one command's scope alone would no
	// longer match the record, and the next command would authorize it again.
	grant, err := broker.Acquire(auth.Request{Audience: contexts.PlatformAudience})
	if err != nil {
		var denied auth.Denial
		if errors.As(err, &denied) {
			return platformClient{}, selected, denied.Reported()
		}
		return platformClient{}, selected, err
	}
	if withheld := withheldPlatformScopes(root, served, scopes); len(withheld) > 0 {
		return platformClient{}, selected, problem.New(problem.CategoryAuthPolicy, "auth.platform_forbidden",
			fmt.Sprintf("your role in this organization does not allow you to %s", action)).
			WithRecovery(fmt.Sprintf("Ask an administrator of the organization for a role that carries %s, "+
				"then run choreo login and retry.", strings.Join(withheld, " and ")))
	}
	return platformClient{endpoint: endpoint, token: grant.Token, client: trustedhttp.Client(nil)}, selected, nil
}

// withheldPlatformScopes are the scopes a command needs that the platform
// session's sign-in was not granted. A session that does not say what it was
// granted withholds nothing here; the service refuses what it must.
func withheldPlatformScopes(root string, served contexts.Selection, needed []string) []string {
	access, _ := served.Identity.Access(contexts.PlatformKey)
	stored, err := session.Store{StateRoot: root}.Load(access.SessionRef)
	if err != nil || stored.Granted == nil {
		return nil
	}
	var withheld []string
	for _, scope := range needed {
		if !slices.Contains(stored.Granted, scope) {
			withheld = append(withheld, scope)
		}
	}
	return withheld
}

// requirePlatform refuses a context that does not reach Choreo Cloud's platform
// service: projects exist on Choreo Cloud alone.
func requirePlatform(selected contexts.Selection) error {
	const recovery = "Run choreo login to sign in to Choreo Cloud, or choreo context use <name> to select a " +
		"Choreo Cloud context; choreo context list shows them."
	switch {
	case selected.Context.Name == "":
		return problem.New(problem.CategoryUsage, "shell.not_wso2_cloud",
			"projects belong to Choreo Cloud, and no context is selected").WithRecovery(recovery)
	case !selected.Context.WSO2Cloud():
		return problem.New(problem.CategoryUsage, "shell.not_wso2_cloud",
			fmt.Sprintf("projects belong to Choreo Cloud, and the %q context is not a Choreo Cloud context",
				selected.Context.Name)).WithRecovery(recovery)
	case !selected.Identity.HasPlatform():
		return problem.New(problem.CategoryUsage, "shell.not_wso2_cloud",
			fmt.Sprintf("the %q context signs in without a person, and Choreo Cloud projects are managed "+
				"by a person's sign-in", selected.Context.Name)).
			WithRecovery("Select a Choreo Cloud context that signs in through the browser or a device code.")
	}
	return nil
}

// platformEndpoint is where the context's environment serves the platform
// service: on the product gateway every Cloud product shares.
func (s Shell) platformEndpoint(root string, selected contexts.Selection) (string, error) {
	if s.PlatformURL != "" {
		return strings.TrimSuffix(s.PlatformURL, "/"), nil
	}
	env := selected.Context.CloudEnvironment
	if env == "" {
		return "", problem.New(problem.CategoryUsage, "shell.cloud_environment_unknown",
			fmt.Sprintf("the %q context records no Choreo Cloud environment", selected.Context.Name)).
			WithRecovery(fmt.Sprintf("Run choreo login with %s set to the environment the context signs in "+
				"to, such as dev or prod-us, so the context records it.", CloudEnvVar))
	}
	environment, err := readCloudEnvironment(root, env)
	if err != nil {
		return "", err
	}
	return cloudProductGateway(environment) + platformPath, nil
}

// call sends one request and decodes a 2xx answer into answer, when given.
// action names what was asked, for a refusal: "list projects".
func (c platformClient) call(method, path string, body, answer any, action string) error {
	target, err := url.Parse(c.endpoint + path)
	if err != nil || !issuertrust.Secure(target) {
		return problem.New(problem.CategoryUsage, "shell.platform_url_insecure",
			"the Choreo Cloud platform service address is not served over HTTPS").
			WithRecovery("Check the environment file's baseDomain and environment.")
	}
	var payload io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return err
		}
		payload = bytes.NewReader(encoded)
	}
	ctx, cancel := context.WithTimeout(context.Background(), platformTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, target.String(), payload)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := c.client.Do(request)
	if err != nil {
		return problem.New(problem.CategoryUnreachable, "shell.platform_unreachable",
			fmt.Sprintf("Choreo Cloud's platform service could not be reached to %s", action)).
			WithRecovery("Check the network connection and any VPN the environment needs, then retry.")
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return problem.New(problem.CategoryUnreachable, "shell.platform_unreachable",
			fmt.Sprintf("Choreo Cloud's platform service stopped answering while asked to %s", action)).
			WithRecovery("Retry the command.")
	}
	if response.StatusCode < 200 || response.StatusCode > 299 {
		return platformRefusal(response.StatusCode, serviceReason(data), action)
	}
	if answer == nil || len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, answer); err != nil {
		return problem.New(problem.CategoryProductService, "shell.platform_answer_malformed",
			fmt.Sprintf("Choreo Cloud's platform service answered the request to %s with something that is "+
				"not what it documents", action)).
			WithRecovery("Retry the command. Report it if it keeps happening.")
	}
	return nil
}

// serviceReason is the reason a refusal's body gives, in its error or
// message member, cut to one line.
func serviceReason(data []byte) string {
	var body struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if json.Unmarshal(data, &body) != nil {
		return ""
	}
	reason, _ := body.Error.(string)
	if body.Message != "" && (reason == "" || len(reason) < 24) {
		reason = body.Message
	}
	reason, _, _ = strings.Cut(strings.TrimSpace(reason), "\n")
	if len(reason) > 300 {
		reason = reason[:300]
	}
	return reason
}

func platformRefusal(status int, reason, action string) error {
	because := ""
	if reason != "" {
		because = ": " + reason
	}
	switch {
	case status == http.StatusUnauthorized:
		return problem.New(problem.CategoryAuthPolicy, "auth.platform_unauthorized",
			fmt.Sprintf("Choreo Cloud's platform service did not accept this sign-in to %s%s", action, because)).
			WithRecovery("Run choreo login to sign in again, then retry.")
	case status == http.StatusForbidden:
		return problem.New(problem.CategoryAuthPolicy, "auth.platform_forbidden",
			fmt.Sprintf("your role in this organization does not allow you to %s%s", action, because)).
			WithRecovery("Ask an administrator of the organization for a role that allows it.")
	case status == http.StatusNotFound:
		return problem.New(problem.CategoryNotFound, "shell.project_not_found",
			fmt.Sprintf("Choreo Cloud has no such project to %s%s", action, because)).
			WithRecovery("Run choreo project list to see the projects.")
	case status == http.StatusConflict:
		return problem.New(problem.CategoryConflict, "shell.project_conflict",
			fmt.Sprintf("Choreo Cloud refused to %s%s", action, because)).
			WithRecovery("Resolve what the reason names, then retry.")
	case status >= 400 && status < 500:
		return problem.New(problem.CategoryUsage, "shell.platform_refused",
			fmt.Sprintf("Choreo Cloud refused to %s%s", action, because)).
			WithRecovery("Correct what the reason names, then retry.")
	}
	return problem.New(problem.CategoryProductService, "shell.platform_failed",
		fmt.Sprintf("Choreo Cloud's platform service failed to %s (HTTP %d)%s", action, status, because)).
		WithRecovery("Retry the command. Report it if it keeps happening.")
}
