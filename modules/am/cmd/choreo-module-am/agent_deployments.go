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
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// DeploymentsSchema and DeploymentSchema identify an agent's deployments in
// every environment and its deployment in one.
const (
	DeploymentsSchema = "am.agentDeployments/v1"
	DeploymentSchema  = "am.agentDeployment/v1"
)

// deploymentFields are one deployment's fields, in display order.
var deploymentFields = []string{"agent", "environment", "state", "reason", "status", "gatewayStatus", "build",
	"deployed", "endpoints", "needsDeploy", ConsoleURLField, TryOutURLField, NextField}

// The normalized states an agent's deployment is in, the same words the
// console's sample deploy judges by (sampleDeploy/kinds/agent.ts): a build is
// running, a deploy is under way, the agent answers, or one of them failed.
// stopped is an agent suspended in the environment, and not-deployed one
// past the pipeline's start that it was never deployed to.
const (
	stateBuilding    = "building"
	stateDeploying   = "deploying"
	stateRunning     = "running"
	stateFailed      = "failed"
	stateStopped     = "stopped"
	stateNotDeployed = "not-deployed"
)

// agentDeployment is an agent's deployment in one environment.
type agentDeployment struct {
	ImageID             string `json:"imageId"`
	Status              string `json:"status"`
	LastDeployed        string `json:"lastDeployed"`
	GatewayStatus       string `json:"gatewayStatus"`
	GatewayStatusReason string `json:"gatewayStatusReason"`
	Endpoints           []struct {
		Name       string `json:"name"`
		URL        string `json:"url"`
		Visibility string `json:"visibility"`
	} `json:"endpoints"`
}

// running reports whether the deployment answers: the workload is active and
// its gateway route, when it has one, is deployed. The status spellings are
// the ones the console accepts.
func (d agentDeployment) running() bool {
	status := strings.ToLower(d.Status)
	return (status == "active" || status == "ready" || status == "deployed") &&
		(d.GatewayStatus == "" || strings.EqualFold(d.GatewayStatus, "DEPLOYED"))
}

func (d agentDeployment) endpointsText() string {
	parts := make([]string, 0, len(d.Endpoints))
	for _, e := range d.Endpoints {
		parts = append(parts, orDash(e.Name)+": "+e.URL+" ("+orDash(e.Visibility)+")")
	}
	return orDash(strings.Join(parts, "; "))
}

// judge is the normalized state of a deployment and why, given the agent's
// newest build when one is known. A failed newest build fails the agent, as
// the console judges it, since what it would deploy never will be.
func judge(d *agentDeployment, newest *agentBuild) (string, string) {
	if newest != nil && newest.Status == "Failed" {
		return stateFailed, "the build " + newest.Name + " failed"
	}
	if d != nil {
		switch {
		case strings.EqualFold(d.GatewayStatus, "FAILED"):
			return stateFailed, "its gateway route failed: " + orDash(d.GatewayStatusReason)
		case strings.EqualFold(d.Status, "failed"):
			return stateFailed, "the deployment failed"
		case d.running():
			return stateRunning, ""
		case strings.EqualFold(d.Status, "suspended"):
			return stateStopped, "the agent is stopped in this environment"
		}
	}
	if newest != nil && newest.inProgress() {
		return stateBuilding, "the build " + newest.Name + " is " + strings.ToLower(newest.Status)
	}
	return stateDeploying, ""
}

func deploymentsPath(request module.Request, project, agentName string) string {
	return agentPath(request, project, agentName) + "/deployments"
}

// readDeployments reads an agent's deployments, keyed by environment.
func readDeployments(ctx context.Context, client agentmanager.Client, request module.Request, project,
	agentName string) (map[string]agentDeployment, error) {
	deployments := map[string]agentDeployment{}
	if err := client.Get(ctx, deploymentsPath(request, project, agentName), &deployments); err != nil {
		return nil, callFailed(err, "read the deployments of the agent "+agentName, request.Context.Endpoint,
			agentListRecovery(project))
	}
	return deployments, nil
}

// builtFrom is the build whose image the deployment runs, or "-".
func builtFrom(d *agentDeployment, builds []agentBuild) string {
	if d == nil || d.ImageID == "" {
		return "-"
	}
	if index := slices.IndexFunc(builds, func(b agentBuild) bool { return b.ImageID == d.ImageID }); index >= 0 {
		return builds[index].Name
	}
	return "-"
}

// binding is an agent's LLM or MCP binding, as its own read answers it.
type binding struct {
	UUID      string `json:"uuid"`
	Name      string `json:"name"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
	// EnvMappings holds the binding's per-environment settings, of which
	// only which environments it names is read.
	EnvMappings map[string]json.RawMessage `json:"envMappings"`
}

// needsDeploy reports whether a binding of the agent changed after the
// environment was last deployed, so the running agent does not have it yet
// (planning ticket 17). Agent Manager keeps no such flag; it reports each
// binding's updatedAt and the deployment's lastDeployed. The listings carry
// createdAt only, so each binding is read for its updatedAt.
func needsDeploy(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment string, d *agentDeployment) (bool, error) {
	if d == nil || d.LastDeployed == "" {
		return false, nil
	}
	for _, kind := range []string{"model-configs", "mcp-configs"} {
		path := agentPath(request, project, agentName) + "/" + kind
		listed, err := readAll[binding](ctx, client, path, "configs")
		if err != nil {
			return false, callFailed(err, "list the bindings of the agent "+agentName, request.Context.Endpoint,
				agentListRecovery(project))
		}
		for _, b := range listed {
			var found binding
			if err := client.Get(ctx, path+"/"+url.PathEscape(b.UUID), &found); err != nil {
				return false, callFailed(err, "read the binding "+b.Name+" of the agent "+agentName,
					request.Context.Endpoint, agentListRecovery(project))
			}
			if _, mapped := found.EnvMappings[environment]; len(found.EnvMappings) > 0 && !mapped {
				continue
			}
			changed := found.UpdatedAt
			if changed == "" {
				changed = b.CreatedAt
			}
			if later(changed, d.LastDeployed) {
				return true, nil
			}
		}
	}
	return false, nil
}

// deploymentView is everything deployment show reports for one environment.
type deploymentView struct {
	agent       string
	project     string
	environment string
	deployment  *agentDeployment
	builds      []agentBuild
	needsDeploy bool
	// request carries the console and organization the links are built from.
	request module.Request
	// entry is where the project's pipeline starts, the one environment a
	// deploy lands in; empty when it is not known.
	entry string
}

func (v deploymentView) newest() *agentBuild {
	if len(v.builds) == 0 {
		return nil
	}
	return &v.builds[0]
}

func (v deploymentView) report() result.Result {
	state, reason := judge(v.deployment, v.newest())
	if v.deployment == nil && v.entry != "" && v.environment != v.entry {
		state, reason = stateNotDeployed, "nothing is deployed in "+v.environment+"; deploys land in "+v.entry+
			", where the project's pipeline starts"
	}
	status, gatewayStatus, deployed, endpoints := "not-deployed", "-", "-", "-"
	if d := v.deployment; d != nil {
		status, gatewayStatus, deployed, endpoints = orDash(d.Status), orDash(d.GatewayStatus),
			orDash(d.LastDeployed), d.endpointsText()
	}
	report := result.New(DeploymentSchema).
		With("agent", "Agent", v.agent).
		With("environment", "Environment", v.environment).
		With("state", "State", state).
		With("reason", "Reason", orDash(reason)).
		With("status", "Status", status).
		With("gatewayStatus", "Gateway status", gatewayStatus).
		With("build", "Build", builtFrom(v.deployment, v.builds)).
		With("deployed", "Deployed", deployed).
		With("endpoints", "Endpoints", endpoints).
		With("needsDeploy", "Needs deploy", strconv.FormatBool(v.needsDeploy))
	report = withConsoleURL(report, v.request, v.project, v.agent)
	// Try It chats with a running agent, so it is linked only then.
	if link := tryOutURL(v.request, v.project, v.agent, v.environment); link != "" && state == stateRunning {
		report = report.With(TryOutURLField, "Try It", link)
	}
	return report.With(NextField, "Next", v.next(state))
}

// next is what to run after reading the deployment.
func (v deploymentView) next(state string) string {
	show := "choreo am agent deployment show " + v.agent + " --project " + v.project
	switch state {
	case stateBuilding, stateDeploying:
		return "Run " + show + " again until it reads running."
	case stateFailed:
		if newest := v.newest(); newest != nil && newest.Status == "Failed" {
			return "Run choreo am agent build logs " + v.agent + " " + newest.Name + " --project " + v.project +
				" to see why it failed."
		}
		return "Run choreo am agent deploy " + v.agent + " --project " + v.project + " --wait to deploy it again."
	case stateStopped:
		return "Start it again in the AI & Agent Management console; this module cannot start a stopped agent yet."
	case stateNotDeployed:
		return "Run " + show + " --env " + v.entry + " to see it where its deploys land. Promote it to " +
			v.environment + " in the AI & Agent Management console; this module cannot promote yet."
	}
	if v.needsDeploy {
		return "A binding changed after the last deploy. Run choreo am agent deploy " + v.agent + " --project " +
			v.project + " --wait so the agent picks it up."
	}
	return v.agent + " is running in " + v.environment + ". Run choreo am agent chat " + v.agent + " --project " +
		v.project + " --env " + v.environment + " --message <text> to talk to a chat agent; another answers at its " +
		"endpoint above."
}

// readView reads the deployment, the builds and the bindings for one
// environment of an agent.
func readView(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment string) (deploymentView, error) {
	view := deploymentView{agent: agentName, project: project, environment: environment, request: request}
	deployments, err := readDeployments(ctx, client, request, project, agentName)
	if err != nil {
		return deploymentView{}, err
	}
	if d, found := deployments[environment]; found {
		view.deployment = &d
	}
	if view.builds, err = listAgentBuilds(ctx, client, request, project, agentName); err != nil {
		return deploymentView{}, err
	}
	if view.needsDeploy, err = needsDeploy(ctx, client, request, project, agentName, environment,
		view.deployment); err != nil {
		return deploymentView{}, err
	}
	return view, nil
}

// entryEnvironment is the environment the agent's deploys land in: the start
// of its project's pipeline. A named one must be it, since Agent Manager
// deploys only there and promotion is not this module's yet.
func entryEnvironment(ctx context.Context, client agentmanager.Client, request module.Request, project,
	named string) (string, error) {
	lowest, err := projectLowest(ctx, client, request, project)
	if err != nil {
		return "", err
	}
	if len(lowest) == 0 {
		return "", problem.New(problem.CategoryProductService, "am.no_environment",
			"the deployment pipeline of the "+project+" project names no environment to deploy to").
			WithRecovery("Ask an administrator to give the project a deployment pipeline in the AI & Agent Management " +
				"console.")
	}
	if named != "" && !slices.Contains(lowest, named) {
		return "", problem.New(problem.CategoryUsage, "am.env_not_entry",
			"the agent deploys only to "+lowest[0]+", where the "+project+" project's pipeline starts, and "+
				"--env names "+named).
			WithRecovery("Leave --env out, or pass --env " + lowest[0] + ". Promoting to a later environment is " +
				"not supported by this module yet; use the AI & Agent Management console.")
	}
	if named != "" {
		return named, nil
	}
	return lowest[0], nil
}

// deploymentShowFlags are deployment show's and list's flags.
type deploymentShowFlags struct {
	projectFlag
	env string
}

func (f *deploymentShowFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	command.Flags().StringVar(&f.env, "env", "",
		"The environment to show. Defaults to where the project's pipeline starts.")
}

// deploymentShow answers "choreo am agent deployment show <agent>".
func deploymentShow(command *cobra.Command, flags *deploymentShowFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent whose deployment to show",
			"choreo am agent list", "Run choreo am agent deployment show <agent>.")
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
		entry, err := entryEnvironment(ctx, client, request, project, "")
		if err != nil {
			return result.Result{}, err
		}
		environment := flags.env
		if environment == "" {
			environment = entry
		}
		view, err := readView(ctx, client, request, project, agentName, environment)
		if err != nil {
			return result.Result{}, err
		}
		view.entry = entry
		return view.report(), nil
	}
}

// deploymentList answers "choreo am agent deployment list <agent>".
func deploymentList(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent whose deployments to list",
			"choreo am agent list", "Run choreo am agent deployment list <agent>.")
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
		deployments, err := readDeployments(ctx, client, request, project, agentName)
		if err != nil {
			return result.Result{}, err
		}
		builds, err := listAgentBuilds(ctx, client, request, project, agentName)
		if err != nil {
			return result.Result{}, err
		}
		var newest *agentBuild
		if len(builds) > 0 {
			newest = &builds[0]
		}
		environments := make([]string, 0, len(deployments))
		for environment := range deployments {
			environments = append(environments, environment)
		}
		slices.Sort(environments)
		report := result.New(DeploymentsSchema).
			With("agent", "Agent", agentName).
			WithColumn("environment", "Environment").
			WithColumn("state", "State").
			WithColumn("status", "Status").
			WithColumn("build", "Build").
			WithColumn("deployed", "Deployed")
		for _, environment := range environments {
			d := deployments[environment]
			state, _ := judge(&d, newest)
			report = report.WithRow(environment, state, orDash(d.Status), builtFrom(&d, builds),
				orDash(d.LastDeployed))
		}
		next := "Run choreo am agent deployment show " + agentName + " --project " + project + " --env <environment> " +
			"to see one environment."
		if len(environments) == 0 {
			next = "It is deployed nowhere yet. Run choreo am agent build list " + agentName + " --project " + project +
				" to see its builds."
		}
		return report.With(NextField, "Next", next), nil
	}
}

// agentDeployFlags are agent deploy's flags.
type agentDeployFlags struct {
	projectFlag
	env     string
	build   string
	envVars []string
	waitFlags
}

func (f *agentDeployFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	flags := command.Flags()
	flags.StringVar(&f.env, "env", "",
		"The environment to deploy to. Only where the project's pipeline starts, which is the default.")
	flags.StringVar(&f.build, "build", "",
		"The succeeded build whose image to deploy; choreo am agent build list shows them. Defaults to the newest.")
	flags.StringArrayVar(&f.envVars, "env-var", nil,
		"An environment variable to set on the agent, as KEY=VALUE; repeat for more. Not for secrets.")
	f.waitFlags.bind(command, "the agent is running")
}

// deployImage is the image a deploy runs: the named build's, which must have
// succeeded, or the newest succeeded build's.
func deployImage(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	named string) (agentBuild, error) {
	if named != "" {
		found, err := readBuild(ctx, client, request, project, agentName, named)
		if err != nil {
			return agentBuild{}, err
		}
		if !found.succeeded() {
			return agentBuild{}, problem.New(problem.CategoryUsage, "am.build_not_succeeded",
				"the build "+named+" of the agent "+agentName+" is "+orDash(found.Status)+", so it has no image to "+
					"deploy").
				WithRecovery(buildListRecovery(agentName, project) + " Then name a Succeeded one with --build.")
		}
		return found, nil
	}
	builds, err := listAgentBuilds(ctx, client, request, project, agentName)
	if err != nil {
		return agentBuild{}, err
	}
	for _, b := range builds {
		if b.succeeded() {
			return b, nil
		}
	}
	return agentBuild{}, problem.New(problem.CategoryUsage, "am.no_successful_build",
		"the agent "+agentName+" has no succeeded build to deploy").
		WithRecovery("Run choreo am agent build run " + agentName + " --project " + project + " --wait.")
}

// currentConfiguration is the agent's environment variables and file mounts
// in the environment, in the form a deploy takes them back. A deploy replaces
// the whole set (agent_manager.go, DeployAgent), so it carries them, as the
// console's deploy does. A stored secret goes back as its reference, without
// a value; the platform's own variables are left for it to add again.
func currentConfiguration(ctx context.Context, client agentmanager.Client, request module.Request, project,
	agentName, environment string) ([]map[string]any, []map[string]any, error) {
	var answer struct {
		Configurations struct {
			Env []struct {
				Key         string `json:"key"`
				Value       string `json:"value"`
				IsSensitive bool   `json:"isSensitive"`
				SecretRef   string `json:"secretRef"`
				IsSystem    bool   `json:"isSystem"`
			} `json:"env"`
			Files []map[string]any `json:"files"`
		} `json:"configurations"`
	}
	path := agentPath(request, project, agentName) + "/configurations?environment=" + url.QueryEscape(environment)
	if err := client.Get(ctx, path, &answer); err != nil {
		if isStatus(err, http.StatusNotFound) {
			return nil, nil, nil
		}
		return nil, nil, callFailed(err, "read the configuration of the agent "+agentName, request.Context.Endpoint,
			agentListRecovery(project))
	}
	env := make([]map[string]any, 0, len(answer.Configurations.Env))
	for _, item := range answer.Configurations.Env {
		switch {
		case item.Key == "" || item.IsSystem:
		case item.SecretRef != "" && item.Value == "":
			env = append(env, map[string]any{"key": item.Key, "isSensitive": true, "secretRef": item.SecretRef})
		default:
			env = append(env, map[string]any{"key": item.Key, "value": item.Value, "isSensitive": item.IsSensitive})
		}
	}
	return env, answer.Configurations.Files, nil
}

// withEnvVars sets each --env-var on env, replacing a variable of the same
// key.
func withEnvVars(env, set []map[string]any) []map[string]any {
	for _, variable := range set {
		env = slices.DeleteFunc(env, func(existing map[string]any) bool { return existing["key"] == variable["key"] })
		env = append(env, variable)
	}
	return env
}

// agentDeploy answers "choreo am agent deploy <agent>". It deploys a build's
// image where the project's pipeline starts, with the agent's current
// configuration and bindings. With --wait it waits until that deployment is
// running.
func agentDeploy(command *cobra.Command, flags *agentDeployFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent to deploy", "choreo am agent list",
			"Run choreo am agent deploy <agent>.")
		if err != nil {
			return result.Result{}, err
		}
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		set, err := parseEnvVars(flags.envVars)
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
		environment, err := entryEnvironment(ctx, client, request, project, flags.env)
		if err != nil {
			return result.Result{}, err
		}
		image, err := deployImage(ctx, client, request, project, agentName, flags.build)
		if err != nil {
			return result.Result{}, err
		}
		env, files, err := currentConfiguration(ctx, client, request, project, agentName, environment)
		if err != nil {
			return result.Result{}, err
		}
		env = withEnvVars(env, set)
		before, err := readDeployments(ctx, client, request, project, agentName)
		if err != nil {
			return result.Result{}, err
		}
		body := map[string]any{"imageId": image.ImageID}
		if len(env) > 0 {
			body["env"] = env
		}
		if len(files) > 0 {
			body["files"] = files
		}
		if err := client.Post(ctx, deploymentsPath(request, project, agentName), body, nil); err != nil {
			return result.Result{}, callFailed(err, "deploy the agent "+agentName, request.Context.Endpoint,
				agentListRecovery(project))
		}
		if !flags.wait {
			view, err := readView(ctx, client, request, project, agentName, environment)
			if err != nil {
				return result.Result{}, err
			}
			return view.report(), nil
		}
		return waitForDeploy(ctx, client, request, project, agentName, environment,
			before[environment].LastDeployed, flags.waitFlags)
	}
}

// waitForDeploy polls until the deployment that began after previous is
// running, or has failed, and then until its endpoint answers. It judges the
// deployment alone: a build failing meanwhile is not this deploy's. A failed
// route is final at once; a failed pod is final once it has read failed for
// failedSettle.
//
// Agent Manager reads running once the gateway route is in place, before the
// pod a redeploy replaces has started: on dev a wait reported running while
// the gateway answered 503 for two more minutes. So running here is the
// endpoint answering, as awaitEndpoint probes it, all inside --wait-timeout.
func waitForDeploy(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment, previous string, wait waitFlags) (result.Result, error) {
	started := time.Now()
	var current *agentDeployment
	var failedSince time.Time
	err := poll(ctx, wait.timeout, func() (bool, error) {
		deployments, err := readDeployments(ctx, client, request, project, agentName)
		if err != nil {
			return false, err
		}
		d, found := deployments[environment]
		if !found {
			return false, nil
		}
		current = &d
		if previous != "" && !later(d.LastDeployed, previous) {
			return false, nil
		}
		state, reason := judge(current, nil)
		podFailed := state == stateFailed && !strings.EqualFold(d.GatewayStatus, "FAILED")
		if !podFailed {
			failedSince = time.Time{}
		} else if failedSince.IsZero() {
			failedSince = time.Now()
		}
		switch {
		case state == stateRunning:
			return true, nil
		case podFailed && time.Since(failedSince) < failedSettle:
			return false, nil
		case state == stateFailed:
			return false, problem.New(problem.CategoryProductService, "am.deploy_failed",
				"the agent "+agentName+" failed to deploy to "+environment+": "+reason).
				WithRecovery("Run choreo am agent deployment show " + agentName + " --project " + project +
					" to see where it stands, then deploy it again.")
		}
		return false, nil
	})
	if errors.Is(err, errWaitTimeout) {
		status := "-"
		if current != nil {
			status = orDash(current.Status)
		}
		return result.Result{}, problem.New(problem.CategoryProductService, "am.wait_timeout",
			"the agent "+agentName+" was not running in "+environment+" within "+wait.timeout.String()+
				"; its deployment reads "+status).
			WithRecovery("Run choreo am agent deployment show " + agentName + " --project " + project +
				" to see where it stands.")
	}
	if err != nil {
		return result.Result{}, err
	}
	if err := awaitEndpoint(ctx, client, request, project, agentName, environment, current,
		wait.timeout-time.Since(started), wait.timeout); err != nil {
		return result.Result{}, err
	}
	view, err := readView(ctx, client, request, project, agentName, environment)
	if err != nil {
		return result.Result{}, err
	}
	return view.report(), nil
}

// awaitEndpoint probes the running deployment's endpoint until the gateway
// reaches the agent, for at most remaining, and refuses with am.wait_timeout
// if it never does. A deployment with no endpoint has nothing to probe and
// is running as Agent Manager reads it.
//
// The probe is a GET on the endpoint, the one chat posts its messages under,
// with a test API key as chat sends: the gateway checks the key before it
// passes anything on, so without one it would answer 401 for an agent that
// is not there. A GET starts no conversation and no model call; the gateway
// passes every GET under the endpoint to the agent, so whatever the agent
// answers, a 404 included, shows it is up. Issuing the key replaces the
// caller's earlier test key, as chat and the console's Try It do; when it
// cannot be issued, the probe goes without one. A probe that gets no answer
// at all ends the wait as running: this machine cannot reach the endpoint,
// which a longer wait would not change.
func awaitEndpoint(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment string, d *agentDeployment, remaining, timeout time.Duration) error {
	if d == nil || len(d.Endpoints) == 0 || d.Endpoints[0].URL == "" {
		return nil
	}
	endpoint := d.Endpoints[0].URL
	key, err := issueTestKey(ctx, client, request, project, agentName, environment)
	if err != nil {
		key = issuedKey{}
	}
	answer, err := throughGateway(ctx, key.APIKey != "", remaining, upstreamUnreachable,
		func() (agentmanager.Answer, error) {
			return agentmanager.Probe(ctx, nil, endpoint, key.APIKey)
		})
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil || !upstreamUnreachable(answer) {
		return nil
	}
	return problem.New(problem.CategoryProductService, "am.wait_timeout",
		"AI & Agent Management reports the agent "+agentName+" running in "+environment+", but its endpoint "+endpoint+
			" does not answer yet: within "+timeout.String()+" its gateway answered "+strconv.Itoa(answer.Status)+
			", as it does while the agent is still starting").
		WithRecovery("Run choreo am agent logs " + agentName + " --project " + project + " to see whether it started, " +
			"then choreo am agent deployment show " + agentName + " --project " + project + ". Deploy it again if it " +
			"never does.")
}
