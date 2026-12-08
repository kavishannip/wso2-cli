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
	"net/url"

	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// ConsoleURLField and TryOutURLField name the links to an agent's page and to
// its Try It page in the AI & Agent Management console.
const (
	ConsoleURLField = "consoleUrl"
	TryOutURLField  = "tryOutUrl"
)

// agentConsoleURL is the agent's page in the AI & Agent Management console, or
// empty when the context does not know the console or the organization's handle.
// The path is the console's own route (agent-manager console,
// generated-route.map.ts, the agent's overview).
func agentConsoleURL(request module.Request, project, agent string) string {
	console, organization := request.Context.ConsoleEndpoint, request.Context.OrganizationHandle
	if console == "" || organization == "" || project == "" || agent == "" {
		return ""
	}
	return console + "/organizations/" + url.PathEscape(organization) + "/projects/" + url.PathEscape(project) +
		"/agents/" + url.PathEscape(agent)
}

// tryOutURL is the agent's Try It page in an environment, where the console
// chats with a running agent, or empty when the agent's page is unknown.
func tryOutURL(request module.Request, project, agent, environment string) string {
	page := agentConsoleURL(request, project, agent)
	if page == "" || environment == "" {
		return ""
	}
	return page + "/environment/" + url.PathEscape(environment) + "/tryOut"
}

// withConsoleURL adds the agent's console page to a result when it is known,
// and leaves the field out otherwise.
func withConsoleURL(report result.Result, request module.Request, project, agent string) result.Result {
	if link := agentConsoleURL(request, project, agent); link != "" {
		return report.With(ConsoleURLField, "Console", link)
	}
	return report
}
