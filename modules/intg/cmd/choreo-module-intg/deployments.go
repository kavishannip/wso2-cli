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
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/intg/internal/platform"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// EnvironmentsSchema identifies the environment listing.
const EnvironmentsSchema = "intg.environments/v1"

// DeploymentsSchema identifies an integration's deployment in every environment.
const DeploymentsSchema = "intg.deployments/v1"

// DeploymentSchema identifies an integration's deployment in one environment.
const DeploymentSchema = "intg.deployment/v1"

// DeploySchema identifies an accepted deploy.
const DeploySchema = "intg.deploy/v1"

// PromotionSchema identifies an accepted promotion.
const PromotionSchema = "intg.promotion/v1"

// StopSchema identifies an accepted stop.
const StopSchema = "intg.stop/v1"

// RedeploySchema identifies an accepted redeploy.
const RedeploySchema = "intg.redeploy/v1"

// notDeployed is the status of an environment an integration has no deployment in.
const notDeployed = "not deployed"

// environment is the part of the API's Environment this module reports. id is
// what the API takes wherever an environment is named.
type environment struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Production bool   `json:"critical"`
	DataPlane  string `json:"dpId"`
}

// deployment is the part of the API's IntegrationDeployment this module
// reports. The API answers an environment with no deployment with an empty
// body, which leaves it zero.
type deployment struct {
	Release      string `json:"releaseId"`
	Status       string `json:"deploymentStatusV2"`
	Cron         string `json:"cron"`
	CronTimezone string `json:"cronTimezone"`
	Build        *struct {
		Name       string `json:"buildId"`
		DeployedAt string `json:"deployedAt"`
		Commit     *struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	} `json:"build"`
}

func (d deployment) deployed() bool { return d.Release != "" }

func (d deployment) status() string {
	if !d.deployed() {
		return notDeployed
	}
	return orDash(d.Status)
}

func (d deployment) buildName() string {
	if d.Build == nil {
		return "-"
	}
	return orDash(d.Build.Name)
}

func (d deployment) commit() string {
	if d.Build == nil || d.Build.Commit == nil {
		return "-"
	}
	return orDash(d.Build.Commit.SHA)
}

func (d deployment) deployedAt() string {
	if d.Build == nil {
		return "-"
	}
	return orDash(d.Build.DeployedAt)
}

func (d deployment) schedule() string {
	if d.Cron == "" {
		return "-"
	}
	if d.CronTimezone == "" {
		return d.Cron
	}
	return d.Cron + " (" + d.CronTimezone + ")"
}

func listEnvironments(ctx context.Context, client platform.Client, endpoint string) ([]environment, error) {
	var listing struct {
		Items []environment `json:"items"`
	}
	if err := client.Get(ctx, "/environments", &listing); err != nil {
		return nil, callFailed(err, "list the environments", endpoint)
	}
	return listing.Items, nil
}

// resolveEnvironment finds the environment ref names, by ID and then, ignoring
// case, by ID or display name, so a user may type what the console shows. An
// unknown one is refused naming the IDs there are, before anything changes.
func resolveEnvironment(environments []environment, ref, flag string) (environment, error) {
	for _, e := range environments {
		if e.ID == ref {
			return e, nil
		}
	}
	for _, e := range environments {
		if strings.EqualFold(e.ID, ref) || strings.EqualFold(e.Name, ref) {
			return e, nil
		}
	}
	ids := make([]string, len(environments))
	for i, e := range environments {
		ids[i] = e.ID
	}
	return environment{}, usageProblem(flag+" "+ref+" is not an environment of this organization",
		"Use one of "+strings.Join(ids, ", ")+".")
}

// currentDeployment reads what integrationID runs in environmentID.
func currentDeployment(ctx context.Context, client platform.Client, integrationID, environmentID, endpoint string) (deployment, error) {
	var found deployment
	path := integrationPath(integrationID) + "/deployments?" + url.Values{"environmentId": {environmentID}}.Encode()
	if err := client.Get(ctx, path, &found); err != nil {
		return deployment{}, callFailedNaming(err, "read the deployment of "+integrationID+" in "+environmentID,
			endpoint, integrationListRecovery(""))
	}
	return found, nil
}

// pipelineOf reads the project's deployment pipeline and where it starts: the
// promotion source that is never itself a target, as the API picks it for a
// first deploy. Both are empty for a project with no pipeline, and entry is
// empty for a pipeline with no promotion paths: then every environment is
// reached by deploying to it directly.
func pipelineOf(ctx context.Context, client platform.Client, project, endpoint string) (pipelineID, entry string, err error) {
	var p struct {
		Pipeline string `json:"defaultDeploymentPipelineId"`
	}
	if err := client.Get(ctx, projectPath(project), &p); err != nil {
		return "", "", callFailedNaming(err, "read the project "+project, endpoint, projectNotFoundRecovery)
	}
	if p.Pipeline == "" {
		return "", "", nil
	}
	var pipeline struct {
		Paths []struct {
			Source  string   `json:"sourceEnvironment"`
			Targets []string `json:"targetEnvironments"`
		} `json:"promotionPaths"`
	}
	if err := client.Get(ctx, "/deploymentpipelines/"+url.PathEscape(p.Pipeline), &pipeline); err != nil {
		return "", "", callFailed(err, "read the deployment pipeline "+p.Pipeline, endpoint)
	}
	if len(pipeline.Paths) == 0 {
		return p.Pipeline, "", nil
	}
	targets := map[string]bool{}
	for _, path := range pipeline.Paths {
		for _, target := range path.Targets {
			targets[target] = true
		}
	}
	for _, path := range pipeline.Paths {
		if !targets[path.Source] {
			return p.Pipeline, path.Source, nil
		}
	}
	// A cycle has no entry, so declaration order is the only ordering left.
	return p.Pipeline, pipeline.Paths[0].Source, nil
}

// requireFlag refuses a command line that leaves out one of the environment
// flags, naming the command that lists the environments first.
func requireFlag(value, flag, recovery string) error {
	if value == "" {
		return usageProblem(flag+" is required", listThen("choreo intg environment list", recovery))
	}
	return nil
}

// environmentList answers "choreo intg environment list".
func environmentList(command *cobra.Command) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := noArguments(command.Flags().Args(), "Run choreo intg environment list."); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		environments, err := listEnvironments(ctx, client, request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(EnvironmentsSchema).
			With("count", "Environments", strconv.Itoa(len(environments))).
			WithColumn("id", "ID").
			WithColumn("name", "Name").
			WithColumn("production", "Production").
			WithColumn("dataPlane", "Data plane")
		for _, e := range environments {
			production := "no"
			if e.Production {
				production = "yes"
			}
			report = report.WithRow(e.ID, e.Name, production, orDash(e.DataPlane))
		}
		return report.With(NextField, "Next", "Run choreo intg integration deployment list <integration> to see what runs in each."), nil
	}
}

// deploymentList answers "choreo intg integration deployment list <integration>": what the
// integration runs in every environment, one read per environment.
func deploymentList(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		ref, err := exactlyOneArgument(command.Flags().Args(), "name the integration whose deployments to list", "choreo intg integration list",
			"Run choreo intg integration deployment list <integration>.")
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		resolved, err := resolveIntegration(ctx, client, ref, projectOf(flags.project, request), request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID := resolved.ID
		named := integrationRef(resolved, request)
		environments, err := listEnvironments(ctx, client, request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		report := result.New(DeploymentsSchema).
			With("integration", "Integration", integrationID).
			WithColumn("environment", "Environment").
			WithColumn("status", "Status").
			WithColumn("release", "Release").
			WithColumn("build", "Build").
			WithColumn("commit", "Commit").
			WithColumn("deployed", "Deployed")
		for _, e := range environments {
			d, err := currentDeployment(ctx, client, integrationID, e.ID, request.Context.Endpoint)
			if err != nil {
				return result.Result{}, err
			}
			report = report.WithRow(e.ID, d.status(), orDash(d.Release), d.buildName(), d.commit(), d.deployedAt())
		}
		return report.With(NextField, "Next", "Run choreo intg integration deployment show "+named+
			" --env <environment> to see one environment."), nil
	}
}

// environmentFlag is the --env of the commands that act in one environment.
type environmentFlag struct {
	env string
}

// integrationEnvironmentFlags are the options of a command that acts on one
// integration in one environment.
type integrationEnvironmentFlags struct {
	environmentFlag
	projectFlag
}

// deploymentShow answers "choreo intg integration deployment show <integration> --env <environment>".
func deploymentShow(command *cobra.Command, flags *integrationEnvironmentFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		recovery := "Run choreo intg integration deployment show <integration> --env <environment>."
		ref, err := exactlyOneArgument(command.Flags().Args(), "name the integration whose deployment to show", "choreo intg integration list",
			recovery)
		if err != nil {
			return result.Result{}, err
		}
		if err := requireFlag(flags.env, "--env", recovery); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		environments, err := listEnvironments(ctx, client, request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		env, err := resolveEnvironment(environments, flags.env, "--env")
		if err != nil {
			return result.Result{}, err
		}
		resolved, err := resolveIntegration(ctx, client, ref, projectOf(flags.project, request), request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID := resolved.ID
		named := integrationRef(resolved, request)
		d, err := currentDeployment(ctx, client, integrationID, env.ID, request.Context.Endpoint)
		if err != nil {
			return result.Result{}, err
		}
		next := "Run choreo intg integration deployment list " + named + " to see every environment."
		if !d.deployed() {
			next = "Nothing is deployed there. Run choreo intg integration deploy " + named + " --env " + env.ID +
				" if the project's pipeline starts there, or choreo intg integration promote " + named +
				" --from <environment> --to " + env.ID + "."
		}
		return withIntegrationConsole(result.New(DeploymentSchema).
			With("integration", "Integration", integrationID).
			With("environment", "Environment", env.ID).
			With("status", "Status", d.status()).
			With("release", "Release", orDash(d.Release)).
			With("build", "Build", d.buildName()).
			With("commit", "Commit", d.commit()).
			With("deployed", "Deployed", d.deployedAt()).
			With("schedule", "Schedule", d.schedule()), request, resolved.Project, integrationID).
			With(NextField, "Next", next), nil
	}
}

// integrationDeployFlags are the options of "choreo intg integration deploy".
type integrationDeployFlags struct {
	env     string
	build   string
	project string
	waitFlags
}

// integrationDeploy answers "choreo intg integration deploy <integration> --env <environment>".
//
// A deploy goes where the project's deployment pipeline starts, as the console
// does; later environments are reached by promotion, which is what the
// pipeline exists to enforce. The API itself accepts any environment.
func integrationDeploy(command *cobra.Command, flags *integrationDeployFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		recovery := "Run choreo intg integration deploy <integration> [--env <environment>] [--build <build>]."
		ref, err := exactlyOneArgument(command.Flags().Args(), "name the integration to deploy", "choreo intg integration list", recovery)
		if err != nil {
			return result.Result{}, err
		}
		// An --env given empty is a mistake, not a request for the default.
		if command.Flags().Changed("env") {
			if err := requireFlag(flags.env, "--env", recovery); err != nil {
				return result.Result{}, err
			}
		}
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		endpoint := request.Context.Endpoint
		environments, err := listEnvironments(ctx, client, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		resolved, err := resolveIntegration(ctx, client, ref, projectOf(flags.project, request), endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID, project := resolved.ID, resolved.Project
		named := integrationRef(resolved, request)
		_, entry, err := pipelineOf(ctx, client, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		envRef := flags.env
		if envRef == "" {
			if entry == "" {
				return result.Result{}, usageProblem("--env is required: the project "+project+
					" has no deployment pipeline to say where a deploy goes",
					listThen("choreo intg environment list", "Run choreo intg integration deploy "+named+
						" --env <environment>."))
			}
			envRef = entry
		}
		env, err := resolveEnvironment(environments, envRef, "--env")
		if err != nil {
			return result.Result{}, err
		}
		if entry != "" && entry != env.ID {
			return result.Result{}, problem.New(problem.CategoryUsage, "intg.not_pipeline_entry",
				"the project "+project+"'s deployment pipeline starts at "+entry+", not "+env.ID).
				WithRecovery("Run choreo intg integration deploy " + named + " --env " + entry +
					", then choreo intg integration promote " + named + " --from " + entry + " --to " + env.ID + ".")
		}
		built := "current image"
		if flags.build == "" {
			// The platform refuses a deploy that names no build once one has
			// succeeded, so as not to release a build nobody chose. It is
			// refused here first, naming the newest succeeded build to give.
			if err := requireNoSucceededBuild(ctx, client, integrationID, named, env.ID, endpoint); err != nil {
				return result.Result{}, err
			}
		} else {
			// The API falls back to the current image when a build cannot be
			// resolved and still reports success, so the build is checked here.
			var b build
			if err := client.Get(ctx, buildPath(integrationID, flags.build), &b); err != nil {
				return result.Result{}, buildReadFailed(err, "read the build "+flags.build+" of "+integrationID,
					endpoint, named)
			}
			if b.Status != "Succeeded" || b.Image == "" {
				return result.Result{}, problem.New(problem.CategoryUsage, "intg.build_not_deployable",
					"the build "+flags.build+" is "+orDash(b.Status)+" and has no image to deploy").
					WithRecovery("Deploy a build that succeeded: " + buildListRecovery(named))
			}
			built = flags.build
		}
		// What ran here before, so a wait can tell the new release from it.
		var previous deployment
		if flags.wait {
			if previous, err = currentDeployment(ctx, client, integrationID, env.ID, endpoint); err != nil {
				return result.Result{}, err
			}
		}
		var accepted struct {
			Message string `json:"message"`
		}
		path := withProject(integrationPath(integrationID)+"/deployments", project)
		// imageId takes the build's name despite its own: the API defines it
		// as the WorkflowRun name of the build to deploy, which is what a
		// build is named, and resolves the image from it. Empty releases the
		// current image. Schedule fields are left out so an automation keeps
		// its schedule: the API leaves omitted release-binding fields
		// untouched.
		body := map[string]string{"environmentId": env.ID, "imageId": flags.build}
		if err := client.Post(ctx, path, body, &accepted); err != nil {
			return result.Result{}, callFailedNaming(err, "deploy "+integrationID+" to "+env.ID, endpoint,
				integrationListRecovery(project))
		}
		release, status, next := accepted.Message, "requested", "Run choreo intg integration deployment show "+named+
			" --env "+env.ID+" to see it start."
		if flags.wait {
			running, err := waitForRollout(ctx, client, integrationID, named, env.ID, release, previous.Release,
				flags.timeout, endpoint)
			if err != nil {
				return result.Result{}, err
			}
			release, status = running.Release, running.Status
			next = "Run choreo intg integration logs " + named + " --env " + env.ID + " to see what it does."
		}
		return withIntegrationConsole(result.New(DeploySchema).
			With("integration", "Integration", integrationID).
			With("environment", "Environment", env.ID).
			With("build", "Build", built).
			With("release", "Release", orDash(release)).
			With("status", "Status", status), request, project, integrationID).
			With(NextField, "Next", next), nil
	}
}

// requireNoSucceededBuild refuses a deploy that names no build of an
// integration with a build that succeeded, as the platform does. The listing
// is newest first, so the first succeeded build is the one to suggest.
func requireNoSucceededBuild(ctx context.Context, client platform.Client, integrationID, named, environmentID,
	endpoint string) error {
	builds, err := listBuilds(ctx, client, integrationID, endpoint)
	if err != nil {
		return err
	}
	for _, b := range builds {
		if strings.EqualFold(b.Status, "Succeeded") {
			return problem.New(problem.CategoryUsage, "intg.build_required",
				integrationID+" has builds that succeeded, so the deploy must name the one to deploy").
				WithRecovery("Run choreo intg integration deploy " + named + " --env " + environmentID +
					" --build " + b.Name + " to deploy the newest. " + buildListRecovery(named))
		}
	}
	return nil
}

// integrationPromoteFlags are the options of "choreo intg integration promote".
type integrationPromoteFlags struct {
	from    string
	to      string
	project string
	waitFlags
}

// integrationPromote answers "choreo intg integration promote <integration> --from <environment> --to <environment>".
//
// The API wants the source release and the pipeline by ID; both are looked up
// here so a user deals only in names.
func integrationPromote(command *cobra.Command, flags *integrationPromoteFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		recovery := "Run choreo intg integration promote <integration> --from <environment> --to <environment>."
		ref, err := exactlyOneArgument(command.Flags().Args(), "name the integration to promote", "choreo intg integration list", recovery)
		if err != nil {
			return result.Result{}, err
		}
		if err := requireFlag(flags.from, "--from", recovery); err != nil {
			return result.Result{}, err
		}
		if err := requireFlag(flags.to, "--to", recovery); err != nil {
			return result.Result{}, err
		}
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		endpoint := request.Context.Endpoint
		environments, err := listEnvironments(ctx, client, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		from, err := resolveEnvironment(environments, flags.from, "--from")
		if err != nil {
			return result.Result{}, err
		}
		to, err := resolveEnvironment(environments, flags.to, "--to")
		if err != nil {
			return result.Result{}, err
		}
		if from.ID == to.ID {
			return result.Result{}, usageProblem("--from and --to both name "+from.ID, recovery)
		}
		resolved, err := resolveIntegration(ctx, client, ref, projectOf(flags.project, request), endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID, project := resolved.ID, resolved.Project
		named := integrationRef(resolved, request)
		source, err := currentDeployment(ctx, client, integrationID, from.ID, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		if !source.deployed() {
			return result.Result{}, problem.New(problem.CategoryProductService, "intg.not_deployed",
				integrationID+" has nothing deployed in "+from.ID+" to promote").
				WithRecovery("Run choreo intg integration deployment list " + named + " to see where it runs.")
		}
		pipelineID, _, err := pipelineOf(ctx, client, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		if pipelineID == "" {
			return result.Result{}, problem.New(problem.CategoryProductService, "intg.no_pipeline",
				"the project "+project+" has no deployment pipeline to promote along").
				WithRecovery("Deploy to " + to.ID + " directly with choreo intg integration deploy " + named +
					" --env " + to.ID + ".")
		}
		var accepted struct {
			Message string `json:"message"`
		}
		body := map[string]string{
			"sourceReleaseId":      source.Release,
			"sourceEnvironmentId":  from.ID,
			"targetEnvironmentId":  to.ID,
			"deploymentPipelineId": pipelineID,
		}
		path := withProject(integrationPath(integrationID)+"/deployments/promote", project)
		if err := client.Post(ctx, path, body, &accepted); err != nil {
			// The API answers a 403 both for a hop the pipeline does not allow
			// and for a caller without permission on the pipeline. Either is a
			// policy refusal, so it keeps its own code with the pipeline named.
			if refused, ok := refusal(err, http.StatusForbidden); ok {
				return result.Result{}, problem.New(problem.CategoryAuthPolicy, "intg.promotion_refused",
					"the Integration Platform refused to promote "+integrationID+" from "+from.ID+" to "+to.ID+": "+
						refusalWords(refused)).
					WithRecovery("Check that the project " + project + "'s deployment pipeline promotes " + from.ID +
						" to " + to.ID + ", and that you may promote there.")
			}
			return result.Result{}, callFailedNaming(err, "promote "+integrationID+" from "+from.ID+" to "+to.ID,
				endpoint, integrationListRecovery(project))
		}
		release := accepted.Message
		if release == "" {
			release = source.Release
		}
		status, next := "requested", "Run choreo intg integration deployment show "+named+" --env "+to.ID+" to see it start."
		if flags.wait {
			running, err := waitForRollout(ctx, client, integrationID, named, to.ID, release, "", flags.timeout, endpoint)
			if err != nil {
				return result.Result{}, err
			}
			status = running.Status
			next = "Run choreo intg integration logs " + named + " --env " + to.ID + " to see what it does."
		}
		return result.New(PromotionSchema).
			With("integration", "Integration", integrationID).
			With("from", "From", from.ID).
			With("to", "To", to.ID).
			With("release", "Release", release).
			With("status", "Status", status).
			With(NextField, "Next", next), nil
	}
}

// resolvedEnvironment is the first steps every one-environment change shares:
// the command line, the access, the environment --env names, and the
// integration the argument names in the project in use.
func resolvedEnvironment(ctx context.Context, command *cobra.Command, request module.Request,
	flags *integrationEnvironmentFlags, verb string) (integration, platform.Client, environment, error) {
	recovery := "Run choreo intg integration " + verb + " <integration> --env <environment>."
	ref, err := exactlyOneArgument(command.Flags().Args(), "name the integration to "+verb, "choreo intg integration list", recovery)
	if err != nil {
		return integration{}, platform.Client{}, environment{}, err
	}
	if err := requireFlag(flags.env, "--env", recovery); err != nil {
		return integration{}, platform.Client{}, environment{}, err
	}
	client, err := clientFor(ctx, request)
	if err != nil {
		return integration{}, platform.Client{}, environment{}, err
	}
	environments, err := listEnvironments(ctx, client, request.Context.Endpoint)
	if err != nil {
		return integration{}, platform.Client{}, environment{}, err
	}
	env, err := resolveEnvironment(environments, flags.env, "--env")
	if err != nil {
		return integration{}, platform.Client{}, environment{}, err
	}
	resolved, err := resolveIntegration(ctx, client, ref, projectOf(flags.project, request), request.Context.Endpoint)
	return resolved, client, env, err
}

// integrationStop answers "choreo intg integration stop <integration> --env <environment>".
//
// The integration no longer runs there, but its deployment is kept, so a
// redeploy starts it again.
func integrationStop(command *cobra.Command, flags *integrationEnvironmentFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		resolved, client, env, err := resolvedEnvironment(ctx, command, request, flags, "stop")
		if err != nil {
			return result.Result{}, err
		}
		integrationID := resolved.ID
		named := integrationRef(resolved, request)
		var accepted struct {
			Message string `json:"message"`
		}
		path := integrationPath(integrationID) + "/deployments/stop"
		if err := client.Put(ctx, path, map[string]string{"environment": env.ID}, &accepted); err != nil {
			return result.Result{}, callFailedNaming(err, "stop "+integrationID+" in "+env.ID, request.Context.Endpoint,
				"Run choreo intg integration deployment list "+named+" to see where it is deployed.")
		}
		return result.New(StopSchema).
			With("integration", "Integration", integrationID).
			With("environment", "Environment", env.ID).
			With("state", "State", "stopped").
			With(NextField, "Next", "Run choreo intg integration redeploy "+named+" --env "+env.ID+
				" to start it again."), nil
	}
}

// integrationRedeployFlags are the options of "choreo intg integration redeploy".
type integrationRedeployFlags struct {
	integrationEnvironmentFlags
	waitFlags
}

// integrationRedeploy answers "choreo intg integration redeploy <integration> --env <environment>".
//
// The release already deployed there is kept, started again if it was
// stopped, and its replicas restarted one by one. With --wait it follows the
// release until it is active again, which is what tells a start after a stop
// apart from a request that was only accepted.
func integrationRedeploy(command *cobra.Command, flags *integrationRedeployFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		if err := flags.validate(); err != nil {
			return result.Result{}, err
		}
		resolved, client, env, err := resolvedEnvironment(ctx, command, request, &flags.integrationEnvironmentFlags,
			"redeploy")
		if err != nil {
			return result.Result{}, err
		}
		integrationID := resolved.ID
		named := integrationRef(resolved, request)
		endpoint := request.Context.Endpoint
		// Whether the release was running decides what --wait can see: a
		// running one reads ACTIVE before its restart as well as after it.
		var before deployment
		if flags.wait {
			if before, err = currentDeployment(ctx, client, integrationID, env.ID, endpoint); err != nil {
				return result.Result{}, err
			}
		}
		var accepted struct {
			Message string `json:"message"`
		}
		path := integrationPath(integrationID) + "/deployments/redeploy?" + url.Values{"environment": {env.ID}}.Encode()
		if err := client.Post(ctx, path, nil, &accepted); err != nil {
			return result.Result{}, callFailedNaming(err, "redeploy "+integrationID+" in "+env.ID, endpoint,
				"Run choreo intg integration deployment list "+named+" to see where it is deployed.")
		}
		release, status := "-", "requested"
		next := "Run choreo intg integration deployment show " + named + " --env " + env.ID + " to see it start."
		if flags.wait {
			running, seen, err := waitForRestart(ctx, client, integrationID, named, env.ID, before.Status == "ACTIVE",
				flags.timeout, endpoint)
			if err != nil {
				return result.Result{}, err
			}
			release, status = running.Release, running.Status
			next = "Run choreo intg integration logs " + named + " --env " + env.ID + " to see what it does."
			if !seen {
				next = "It read ACTIVE throughout, and no rollout was seen within " + restartGrace.String() +
					"; run choreo intg integration deployment show " + named + " --env " + env.ID +
					" to check it."
			}
		}
		return result.New(RedeploySchema).
			With("integration", "Integration", integrationID).
			With("environment", "Environment", env.ID).
			With("release", "Release", release).
			With("status", "Status", status).
			With("message", "Message", orDash(accepted.Message)).
			With(NextField, "Next", next), nil
	}
}
