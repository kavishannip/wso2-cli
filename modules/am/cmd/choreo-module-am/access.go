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
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// declaredScopes are the Choreo Cloud permissions Agent Manager checks on the
// calls these commands make. Each command adds the ones it calls, and no
// more.
//
// module.json states the same list twice: capabilities.authScopes, which
// internal/boundaries compares with this list, and
// capabilities.product.scopes, which a Cloud login records and nothing
// compares. Change all three together.
var declaredScopes = []string{
	"amp:project:read",
	"amp:deployment-pipeline:read",
	"amp:gateway:read",
	"amp:llm-provider:read",
	"amp:llm-provider:create",
	"amp:llm-provider:deploy",
	"amp:agent:read",
	"amp:agent:create",
	"amp:agent:build",
	"amp:agent:env-non-production",
	"amp:observability:build-log-read",
	"amp:agent:update",
	"amp:mcp-server:read",
	"amp:agent:api-key-manage",
	"amp:observability:log-read",
}

// defaultOrganization stands in for the path's organization when the context
// names none. Agent Manager routes on the segment but reads the organization
// from the token (middleware/authorization.go, RequireOrgMatch), so any
// non-empty value reaches the token's own.
const defaultOrganization = "default"

// clientFor asks the shell for access to the AI & Agent Management API and builds
// the client that calls it.
//
// It names no scope, so the shell grants the product record's full set: a
// product session is one scope set, renewed as a whole, and narrowing it per
// command would end it for the next one.
func clientFor(ctx context.Context, request module.Request) (agentmanager.Client, error) {
	if request.Context.Endpoint == "" {
		return agentmanager.Client{}, problem.New(problem.CategoryUsage, "am.product_not_recorded",
			"the selected context records no URL for the am product, so this command has nowhere to call").
			WithRecovery(recordProductRecovery)
	}
	access, err := request.Access.Acquire(ctx, module.AccessRequest{Audience: AgentManagementAudience})
	if err != nil {
		// The shell's denial already says why and what to do; restating it
		// here could only lose detail.
		return agentmanager.Client{}, err
	}
	return agentmanager.Client{Endpoint: request.Context.Endpoint, Token: access.Token}, nil
}

// recordProductRecovery is how to record the product on a context.
const recordProductRecovery = "Run choreo login on a Choreo Cloud context to record it, or choreo context product add " +
	"am --url <agent management API URL> on any other, then run this command again."

// replaceProductRecovery is how to correct a recorded product whose URL does
// not lead to the API. Recording it again is skipped or refused: a login
// leaves an existing record alone, product add needs --replace, and remove
// refuses the login product, which am is on a fresh Cloud context.
const replaceProductRecovery = "The recorded URL may not lead to the AI & Agent Management API: run choreo context show " +
	"to see it, then choreo context product add am --replace --url <agent management API URL> to correct it."

// orgPath is the API path of the context's organization, under which every
// other path sits.
func orgPath(request module.Request) string {
	organization := request.Context.OrganizationID
	if organization == "" {
		organization = defaultOrganization
	}
	return "/orgs/" + url.PathEscape(organization)
}

// callFailed states a refused call in terms a user can act on, keeping the
// API's own words rather than inventing a second account of what happened.
// attempted is a verb phrase such as "list the projects"; notFoundRecovery
// names the command that lists what the call looked for.
func callFailed(err error, attempted, endpoint, notFoundRecovery string) error {
	var refusal agentmanager.Failure
	if !errors.As(err, &refusal) {
		return problem.New(problem.CategoryUnreachable, "am.unreachable",
			"AI & Agent Management at "+endpoint+" could not be reached to "+attempted).
			WithRecovery("Check that this machine can reach that URL and that it is the one the selected " +
				"context should use, then retry.")
	}
	words := refusalWords(refusal)
	switch {
	case refusal.Status == http.StatusUnauthorized || refusal.Status == http.StatusForbidden:
		// A retry is refused the same way: the permission is the
		// organization's to grant.
		return problem.New(problem.CategoryAuthPolicy, "am.not_authorized",
			"AI & Agent Management refused this context's access when asked to "+attempted+": "+words).
			WithRecovery("Ask an administrator of the organization for a role that allows it. If the role was " +
				"granted since the last sign-in, run choreo login first.")
	case refusal.Status == http.StatusNotFound:
		return problem.New(problem.CategoryNotFound, "am.not_found",
			"AI & Agent Management found nothing to "+attempted+": "+words).
			WithRecovery(notFoundRecovery)
	case refusal.Status >= 400 && refusal.Status < 500:
		// The API judged the request itself, so retrying it unchanged would
		// be refused the same way.
		return problem.New(problem.CategoryUsage, "am.call_failed",
			"AI & Agent Management refused the request to "+attempted+": "+words).
			WithRecovery("Check the arguments and flags given on the command line against the message above, " +
				"then run the command again.")
	default:
		return problem.New(problem.CategoryProductService, "am.product_failed",
			"AI & Agent Management could not "+attempted+": "+words).
			WithRecovery("Retry in a moment. If it persists, report the message above to the AI & Agent Management " +
				"team.")
	}
}

// refusalWords is the API's own message, falling back to its status line when
// it stated none.
func refusalWords(refusal agentmanager.Failure) string {
	if refusal.Message != "" {
		return refusal.Message
	}
	return refusal.Error()
}

// orDash stands in for an empty value so a column or field never reads as
// missing.
func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}

// pageSize is how many items one listing call asks for. Agent Manager caps
// most listings at 100.
const pageSize = 100

// readAll reads every page of a listing whose items sit under key, such as
// "gateways" under /orgs/{org}/gateways, and returns them in the API's order.
func readAll[T any](ctx context.Context, client agentmanager.Client, path, key string) ([]T, error) {
	separator := "?"
	if strings.Contains(path, "?") {
		separator = "&"
	}
	var all []T
	for offset := 0; ; offset += pageSize {
		var page map[string]json.RawMessage
		if err := client.Get(ctx, path+separator+"limit="+strconv.Itoa(pageSize)+"&offset="+strconv.Itoa(offset),
			&page); err != nil {
			return nil, err
		}
		var items []T
		if raw, found := page[key]; found {
			if err := json.Unmarshal(raw, &items); err != nil {
				return nil, fmt.Errorf("agentmanager: reading the %s of %s: %w", key, path, err)
			}
		}
		total := pageTotal(page)
		all = append(all, items...)
		if len(items) < pageSize || len(all) >= total {
			return all, nil
		}
	}
}

// pageTotal is how many items the whole listing holds: the page's "total",
// or, on listings that have none, "pagination.count", where Agent Manager's
// MCP proxy listing puts it. Zero when the page states neither.
func pageTotal(page map[string]json.RawMessage) int {
	var total int
	if raw, found := page["total"]; found {
		_ = json.Unmarshal(raw, &total)
		return total
	}
	var pagination struct {
		Count int `json:"count"`
	}
	if raw, found := page["pagination"]; found && json.Unmarshal(raw, &pagination) == nil {
		return pagination.Count
	}
	return 0
}

// noArguments refuses a command line that names positional arguments the
// command does not take.
func noArguments(positional []string, recovery string) error {
	if len(positional) == 0 {
		return nil
	}
	return usageProblem(fmt.Sprintf("this command takes no arguments, and was given %d", len(positional)),
		recovery)
}

// exactlyOneArgument proves a command line names exactly one positional
// argument. A refusal for none names lister first, so the reader can find the
// name to give.
func exactlyOneArgument(positional []string, message, lister, recovery string) (string, error) {
	switch len(positional) {
	case 0:
		return "", usageProblem(message, "Run "+lister+" to see the names, then "+
			strings.TrimPrefix(recovery, "Run "))
	case 1:
		return positional[0], nil
	default:
		return "", usageProblem(fmt.Sprintf("this command takes one argument, and was given %d",
			len(positional)), recovery)
	}
}

// usageProblem refuses a command line this module cannot carry out.
func usageProblem(message, recovery string) error {
	return problem.New(problem.CategoryUsage, "am.invalid_argument", message).WithRecovery(recovery)
}

// isStatus reports whether err is the API refusing a call with status.
func isStatus(err error, status int) bool {
	var refusal agentmanager.Failure
	return errors.As(err, &refusal) && refusal.Status == status
}
