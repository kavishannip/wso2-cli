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
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/intg/internal/platform"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// A link fills one string configurable of an integration, in every
// environment, with the address of an endpoint of another integration in the
// same project. The platform resolves that address inside the project, so
// neither integration is exposed on the gateway and no API key is involved.
// The console and the API call it a link; the platform's MCP tools call it an
// integration connection, and "connection" already means two other things
// here, so the command surface says link.

// LinksSchema identifies what link list reports.
const LinksSchema = "intg.links/v1"

// LinkSchema identifies what link create reports.
const LinkSchema = "intg.link/v1"

// LinkRemovalSchema identifies what link delete reports.
const LinkRemovalSchema = "intg.linkRemoval/v1"

// envVarsOnlyReason is the link route's code for a Micro Integrator
// integration asked to link anything but an environment variable.
const envVarsOnlyReason = "ENV_VARS_ONLY"

// linkCallTimeout bounds one call to the links routes. Each loads the
// integration's links and build afresh, which takes several seconds and, on a
// busy platform, longer than the client's usual bound.
const linkCallTimeout = 2 * time.Minute

// linkDeadline is what the link commands declare to the shell: room for the
// reads before the write and the write itself.
const linkDeadline = 5 * time.Minute

// linkClient is client with the longer bound the links routes need.
func linkClient(client platform.Client) platform.Client {
	client.HTTP = &http.Client{Timeout: linkCallTimeout}
	return client
}

// linkKindMI is the links route's kind for a Micro Integrator integration.
const linkKindMI = "mi"

// connectableScopeProject marks an endpoint of the integration's own project,
// the only kind a link reaches directly.
const connectableScopeProject = "project"

// links is the part of the links route's answer these commands read.
type links struct {
	Kind          string `json:"kind"`
	SourceDefined bool   `json:"sourceDefined"`
	// EndpointLinks maps a configurable, as <org>/<module>:<name>, to the
	// <project>/<integration>/<endpoint> that fills it.
	EndpointLinks map[string]string `json:"endpointLinks"`
	Environments  []struct {
		Name     string `json:"name"`
		Deployed bool   `json:"deployed"`
		// LinksNeedDeploy is set on the first environment only: the links
		// differ from what its release runs with.
		LinksNeedDeploy bool `json:"linksNeedDeploy"`
	} `json:"environments"`
}

// needsDeploy names the environment whose release does not yet run with the
// integration's links, or "" when every release does.
func (l links) needsDeploy() string {
	for _, env := range l.Environments {
		if env.LinksNeedDeploy {
			return env.Name
		}
	}
	return ""
}

// connectableEndpoint is the part of the connectable-endpoints route's answer
// these commands read.
type connectableEndpoint struct {
	Project      string                   `json:"project"`
	Integration  string                   `json:"component"`
	Endpoint     string                   `json:"endpoint"`
	DisplayName  string                   `json:"displayName"`
	Scope        string                   `json:"scope"`
	Environments []connectableEnvironment `json:"environments"`
}

// connectableEnvironment says whether an endpoint can be linked in one
// environment, and the platform's reason when it cannot.
type connectableEnvironment struct {
	Name        string `json:"name"`
	Connectable bool   `json:"connectable"`
	Reason      string `json:"reason"`
	Detail      string `json:"detail"`
}

func (e connectableEnvironment) why() string {
	return cmp.Or(e.Detail, e.Reason, "not connectable")
}

// unavailable lists the environments the endpoint cannot be linked in, each
// with the platform's reason, or "-" when it can be linked in every one.
func (c connectableEndpoint) unavailable() string {
	var blocked []string
	for _, env := range c.Environments {
		if !env.Connectable {
			blocked = append(blocked, env.Name+": "+env.why())
		}
	}
	if len(blocked) == 0 {
		return "-"
	}
	return strings.Join(blocked, "; ")
}

// environment finds the endpoint's state in the environment named name, or in
// its first environment when name is empty.
func (c connectableEndpoint) environment(name string) (connectableEnvironment, bool) {
	for _, env := range c.Environments {
		if name == "" || env.Name == name {
			return env, true
		}
	}
	return connectableEnvironment{}, false
}

// configurableID turns a configurable's dotted key (acme.orders.billingUrl;
// a submodule adds dots between) into the <org>/<module>:<name> form the
// links routes take. A key already in that form passes unchanged.
func configurableID(key string) (string, error) {
	key = strings.TrimSpace(key)
	if strings.Contains(key, ":") {
		return key, nil
	}
	parts := strings.Split(key, ".")
	if len(parts) < 3 || slices.Contains(parts, "") {
		return "", usageProblem("--configurable "+key+" is not a configurable key",
			"Give the configurable's dotted key, <org>.<module>.<name>, such as wso2.products_mcp.productsApiUrl.")
	}
	return parts[0] + "/" + strings.Join(parts[1:len(parts)-1], ".") + ":" + parts[len(parts)-1], nil
}

// dottedConfigurable is configurableID's reverse, so results name a
// configurable the way --configurable takes it.
func dottedConfigurable(id string) string {
	org, rest, found := strings.Cut(id, "/")
	if !found {
		return id
	}
	module, name, found := strings.Cut(rest, ":")
	if !found {
		return id
	}
	return org + "." + module + "." + name
}

func linksPath(integrationID, project string) string {
	return withProject(integrationPath(integrationID)+"/links", project)
}

func connectablePath(integrationID, project string) string {
	return withProject(integrationPath(integrationID)+"/connectable-endpoints", project)
}

func linkPath(integrationID, project string) string {
	return withProject(integrationPath(integrationID)+"/link", project)
}

// readLinks reads an integration's links, refusing a Micro Integrator
// integration, which can link nothing to an endpoint. named is the integration
// as integrationRef names it.
func readLinks(ctx context.Context, client platform.Client, integrationID, named, project, endpoint string) (links,
	error) {
	var found links
	if err := client.Get(ctx, linksPath(integrationID, project), &found); err != nil {
		return links{}, callFailedNaming(err, "read the links of the integration "+integrationID, endpoint,
			integrationListRecovery(project))
	}
	if found.Kind == linkKindMI {
		return links{}, miLinkRefusal(integrationID, named)
	}
	return found, nil
}

// readConnectable reads the endpoints of project's other integrations that
// integrationID can be linked to. Another project's endpoint is reached
// through the gateway with an API key, which is not a link, so only this
// project's are kept.
func readConnectable(ctx context.Context, client platform.Client, integrationID, project, endpoint string) ([]connectableEndpoint, error) {
	var candidates []connectableEndpoint
	if err := client.Get(ctx, connectablePath(integrationID, project), &candidates); err != nil {
		return nil, callFailedNaming(err, "read the endpoints the integration "+integrationID+" can be linked to",
			endpoint, integrationListRecovery(project))
	}
	available := []connectableEndpoint{}
	for _, c := range candidates {
		if c.Scope == connectableScopeProject && c.Project == project {
			available = append(available, c)
		}
	}
	slices.SortFunc(available, func(a, b connectableEndpoint) int {
		return cmp.Or(strings.Compare(a.Integration, b.Integration), strings.Compare(a.Endpoint, b.Endpoint))
	})
	return available, nil
}

// miLinkRefusal and sourceDefinedRefusal state integrationID in the message and
// name it as named, integrationRef's form, in the command they recover with.
func miLinkRefusal(integrationID, named string) error {
	return problem.New(problem.CategoryUsage, "intg.link_not_supported",
		"the integration "+integrationID+" is a Micro Integrator integration; only an integration built with "+
			"wso2-integrator can be linked to another integration's endpoint").
		WithRecovery("Run choreo intg integration show " + named + " to see its runtime.")
}

func sourceDefinedRefusal(integrationID, named string) error {
	return problem.New(problem.CategoryUsage, "intg.link_source_defined",
		"the integration "+integrationID+" declares its links in the workload.yaml of its source, "+
			"so they cannot be changed here").
		WithRecovery("Edit the workload.yaml in its repository, then run choreo intg integration build run " +
			named + " --wait.")
}

// appliedWords maps the link write's workload outcome to what the result
// reports: when the change reaches what runs.
var appliedWords = map[string]string{
	"updated":     "now",
	"next_deploy": "next-deploy",
	"unchanged":   "unchanged",
	"no_workload": "first-deploy",
}

func applied(workload string) string {
	if word, known := appliedWords[workload]; known {
		return word
	}
	return orDash(workload)
}

// linkFlags are the options link create and link delete share.
type linkFlags struct {
	projectFlag
	configurable string
}

func (f *linkFlags) bind(command *cobra.Command, usage string) {
	f.projectFlag.bind(command, "The project the integration is in. Defaults to the context's project, "+
		"or the one the integration listing reports.")
	command.Flags().StringVar(&f.configurable, "configurable", "", usage)
}

// linkCreateFlags are the options of "choreo intg integration link create".
type linkCreateFlags struct {
	linkFlags
	endpoint string
}

// linkDeleteFlags are the options of "choreo intg integration link delete".
type linkDeleteFlags struct {
	linkFlags
	removalFlags
}

// linkList answers "choreo intg integration link list <integration>".
//
// It reports one row per endpoint the integration can be linked to, with the
// configurable linked to it if any, and a row for any link whose endpoint is
// no longer offered: one table, because a result holds one listing.
func linkList(command *cobra.Command, flags *projectFlag) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		integrationID, err := exactlyOneArgument(command.Flags().Args(), "name the integration whose links to list", "choreo intg integration list",
			"Run choreo intg integration link list <integration> [--project <project>].")
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		client = linkClient(client)
		endpoint := request.Context.Endpoint
		resolved, err := resolveIntegration(ctx, client, integrationID, projectOf(flags.project, request), endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID, project := resolved.ID, resolved.Project
		named := integrationRef(resolved, request)
		found, err := readLinks(ctx, client, integrationID, named, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		available, err := readConnectable(ctx, client, integrationID, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}

		linkedTo := map[string][]string{}
		for id, target := range found.EndpointLinks {
			parts := strings.Split(target, "/")
			if len(parts) != 3 || parts[0] != project {
				continue
			}
			key := parts[1] + "/" + parts[2]
			linkedTo[key] = append(linkedTo[key], dottedConfigurable(id))
		}
		report := result.New(LinksSchema).
			WithColumn("integration", "Integration").
			WithColumn("endpoint", "Endpoint").
			WithColumn("name", "Name").
			WithColumn("configurable", "Linked configurable").
			WithColumn("unavailable", "Cannot link in")
		rows := 0
		var unlinked *connectableEndpoint
		for i, c := range available {
			key := c.Integration + "/" + c.Endpoint
			configurables := linkedTo[key]
			slices.Sort(configurables)
			delete(linkedTo, key)
			if len(configurables) == 0 && unlinked == nil {
				unlinked = &available[i]
			}
			report = report.WithRow(c.Integration, c.Endpoint, orDash(c.DisplayName),
				orDash(strings.Join(configurables, ", ")), c.unavailable())
			rows++
		}
		for _, key := range slices.Sorted(maps.Keys(linkedTo)) {
			target, name, _ := strings.Cut(key, "/")
			configurables := linkedTo[key]
			slices.Sort(configurables)
			report = report.WithRow(target, name, "-", strings.Join(configurables, ", "), "no longer offered")
			rows++
		}

		editable, needsDeploy := "yes", "no"
		if found.SourceDefined {
			editable = "no"
		}
		deployIn := found.needsDeploy()
		if deployIn != "" {
			needsDeploy = "yes, in " + deployIn
		}
		var next string
		switch {
		case found.SourceDefined:
			next = "Its links come from the workload.yaml of its source; edit that file to change them."
		case deployIn != "":
			next = "Its links change on its next deploy. Run " +
				deployCommand(ctx, client, integrationID, named, deployIn, endpoint) + "."
		case unlinked != nil:
			next = "Run choreo intg integration link create " + named + " --configurable <key> --endpoint " +
				unlinked.Integration + "/" + unlinked.Endpoint + " to link it."
		case rows == 0:
			next = "No other integration in the project " + project + " has an endpoint to link to. Deploy one, " +
				"then run this command again."
		default:
			next = "Run choreo intg integration deployment list " + named + " to see where it runs."
		}
		return report.
			With("count", "Endpoints", strconv.Itoa(rows)).
			With("editable", "Editable", editable).
			With("needsDeploy", "Needs deploy", needsDeploy).
			With(NextField, "Next", next), nil
	}
}

// parseEndpointFlag splits --endpoint <integration>[/<endpoint>].
func parseEndpointFlag(value string) (target, name string, err error) {
	target, name, _ = strings.Cut(value, "/")
	if target == "" || strings.Contains(name, "/") || (strings.Contains(value, "/") && name == "") {
		return "", "", usageProblem("--endpoint "+value+" is not an endpoint",
			"Name it as <integration> or <integration>/<endpoint>; choreo intg integration link list "+
				"<integration> shows the endpoints there are.")
	}
	return target, name, nil
}

// pickEndpoint finds the endpoint --endpoint names among what can be linked.
// The endpoint part may be left out when the target integration has exactly
// one, as the console resolves it.
func pickEndpoint(available []connectableEndpoint, integrationID, named, target, name string) (connectableEndpoint, error) {
	listing := "choreo intg integration link list " + named
	var offered []connectableEndpoint
	for _, c := range available {
		if c.Integration == target && (name == "" || c.Endpoint == name) {
			offered = append(offered, c)
		}
	}
	switch {
	case len(offered) == 1:
		return offered[0], nil
	case len(offered) == 0 && name != "":
		return connectableEndpoint{}, problem.New(problem.CategoryUsage, "intg.endpoint_not_found",
			"the integration "+target+" has no endpoint "+name+" that "+integrationID+" can be linked to").
			WithRecovery("Run " + listing + " to see the endpoints there are.")
	case len(offered) == 0:
		return connectableEndpoint{}, problem.New(problem.CategoryUsage, "intg.endpoint_not_found",
			"the integration "+target+" has no endpoint in this project that "+integrationID+" can be linked to").
			WithRecovery("Check that " + target + " is in the same project and has been deployed, then run " +
				listing + " to see the endpoints there are.")
	default:
		names := make([]string, len(offered))
		for i, c := range offered {
			names[i] = c.Endpoint
		}
		return connectableEndpoint{}, problem.New(problem.CategoryUsage, "intg.endpoint_ambiguous",
			"the integration "+target+" has more than one endpoint: "+strings.Join(names, ", ")).
			WithRecovery("Run the same command with --endpoint " + target + "/" + names[0] + ", naming the one to link.")
	}
}

// linkCreate answers "choreo intg integration link create <integration>
// --configurable <key> --endpoint <integration>[/<endpoint>]".
//
// It writes the link and stops: what runs picks it up at once, at the next
// deploy, or at the first deploy, and the result says which and names the
// deploy to run when one is needed. It never deploys.
func linkCreate(command *cobra.Command, flags *linkCreateFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		recovery := "Run choreo intg integration link create <integration> --configurable <key> " +
			"--endpoint <integration>[/<endpoint>]."
		integrationID, err := exactlyOneArgument(command.Flags().Args(), "name the integration to link", "choreo intg integration list", recovery)
		if err != nil {
			return result.Result{}, err
		}
		if flags.configurable == "" || flags.endpoint == "" {
			return result.Result{}, usageProblem("--configurable and --endpoint are required",
				listThen("choreo intg integration link list "+integrationID, recovery))
		}
		configurable, err := configurableID(flags.configurable)
		if err != nil {
			return result.Result{}, err
		}
		target, name, err := parseEndpointFlag(flags.endpoint)
		if err != nil {
			return result.Result{}, err
		}
		if target == integrationID {
			return result.Result{}, usageProblem("an integration cannot be linked to its own endpoint",
				"Name an endpoint of another integration in the same project.")
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		client = linkClient(client)
		endpoint := request.Context.Endpoint
		resolved, err := resolveIntegration(ctx, client, integrationID, projectOf(flags.project, request), endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID, project := resolved.ID, resolved.Project
		named := integrationRef(resolved, request)
		available, err := readConnectable(ctx, client, integrationID, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		picked, err := pickEndpoint(available, integrationID, named, target, name)
		if err != nil {
			return result.Result{}, err
		}
		_, entry, err := pipelineOf(ctx, client, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		first, known := picked.environment(entry)
		if known && !first.Connectable {
			return result.Result{}, problem.New(problem.CategoryProductService, "intg.endpoint_not_ready",
				"the endpoint "+picked.Integration+"/"+picked.Endpoint+" cannot be linked in "+first.Name+": "+first.why()).
				WithRecovery("Run choreo intg integration deployment show " + picked.Integration + " --env " +
					first.Name + " to see what it runs there.")
		}
		deployTo := cmp.Or(entry, first.Name)

		var written struct {
			Workload string `json:"workload"`
		}
		body := map[string]string{
			"configurable": configurable,
			"endpoint":     project + "/" + picked.Integration + "/" + picked.Endpoint,
		}
		outcome := ""
		if err := client.Put(ctx, linkPath(integrationID, project), body, &written); err != nil {
			settled, landed := settledWrite(ctx, client, err, integrationID, project, func(l links) bool {
				return l.EndpointLinks[configurable] == body["endpoint"]
			})
			if !landed {
				return result.Result{}, linkWriteFailed(ctx, client, err, "link "+flags.configurable+" of "+
					integrationID, integrationID, named, project, endpoint)
			}
			outcome = settled
		} else {
			outcome = applied(written.Workload)
		}
		next := "Run choreo intg integration link list " + named + " to see its links."
		switch outcome {
		case "next-deploy":
			next = "The link applies on its next deploy. Run " +
				deployCommand(ctx, client, integrationID, named, deployTo, endpoint) + " --wait."
		case "first-deploy":
			next = "It has never been deployed; its first deploy applies the link. Run " +
				deployCommand(ctx, client, integrationID, named, deployTo, endpoint) + " --wait."
		}
		return result.New(LinkSchema).
			With("integration", "Integration", integrationID).
			With("configurable", "Configurable", dottedConfigurable(configurable)).
			With("endpoint", "Endpoint", picked.Integration+"/"+picked.Endpoint).
			With("applied", "Applied", outcome).
			With(NextField, "Next", next), nil
	}
}

// linkWriteFailed maps the link route's refusals that mean something
// particular, and hands every other one to callFailedNaming. A 409 is either
// a workload.yaml that owns the links or a key already in use, and only the
// links say which.
func linkWriteFailed(ctx context.Context, client platform.Client, err error, attempted, integrationID, named,
	project, endpoint string) error {
	if refused, ok := refusal(err, http.StatusBadRequest); ok && refused.Reason == envVarsOnlyReason {
		return miLinkRefusal(integrationID, named)
	}
	if _, ok := refusal(err, http.StatusConflict); ok {
		var found links
		if client.Get(ctx, linksPath(integrationID, project), &found) == nil && found.SourceDefined {
			return sourceDefinedRefusal(integrationID, named)
		}
	}
	return callFailedNaming(err, attempted, endpoint, integrationListRecovery(project))
}

// linkDelete answers "choreo intg integration link delete <integration>
// --configurable <key>", asking first unless --yes is given.
//
// The route's unlink clears whatever fills the configurable, a resource as
// well as an endpoint, so it is sent only for a configurable an endpoint
// fills, read before the question is asked.
func linkDelete(command *cobra.Command, flags *linkDeleteFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		recovery := "Run choreo intg integration link delete <integration> --configurable <key>."
		integrationID, err := exactlyOneArgument(command.Flags().Args(), "name the integration to unlink", "choreo intg integration list", recovery)
		if err != nil {
			return result.Result{}, err
		}
		if flags.configurable == "" {
			return result.Result{}, usageProblem("--configurable is required",
				listThen("choreo intg integration link list "+integrationID, recovery))
		}
		configurable, err := configurableID(flags.configurable)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		client = linkClient(client)
		endpoint := request.Context.Endpoint
		resolved, err := resolveIntegration(ctx, client, integrationID, projectOf(flags.project, request), endpoint)
		if err != nil {
			return result.Result{}, err
		}
		integrationID, project := resolved.ID, resolved.Project
		named := integrationRef(resolved, request)
		found, err := readLinks(ctx, client, integrationID, named, project, endpoint)
		if err != nil {
			return result.Result{}, err
		}
		if found.SourceDefined {
			return result.Result{}, sourceDefinedRefusal(integrationID, named)
		}
		dotted := dottedConfigurable(configurable)
		target, linked := found.EndpointLinks[configurable]
		if !linked {
			return result.Result{}, problem.New(problem.CategoryUsage, "intg.link_not_found",
				"the configurable "+dotted+" of "+integrationID+" is not linked to an endpoint").
				WithRecovery("Run choreo intg integration link list " + named + " to see its links.")
		}
		linkedEndpoint := target
		if parts := strings.Split(target, "/"); len(parts) == 3 {
			linkedEndpoint = parts[1] + "/" + parts[2]
		}
		if err := confirmRemoval(ctx, request, &flags.removalFlags, "Unlink "+dotted+" of "+integrationID+
			" from "+linkedEndpoint+"? Calls it makes through that configurable may start failing."); err != nil {
			return result.Result{}, err
		}
		var written struct {
			Workload string `json:"workload"`
		}
		outcome := ""
		if err := client.Put(ctx, linkPath(integrationID, project), map[string]string{"configurable": configurable},
			&written); err != nil {
			settled, landed := settledWrite(ctx, client, err, integrationID, project, func(l links) bool {
				_, still := l.EndpointLinks[configurable]
				return !still
			})
			if !landed {
				return result.Result{}, linkWriteFailed(ctx, client, err, "unlink "+dotted+" of "+integrationID,
					integrationID, named, project, endpoint)
			}
			outcome = settled
		} else {
			outcome = applied(written.Workload)
		}
		next := "Run choreo intg integration link list " + named + " to see its links."
		if outcome == "next-deploy" {
			if deployIn := firstEnvironment(found); deployIn != "" {
				next = "The change applies on its next deploy. Run " +
					deployCommand(ctx, client, integrationID, named, deployIn, endpoint) + " --wait."
			}
		}
		return result.New(LinkRemovalSchema).
			With("integration", "Integration", integrationID).
			With("configurable", "Configurable", dotted).
			With("endpoint", "Endpoint", linkedEndpoint).
			With("applied", "Applied", outcome).
			With(NextField, "Next", next), nil
	}
}

// deployCommand is the deploy a link change needs, naming the newest
// succeeded build: once a build has succeeded, a deploy that names none is
// refused (intg.build_required). The listing is newest first. The link is
// already written, so a listing that cannot be read leaves the build out
// rather than fail the command; the deploy's own refusal then names it.
func deployCommand(ctx context.Context, client platform.Client, integrationID, named, environmentID, endpoint string) string {
	command := "choreo intg integration deploy " + named + " --env " + environmentID
	builds, err := listBuilds(ctx, client, integrationID, endpoint)
	if err != nil {
		return command
	}
	for _, b := range builds {
		if strings.EqualFold(b.Status, "Succeeded") {
			return command + " --build " + b.Name
		}
	}
	return command
}

func firstEnvironment(l links) string {
	if len(l.Environments) == 0 {
		return ""
	}
	return l.Environments[0].Name
}

// settledApplied is when a write the route did not answer reaches what runs,
// read from the links after it: a release that does not run with them yet
// takes the next deploy, an integration never deployed its first. Otherwise
// what runs already has them; the links cannot tell "now" from "unchanged".
func settledApplied(l links) string {
	switch {
	case l.needsDeploy() != "":
		return "next-deploy"
	case len(l.Environments) == 0 || !l.Environments[0].Deployed:
		return "first-deploy"
	default:
		return "now"
	}
}

// settledWrite reads the links again after a link write that got no clean
// answer: a 5xx, or none at all. On Choreo Cloud the route can outlast the
// gateway's 30-second bound, answering 504 or its own 500, and still finish,
// so such an answer alone does not say the write failed. done reports whether
// the links show the state asked for; the original error stands when they do
// not, or cannot be read. A 4xx is the route judging the request, and stands.
func settledWrite(ctx context.Context, client platform.Client, err error, integrationID, project string,
	done func(links) bool) (string, bool) {
	var refused platform.Failure
	if errors.As(err, &refused) && refused.Status < http.StatusInternalServerError {
		return "", false
	}
	var found links
	if client.Get(ctx, linksPath(integrationID, project), &found) != nil || !done(found) {
		return "", false
	}
	return settledApplied(found), true
}
