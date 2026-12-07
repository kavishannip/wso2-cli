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
	"net/url"

	"github.com/wso2/wso2-cli/modules/intg/internal/platform"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// ConsoleField names the result field that carries an integration's page in
// the Integration Platform console.
const ConsoleField = "consoleUrl"

// integrationConsoleURL is the integration's overview page in the Integration
// Platform console, or empty when the console, the organization's handle, the
// project or the integration is unknown. The path is the console's own
// (devant ipaas routes.tsx, and the cloud console's artifactLink.ts); every
// segment is a handle, which is what this module's ids are.
func integrationConsoleURL(request module.Request, project, integrationID string) string {
	console, organization := request.Context.ConsoleEndpoint, request.Context.OrganizationHandle
	if console == "" || organization == "" || project == "" || integrationID == "" {
		return ""
	}
	return console + "/organizations/" + url.PathEscape(organization) + "/projects/" + url.PathEscape(project) +
		"/components/" + url.PathEscape(integrationID) + "/overview"
}

// withIntegrationConsole adds the integration's console page to a result,
// when it is known.
func withIntegrationConsole(report result.Result, request module.Request, project, integrationID string) result.Result {
	link := integrationConsoleURL(request, project, integrationID)
	if link == "" {
		return report
	}
	return report.With(ConsoleField, "Console", link)
}

// consoleKnown reports whether a link can be built at all, so a command reads
// what it needs for one only when it can.
func consoleKnown(request module.Request) bool {
	return request.Context.ConsoleEndpoint != "" && request.Context.OrganizationHandle != ""
}

// linkProject is the project integrationID is in, for its console link. The
// API has no read of one integration, so it is the context's project when that
// project's listing has the integration, else the project the
// organization-wide listing names. A failed read or no match leaves it empty,
// so the link is left out and the command's own answer stands.
func linkProject(ctx context.Context, client platform.Client, request module.Request, integrationID string) string {
	scopes := []string{request.Context.Project}
	if request.Context.Project != "" {
		scopes = append(scopes, "")
	}
	for _, project := range scopes {
		found, err := integrationsOf(ctx, client, project, request.Context.Endpoint)
		if err != nil {
			continue
		}
		for _, c := range found {
			if c.ID == integrationID {
				return c.Project
			}
		}
	}
	return ""
}
