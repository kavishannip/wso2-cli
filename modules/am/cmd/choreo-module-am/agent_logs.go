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
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// AgentLogsSchema identifies an agent's runtime log in one environment.
const AgentLogsSchema = "am.agentLogs/v1"

// runtimeLogsPath is the observer's runtime-log route, the one the console's
// Logs page reads. It takes the organization, project, agent and environment
// by name.
const runtimeLogsPath = "/api/v1/logs"

// defaultLogTail is how many of the newest lines agent logs shows when --tail
// is not given, as intg integration logs.
const defaultLogTail = 100

// logsQueryLimit is how many lines one read asks for when --tail is 0.
const logsQueryLimit = 1000

// maxLogWindow is the longest --since the observer accepts
// (handlers.go, maxLogRangeDays).
const maxLogWindow = 14 * 24 * time.Hour

// agentLogsFlags are agent logs' flags.
type agentLogsFlags struct {
	projectFlag
	env   string
	since string
	tail  int
}

func (f *agentLogsFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	flags := command.Flags()
	flags.StringVar(&f.env, "env", "",
		"The environment to read its logs in. Defaults to where the project's pipeline starts.")
	flags.StringVar(&f.since, "since", "1h", "How far back to look, such as 15m or 24h; at most 14 days.")
	flags.IntVar(&f.tail, "tail", defaultLogTail,
		"Show only the newest this many lines; 0 shows every line in the window, up to 1000.")
}

// agentLogs answers "choreo am agent logs <agent>".
//
// The agent is read from the API first, which proves it exists in the
// project. Its log is then read from the observer, recorded on the context as
// the product's gateway, presented the token the API is called with.
func agentLogs(command *cobra.Command, flags *agentLogsFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent whose logs to show",
			"choreo am agent list", "Run choreo am agent logs <agent> [--since <duration>] [--tail <n>].")
		if err != nil {
			return result.Result{}, err
		}
		since, err := time.ParseDuration(flags.since)
		if err != nil || since <= 0 || since > maxLogWindow {
			return result.Result{}, usageProblem("--since "+flags.since+" is not a length of time up to 14 days",
				"Give --since as a duration such as 15m, 1h or 24h, at most 336h.")
		}
		if flags.tail < 0 {
			return result.Result{}, usageProblem("--tail "+strconv.Itoa(flags.tail)+" is not a number of lines",
				"Give --tail a positive number, or 0 for every line in the window.")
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
		if _, err := readAgent(ctx, client, request, project, agentName); err != nil {
			return result.Result{}, err
		}
		environment := flags.env
		if environment == "" {
			if environment, err = entryEnvironment(ctx, client, request, project, ""); err != nil {
				return result.Result{}, err
			}
		}
		end := time.Now().UTC().Truncate(time.Second)
		lines, total, err := readRuntimeLogs(ctx, client, request, project, agentName, environment, end.Add(-since),
			end, flags.tail)
		if err != nil {
			return result.Result{}, err
		}
		next := "Run choreo am agent logs " + agentName + " --project " + project + " --env " + environment +
			" --since <duration> to look further back."
		if len(lines) == 0 {
			next = "There is no output in that time. Run choreo am agent deployment show " + agentName + " --project " +
				project + " --env " + environment + " to see whether it runs there."
		}
		return result.New(AgentLogsSchema).
			With("agent", "Agent", agentName).
			With("environment", "Environment", environment).
			With("since", "Since", since.String()).
			With("lines", "Lines", lineCount(len(lines), total)).
			With("log", "Log", orDash(strings.Join(lines, "\n"))).
			With(NextField, "Next", next), nil
	}
}

// readRuntimeLogs reads the agent's log lines in the environment between
// start and end, oldest first. With tail it asks for the newest tail lines,
// newest first, and turns them around. It returns the lines and how many the
// observer matched.
func readRuntimeLogs(ctx context.Context, client agentmanager.Client, request module.Request, project,
	agentName, environment string, start, end time.Time, tail int) ([]string, int, error) {
	order, limit := "asc", logsQueryLimit
	if tail > 0 {
		order, limit = "desc", min(tail, logsQueryLimit)
	}
	organization := request.Context.OrganizationID
	if organization == "" {
		organization = defaultOrganization
	}
	query := url.Values{
		"organization": {organization},
		"project":      {project},
		"agent":        {agentName},
		"environment":  {environment},
		"startTime":    {start.UTC().Format(time.RFC3339)},
		"endTime":      {end.UTC().Format(time.RFC3339)},
		"limit":        {strconv.Itoa(limit)},
		"sortOrder":    {order},
	}
	var answer struct {
		Logs []struct {
			Timestamp string `json:"timestamp"`
			Log       string `json:"log"`
		} `json:"logs"`
		TotalCount int `json:"totalCount"`
	}
	observer := agentmanager.Client{Endpoint: request.Context.GatewayEndpoint, Token: client.Token, HTTP: client.HTTP}
	if err := observer.Get(ctx, runtimeLogsPath+"?"+query.Encode(), &answer); err != nil {
		return nil, 0, callFailed(err, "read the logs of the agent "+agentName+" in "+environment+" from the observer",
			request.Context.GatewayEndpoint, agentListRecovery(project))
	}
	lines := make([]string, len(answer.Logs))
	for i, entry := range answer.Logs {
		line := strings.TrimRight(entry.Log, "\n")
		if entry.Timestamp != "" {
			line = entry.Timestamp + " " + line
		}
		lines[i] = line
	}
	if order == "desc" {
		slices.Reverse(lines)
	}
	return lines, answer.TotalCount, nil
}

// lineCount is how many lines a log result shows, and of how many when the
// observer matched more.
func lineCount(shown, total int) string {
	count := strconv.Itoa(shown)
	if total > shown {
		count += " of " + strconv.Itoa(total)
	}
	return count
}
