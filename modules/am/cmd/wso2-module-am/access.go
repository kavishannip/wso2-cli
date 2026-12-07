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
	"errors"
	"net/http"
	"net/url"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// declaredScopes are the WSO2 Cloud permissions Agent Manager checks on the
// calls these commands make. Each command adds the ones it calls, and no
// more.
//
// module.json states the same list twice: capabilities.authScopes, which
// internal/boundaries compares with this list, and
// capabilities.product.scopes, which a Cloud login records and nothing
// compares. Change all three together.
var declaredScopes = []string{"amp:project:read"}

// defaultOrganization stands in for the path's organization when the context
// names none. Agent Manager routes on the segment but reads the organization
// from the token (middleware/authorization.go, RequireOrgMatch), so any
// non-empty value reaches the token's own.
const defaultOrganization = "default"

// clientFor asks the shell for access to the Agent Management API and builds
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
const recordProductRecovery = "Run wso2 login on a WSO2 Cloud context to record it, or wso2 context product add " +
	"am --url <agent management API URL> on any other, then run this command again."

// replaceProductRecovery is how to correct a recorded product whose URL does
// not lead to the API. Recording it again is refused or skipped: a login
// leaves an existing record alone, and product add needs --replace.
const replaceProductRecovery = "The recorded URL may not lead to the Agent Management API: run wso2 context show " +
	"to see it. On a WSO2 Cloud context, run wso2 context product remove am and then wso2 login to record it " +
	"again; on any other, run wso2 context product add am --replace --url <agent management API URL>."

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
			"Agent Management at "+endpoint+" could not be reached to "+attempted).
			WithRecovery("Check that this machine can reach that URL and that it is the one the selected " +
				"context should use, then retry.")
	}
	words := refusalWords(refusal)
	switch {
	case refusal.Status == http.StatusUnauthorized || refusal.Status == http.StatusForbidden:
		// A retry is refused the same way: the permission is the
		// organization's to grant.
		return problem.New(problem.CategoryAuthPolicy, "am.not_authorized",
			"Agent Management refused this context's access when asked to "+attempted+": "+words).
			WithRecovery("Ask an administrator of the organization for a role that allows it. If the role was " +
				"granted since the last sign-in, run wso2 login first.")
	case refusal.Status == http.StatusNotFound:
		return problem.New(problem.CategoryNotFound, "am.not_found",
			"Agent Management found nothing to "+attempted+": "+words).
			WithRecovery(notFoundRecovery)
	case refusal.Status >= 400 && refusal.Status < 500:
		// The API judged the request itself, so retrying it unchanged would
		// be refused the same way.
		return problem.New(problem.CategoryUsage, "am.call_failed",
			"Agent Management refused the request to "+attempted+": "+words).
			WithRecovery("Check the arguments and flags given on the command line against the message above, " +
				"then run the command again.")
	default:
		return problem.New(problem.CategoryProductService, "am.product_failed",
			"Agent Management could not "+attempted+": "+words).
			WithRecovery("Retry in a moment. If it persists, report the message above to the Agent Management " +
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
