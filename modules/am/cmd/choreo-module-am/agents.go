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
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// AgentsSchema, AgentSchema and AgentCreatedSchema identify the agent
// listing, one agent, and the agent a create started.
const (
	AgentsSchema       = "am.agents/v1"
	AgentSchema        = "am.agent/v1"
	AgentCreatedSchema = "am.agentCreated/v1"
)

// agentFields are one agent's fields, in display order.
var agentFields = []string{"name", "displayName", "project", "interface", "language", "repo", "branch", "path",
	"created", ConsoleURLField, NextField}

// agentCreatedFields are the fields agent create reports.
var agentCreatedFields = []string{"name", "project", "interface", "repo", "branch", "path", "state", ConsoleURLField, NextField}

// projectListRecovery names the commands that find and select a project.
const projectListRecovery = "Run choreo project list to see the projects, then pass --project <project> or run " +
	"choreo project use <project>."

// agentListRecovery names the command that lists the agent names in a
// project.
func agentListRecovery(project string) string {
	return "Run choreo am agent list --project " + project + " to see its agents."
}

// interfaces maps --interface to the agent subtype Agent Manager stores, as
// the console's "Chat agent", "Custom API" and "A2A agent" choices do
// (buildAgentPayload.ts, subTypeByInterface).
var interfaces = map[string]string{"chat": "chat-api", "custom": "custom-api", "a2a": "a2a-agent"}

// agent is one agent as Agent Manager answers it.
type agent struct {
	Name         string `json:"name"`
	DisplayName  string `json:"displayName"`
	ProjectName  string `json:"projectName"`
	CreatedAt    string `json:"createdAt"`
	Provisioning struct {
		Type       string `json:"type"`
		Repository struct {
			URL     string `json:"url"`
			Branch  string `json:"branch"`
			AppPath string `json:"appPath"`
		} `json:"repository"`
	} `json:"provisioning"`
	AgentType struct {
		Type    string `json:"type"`
		SubType string `json:"subType"`
	} `json:"agentType"`
	Build struct {
		Type      string `json:"type"`
		Buildpack struct {
			Language        string `json:"language"`
			LanguageVersion string `json:"languageVersion"`
		} `json:"buildpack"`
	} `json:"build"`
}

// interfaceName is the --interface word for the agent's subtype, or
// "external" for an agent hosted elsewhere.
func (a agent) interfaceName() string {
	if a.Provisioning.Type == "external" {
		return "external"
	}
	for name, subType := range interfaces {
		if subType == a.AgentType.SubType {
			return name
		}
	}
	return orDash(a.AgentType.SubType)
}

// language is the agent's buildpack language and version, such as
// "python 3.11", or its build type when it is not a buildpack build.
func (a agent) language() string {
	if a.Build.Type != "" && a.Build.Type != "buildpack" {
		return a.Build.Type
	}
	return orDash(strings.TrimSpace(a.Build.Buildpack.Language + " " + a.Build.Buildpack.LanguageVersion))
}

// projectFlag is --project, which names the project a command acts within.
type projectFlag struct {
	project string
}

func (f *projectFlag) bind(command *cobra.Command) {
	f.bindFor(command, "the agent")
}

// bindFor declares --project for a command about what, such as "the MCP
// proxy".
func (f *projectFlag) bindFor(command *cobra.Command, what string) {
	command.Flags().StringVar(&f.project, "project", "",
		"The project "+what+" is in. Defaults to the context's project.")
}

// resolve is the project the command acts within: --project, or else the
// context's, or am.project_required when neither names one.
func (f *projectFlag) resolve(request module.Request) (string, error) {
	if f.project != "" {
		return f.project, nil
	}
	if request.Context.Project != "" {
		return request.Context.Project, nil
	}
	return "", problem.New(problem.CategoryUsage, "am.project_required",
		"this command acts within a project, and neither --project nor the selected context names one").
		WithRecovery(projectListRecovery)
}

func projectPath(request module.Request, project string) string {
	return orgPath(request) + "/projects/" + url.PathEscape(project)
}

func agentPath(request module.Request, project, name string) string {
	return projectPath(request, project) + "/agents/" + url.PathEscape(name)
}

// readAgent reads one agent, refusing a missing one as am.not_found.
func readAgent(ctx context.Context, client agentmanager.Client, request module.Request, project, name string) (
	agent, error) {
	var found agent
	if err := client.Get(ctx, agentPath(request, project, name), &found); err != nil {
		return agent{}, callFailed(err, "show the agent "+name+" in the "+project+" project",
			request.Context.Endpoint, agentListRecovery(project))
	}
	if found.ProjectName == "" {
		found.ProjectName = project
	}
	return found, nil
}

// agentList answers "choreo am agent list".
func agentList(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := noArguments(command.Flags().Args(), "Run choreo am agent list."); err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		agents, err := readAll[agent](ctx, client, projectPath(request, project)+"/agents", "agents")
		if err != nil {
			return result.Result{}, callFailed(err, "list the agents of the "+project+" project",
				request.Context.Endpoint, projectListRecovery)
		}
		report := result.New(AgentsSchema).
			With("project", "Project", project).
			With("count", "Agents", strconv.Itoa(len(agents))).
			WithColumn("name", "Name").
			WithColumn("interface", "Interface").
			WithColumn("language", "Language").
			WithColumn("path", "Path").
			WithColumn("created", "Created")
		for _, a := range agents {
			report = report.WithRow(a.Name, a.interfaceName(), a.language(), orDash(a.Provisioning.Repository.AppPath),
				orDash(a.CreatedAt))
		}
		next := "Run choreo am agent show <agent> --project " + project + " to see one agent."
		if len(agents) == 0 {
			next = "The " + project + " project has no agents. Run choreo am agent create <name> --project " + project +
				" --repo <url> --branch <branch> --path <dir> --language python --language-version 3.11 --run-command <command> to create one."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// agentShow answers "choreo am agent show <agent>".
func agentShow(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the agent to show", "choreo am agent list",
			"Run choreo am agent show <agent>.")
		if err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		found, err := readAgent(ctx, client, request, project, name)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(AgentSchema).
			With("name", "Name", found.Name).
			With("displayName", "Display name", orDash(found.DisplayName)).
			With("project", "Project", found.ProjectName).
			With("interface", "Interface", found.interfaceName()).
			With("language", "Language", found.language()).
			With("repo", "Repository", orDash(found.Provisioning.Repository.URL)).
			With("branch", "Branch", orDash(found.Provisioning.Repository.Branch)).
			With("path", "Path", orDash(found.Provisioning.Repository.AppPath)).
			With("created", "Created", orDash(found.CreatedAt))
		return withConsoleURL(report, request, found.ProjectName, found.Name).
			With(NextField, "Next", "Run choreo am agent deployment show "+found.Name+" --project "+project+
				" to see where it runs."), nil
	}
}

// agentCreateFlags are agent create's flags.
type agentCreateFlags struct {
	projectFlag
	repo            string
	branch          string
	path            string
	language        string
	languageVersion string
	runCommand      string
	interfaceType   string
	port            int
	basePath        string
	displayName     string
	description     string
	envVars         []string
}

func (f *agentCreateFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	flags := command.Flags()
	flags.StringVar(&f.repo, "repo", "", "The agent's GitHub repository, such as https://github.com/wso2/cloud-samples.")
	flags.StringVar(&f.branch, "branch", "", "The branch to build.")
	flags.StringVar(&f.path, "path", "", "The agent's folder in the repository, such as customer-support-agent/agent.")
	flags.StringVar(&f.language, "language", "", "The buildpack language, such as python.")
	flags.StringVar(&f.languageVersion, "language-version", "", "The language version, such as 3.11.")
	flags.StringVar(&f.runCommand, "run-command", "",
		"The command that starts the agent, such as \"python main.py\". Required for every language but ballerina.")
	flags.StringVar(&f.interfaceType, "interface", "chat",
		"How the agent is called: chat (the platform's chat interface), custom or a2a.")
	flags.IntVar(&f.port, "port", 0, "The port the agent listens on. Required for custom and a2a.")
	flags.StringVar(&f.basePath, "base-path", "", "The base path of a custom interface. Defaults to /.")
	flags.StringVar(&f.displayName, "display-name", "", "The agent's display name. Defaults to its name.")
	flags.StringVar(&f.description, "description", "", "A description of the agent.")
	flags.StringArrayVar(&f.envVars, "env-var", nil,
		"An environment variable to give the agent, as KEY=VALUE; repeat for more. Not for secrets.")
}

// envVarKey is what an environment variable's name may be.
var envVarKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// parseEnvVars reads --env-var KEY=VALUE pairs, refusing a malformed one
// without echoing its value.
func parseEnvVars(pairs []string) ([]map[string]any, error) {
	parsed := make([]map[string]any, 0, len(pairs))
	for _, pair := range pairs {
		key, value, found := strings.Cut(pair, "=")
		if !found || !envVarKey.MatchString(key) {
			name := key
			if !found {
				name = "a value without ="
			}
			return nil, problem.New(problem.CategoryUsage, "am.invalid_env_var",
				"--env-var takes KEY=VALUE with a key of letters, digits and underscores, and was given "+name).
				WithRecovery("Pass each variable as --env-var KEY=VALUE, such as --env-var LOG_LEVEL=info.")
		}
		parsed = append(parsed, map[string]any{"key": key, "value": value, "isSensitive": false})
	}
	return parsed, nil
}

// createAgentRequest is the body of POST .../agents for a platform-hosted
// agent built by a buildpack, as the console sends it
// (buildAgentPayload.ts, buildAgentCreationPayload).
func createAgentRequest(name string, flags *agentCreateFlags, env []map[string]any) (map[string]any, error) {
	subType, known := interfaces[flags.interfaceType]
	if !known {
		return nil, usageProblem("--interface "+flags.interfaceType+" is not one of chat, custom or a2a",
			"Leave --interface out for the chat interface, or give custom or a2a with --port <port>.")
	}
	inputInterface := map[string]any{"type": "HTTP"}
	switch flags.interfaceType {
	case "custom":
		basePath := flags.basePath
		if basePath == "" {
			basePath = "/"
		}
		inputInterface["port"] = flags.port
		inputInterface["basePath"] = basePath
		inputInterface["schema"] = map[string]any{"path": ""}
	case "a2a":
		inputInterface["port"] = flags.port
	}
	if flags.interfaceType != "chat" && flags.port <= 0 {
		return nil, usageProblem("a "+flags.interfaceType+" agent needs the port it listens on",
			"Pass --port <port>.")
	}
	buildpack := map[string]any{"language": flags.language, "runCommand": flags.runCommand}
	// Ballerina reads its version from Ballerina.toml, so the console sends
	// none for it.
	if flags.language != "ballerina" {
		buildpack["languageVersion"] = flags.languageVersion
	}
	displayName := flags.displayName
	if displayName == "" {
		displayName = name
	}
	body := map[string]any{
		"name":        name,
		"displayName": displayName,
		"provisioning": map[string]any{
			"type": "internal",
			"repository": map[string]any{
				"url": flags.repo, "branch": flags.branch, "appPath": appPath(flags.path), "secretRef": nil,
			},
		},
		"agentType":      map[string]any{"type": "agent-api", "subType": subType},
		"build":          map[string]any{"type": "buildpack", "buildpack": buildpack},
		"configurations": map[string]any{"env": env, "files": []any{}, "enableAutoInstrumentation": true},
		"inputInterface": inputInterface,
	}
	if flags.description != "" {
		body["description"] = flags.description
	}
	return body, nil
}

// appPath is the agent's folder as Agent Manager stores it: rooted at the
// repository, so customer-support-agent/agent becomes
// /customer-support-agent/agent.
func appPath(path string) string {
	path = strings.Trim(strings.TrimSpace(path), "/")
	return "/" + path
}

// agentCreate answers "choreo am agent create <name>". Agent Manager starts the
// first build on its own, and a succeeded build deploys itself, so the
// command does not wait.
func agentCreate(command *cobra.Command, flags *agentCreateFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		name, err := exactlyOneArgument(command.Flags().Args(), "name the agent to create", "choreo am agent list",
			"Run choreo am agent create <name> --repo <url> --branch <branch> --path <dir> --language <language> "+
				"--language-version <version>.")
		if err != nil {
			return result.Result{}, err
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		env, err := parseEnvVars(flags.envVars)
		if err != nil {
			return result.Result{}, err
		}
		// Agent Manager asks both of every language but Ballerina, which reads
		// them from Ballerina.toml (utils.go, validateAgentBuild).
		if flags.language != "ballerina" && flags.languageVersion == "" {
			return result.Result{}, usageProblem("a "+flags.language+" agent needs its language version",
				"Pass --language-version, such as --language-version 3.11 for Python.")
		}
		if flags.language != "ballerina" && strings.TrimSpace(flags.runCommand) == "" {
			return result.Result{}, usageProblem("a "+flags.language+" agent needs the command that starts it",
				"Pass --run-command, such as --run-command \"python main.py\" for Python.")
		}
		body, err := createAgentRequest(name, flags, env)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		var created agent
		if err := client.Post(ctx, projectPath(request, project)+"/agents", body, &created); err != nil {
			return result.Result{}, agentCreateFailed(err, name, project, request.Context.Endpoint)
		}
		report := result.New(AgentCreatedSchema).
			With("name", "Name", name).
			With("project", "Project", project).
			With("interface", "Interface", flags.interfaceType).
			With("repo", "Repository", flags.repo).
			With("branch", "Branch", flags.branch).
			With("path", "Path", appPath(flags.path)).
			With("state", "State", stateBuilding)
		return withConsoleURL(report, request, project, name).
			With(NextField, "Next", "Its first build has started and deploys itself when it succeeds. Run choreo am "+
				"agent deployment show "+name+" --project "+project+" to follow it."), nil
	}
}

// agentCreateFailed states a refused create, telling a taken name from the
// rest.
func agentCreateFailed(err error, name, project, endpoint string) error {
	var refusal agentmanager.Failure
	if errors.As(err, &refusal) && refusal.Status == http.StatusConflict && refusal.Code != "ENVIRONMENT_HAS_NO_GATEWAY" {
		// Agent names are unique across the organization, not the project
		// (agent_manager.go, CreateAgent), so the agent may be in another.
		return problem.New(problem.CategoryConflict, "am.agent_exists",
			"the organization already has an agent named "+name+", in this or another project: "+
				refusalWords(refusal)).
			WithRecovery("Pick another name; agent names are unique across the organization's projects. Run choreo " +
				"am agent list --project " + project + " to see this project's agents.")
	}
	return callFailed(err, "create the agent "+name+" in the "+project+" project", endpoint, projectListRecovery)
}
