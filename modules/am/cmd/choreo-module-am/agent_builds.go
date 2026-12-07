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
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// BuildsSchema, BuildSchema and BuildLogsSchema identify an agent's build
// listing, one build, and one build's log.
const (
	BuildsSchema    = "am.builds/v1"
	BuildSchema     = "am.build/v1"
	BuildLogsSchema = "am.buildLogs/v1"
)

// buildFields are one build's fields, in display order.
var buildFields = []string{"name", "agent", "status", "commit", "started", "finished", NextField}

// buildLogsPath is the observer's build-log route. It answers the build's
// workflow run, oldest line first, at most 1000 lines.
const buildLogsPath = "/api/v1/build-logs"

// shortCommitLength is how much of a commit a listing shows.
const shortCommitLength = 12

// agentBuild is one build of an agent as Agent Manager answers it.
type agentBuild struct {
	Name       string `json:"buildName"`
	Status     string `json:"status"`
	StartedAt  string `json:"startedAt"`
	EndedAt    string `json:"endedAt"`
	ImageID    string `json:"imageId"`
	Parameters struct {
		CommitID string `json:"commitId"`
	} `json:"buildParameters"`
}

// inProgress reports whether the build has yet to finish.
func (b agentBuild) inProgress() bool { return b.Status == "Pending" || b.Status == "Running" }

// succeeded reports whether the build finished with an image to deploy.
// Agent Manager spells a finished build Succeeded or Completed.
func (b agentBuild) succeeded() bool {
	return (b.Status == "Succeeded" || b.Status == "Completed") && b.ImageID != ""
}

func (b agentBuild) shortCommit() string {
	if len(b.Parameters.CommitID) > shortCommitLength {
		return b.Parameters.CommitID[:shortCommitLength]
	}
	return orDash(b.Parameters.CommitID)
}

func buildsPath(request module.Request, project, agentName string) string {
	return agentPath(request, project, agentName) + "/builds"
}

// buildListRecovery names the command that lists an agent's builds.
func buildListRecovery(agentName, project string) string {
	return "Run choreo am agent build list " + agentName + " --project " + project + " to see its builds."
}

// listAgentBuilds reads every build of an agent, newest first.
func listAgentBuilds(ctx context.Context, client agentmanager.Client, request module.Request, project,
	agentName string) ([]agentBuild, error) {
	builds, err := readAll[agentBuild](ctx, client, buildsPath(request, project, agentName), "builds")
	if err != nil {
		return nil, callFailed(err, "list the builds of the agent "+agentName, request.Context.Endpoint,
			agentListRecovery(project))
	}
	slices.SortStableFunc(builds, func(a, b agentBuild) int {
		switch {
		case later(a.StartedAt, b.StartedAt):
			return -1
		case later(b.StartedAt, a.StartedAt):
			return 1
		}
		return 0
	})
	return builds, nil
}

// readBuild reads one build, refusing a missing one as am.build_not_found.
func readBuild(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	buildName string) (agentBuild, error) {
	var found agentBuild
	if err := client.Get(ctx, buildsPath(request, project, agentName)+"/"+url.PathEscape(buildName),
		&found); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return agentBuild{}, problem.New(problem.CategoryNotFound, "am.build_not_found",
				"the agent "+agentName+" has no build named "+buildName).
				WithRecovery(buildListRecovery(agentName, project))
		}
		return agentBuild{}, callFailed(err, "show the build "+buildName+" of the agent "+agentName,
			request.Context.Endpoint, buildListRecovery(agentName, project))
	}
	if found.Name == "" {
		found.Name = buildName
	}
	return found, nil
}

// buildNext is what to run after reading a build.
func buildNext(agentName, project string, b agentBuild) string {
	switch {
	case b.inProgress():
		return "Run choreo am agent build show " + agentName + " " + b.Name + " --project " + project +
			" again to follow it."
	case b.Status == "Failed":
		return "Run choreo am agent build logs " + agentName + " " + b.Name + " --project " + project +
			" to see why it failed."
	default:
		// A succeeded build publishes its image to the pipeline's first
		// environment itself (build_publisher_service.go, PublishWorkload).
		return "It deploys itself to the first environment. Run choreo am agent deployment show " + agentName +
			" --project " + project + " to follow it."
	}
}

func buildReport(agentName, project string, b agentBuild) result.Result {
	return result.New(BuildSchema).
		With("name", "Name", b.Name).
		With("agent", "Agent", agentName).
		With("status", "Status", orDash(b.Status)).
		With("commit", "Commit", orDash(b.Parameters.CommitID)).
		With("started", "Started", orDash(b.StartedAt)).
		With("finished", "Finished", orDash(b.EndedAt)).
		With(NextField, "Next", buildNext(agentName, project, b))
}

// buildRunFlags are agent build run's flags.
type buildRunFlags struct {
	projectFlag
	waitFlags
}

func (f *buildRunFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	f.waitFlags.bind(command, "the build finishes")
}

// buildRun answers "choreo am agent build run <agent>". It builds the head of
// the agent's branch, as the console's Trigger a Build does.
func buildRun(command *cobra.Command, flags *buildRunFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent to build", "choreo am agent list",
			"Run choreo am agent build run <agent>.")
		if err != nil {
			return result.Result{}, err
		}
		if err := flags.validate(); err != nil {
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
		var started agentBuild
		if err := client.Post(ctx, buildsPath(request, project, agentName), nil, &started); err != nil {
			return result.Result{}, callFailed(err, "start a build of the agent "+agentName, request.Context.Endpoint,
				agentListRecovery(project))
		}
		if !flags.wait || started.Name == "" {
			return buildReport(agentName, project, started), nil
		}
		found := started
		err = poll(ctx, flags.timeout, func() (bool, error) {
			read, err := readBuild(ctx, client, request, project, agentName, started.Name)
			if err != nil {
				return false, err
			}
			found = read
			return !found.inProgress(), nil
		})
		if errors.Is(err, errWaitTimeout) {
			return result.Result{}, problem.New(problem.CategoryProductService, "am.wait_timeout",
				"the build "+found.Name+" of the agent "+agentName+" was still "+orDash(found.Status)+" after "+
					flags.timeout.String()).
				WithRecovery("Run choreo am agent build show " + agentName + " " + found.Name + " --project " + project +
					" to follow it.")
		}
		if err != nil {
			return result.Result{}, err
		}
		if found.Status == "Failed" {
			return result.Result{}, problem.New(problem.CategoryProductService, "am.build_failed",
				"the build "+found.Name+" of the agent "+agentName+" failed").
				WithRecovery("Run choreo am agent build logs " + agentName + " " + found.Name + " --project " + project +
					" to see why.")
		}
		return buildReport(agentName, project, found), nil
	}
}

// buildList answers "choreo am agent build list <agent>".
func buildList(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent whose builds to list",
			"choreo am agent list", "Run choreo am agent build list <agent>.")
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
		builds, err := listAgentBuilds(ctx, client, request, project, agentName)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(BuildsSchema).
			With("agent", "Agent", agentName).
			With("count", "Builds", strconv.Itoa(len(builds))).
			WithColumn("name", "Name").
			WithColumn("status", "Status").
			WithColumn("commit", "Commit").
			WithColumn("started", "Started").
			WithColumn("finished", "Finished")
		for _, b := range builds {
			report = report.WithRow(b.Name, orDash(b.Status), b.shortCommit(), orDash(b.StartedAt), orDash(b.EndedAt))
		}
		next := "Run choreo am agent build show " + agentName + " <build> --project " + project + " to see one build."
		if len(builds) == 0 {
			next = "It has no builds yet. Run choreo am agent build run " + agentName + " --project " + project +
				" to start one."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// buildShow answers "choreo am agent build show <agent> <build>".
func buildShow(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, buildName, err := exactlyTwoArguments(command.Flags().Args(),
			"name the agent and the build to show", "Run choreo am agent build show <agent> <build>.")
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
		found, err := readBuild(ctx, client, request, project, agentName, buildName)
		if err != nil {
			return result.Result{}, err
		}
		return buildReport(agentName, project, found), nil
	}
}

// buildLogsFlags are agent build logs' flags.
type buildLogsFlags struct {
	projectFlag
	tail int
}

func (f *buildLogsFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	command.Flags().IntVar(&f.tail, "tail", 0, "Show only the last this many lines. Defaults to the whole log.")
}

// requireObserver refuses a command that reads logs when the context records
// no observer, before anything is asked of the shell.
func requireObserver(request module.Request) error {
	if request.Context.GatewayEndpoint != "" {
		return nil
	}
	return problem.New(problem.CategoryUsage, "am.observability_not_recorded",
		"the selected context records no observer URL for the am product, so logs have nowhere to be read from").
		WithRecovery("Run choreo login on a Choreo Cloud context to record it, or choreo context product add am --url " +
			"<agent management API URL> --gateway <observer URL> --replace on any other, then run this command " +
			"again.")
}

// buildLogs answers "choreo am agent build logs <agent> <build>".
//
// The build is read from the API first, which proves it is this agent's. The
// log is then read from the observer, recorded on the context as the
// product's gateway, presented the token the API is called with: both are
// the same resource server.
func buildLogs(command *cobra.Command, flags *buildLogsFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, buildName, err := exactlyTwoArguments(command.Flags().Args(),
			"name the agent and the build whose log to show", "Run choreo am agent build logs <agent> <build>.")
		if err != nil {
			return result.Result{}, err
		}
		if flags.tail < 0 {
			return result.Result{}, usageProblem("--tail "+strconv.Itoa(flags.tail)+" is not a number of lines",
				"Give --tail a positive number, or leave it out to see the whole log.")
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		if err := requireObserver(request); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		found, err := readBuild(ctx, client, request, project, agentName, buildName)
		if err != nil {
			return result.Result{}, err
		}
		organization := request.Context.OrganizationID
		if organization == "" {
			organization = defaultOrganization
		}
		var answer struct {
			Logs []struct {
				Timestamp string `json:"timestamp"`
				Log       string `json:"log"`
			} `json:"logs"`
		}
		observer := agentmanager.Client{Endpoint: request.Context.GatewayEndpoint, Token: client.Token,
			HTTP: client.HTTP}
		query := "?organization=" + url.QueryEscape(organization) + "&buildName=" + url.QueryEscape(found.Name)
		if err := observer.Get(ctx, buildLogsPath+query, &answer); err != nil {
			return result.Result{}, callFailed(err, "read the log of the build "+found.Name+" from the observer",
				request.Context.GatewayEndpoint, buildListRecovery(agentName, project))
		}
		lines := make([]string, 0, len(answer.Logs))
		for _, entry := range answer.Logs {
			line := strings.TrimRight(entry.Log, "\n")
			if entry.Timestamp != "" {
				line = entry.Timestamp + " " + line
			}
			lines = append(lines, line)
		}
		count := strconv.Itoa(len(lines))
		if flags.tail > 0 && flags.tail < len(lines) {
			count = fmt.Sprintf("%d of %d", flags.tail, len(lines))
			lines = lines[len(lines)-flags.tail:]
		}
		next := buildNext(agentName, project, found)
		if len(lines) == 0 {
			next = "There is no output yet; it appears once the build runs. Run choreo am agent build show " + agentName +
				" " + found.Name + " --project " + project + " to see its status."
		}
		return result.New(BuildLogsSchema).
			With("build", "Build", found.Name).
			With("agent", "Agent", agentName).
			With("lines", "Lines", count).
			With("log", "Log", orDash(strings.Join(lines, "\n"))).
			With(NextField, "Next", next), nil
	}
}

// exactlyTwoArguments proves a command line names exactly two positional
// arguments, such as an agent and one of its builds.
func exactlyTwoArguments(positional []string, message, recovery string) (string, string, error) {
	if len(positional) == 2 {
		return positional[0], positional[1], nil
	}
	if len(positional) < 2 {
		return "", "", usageProblem(message, recovery)
	}
	return "", "", usageProblem(fmt.Sprintf("this command takes two arguments, and was given %d",
		len(positional)), recovery)
}
