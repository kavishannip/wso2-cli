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

package app

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/internal/parsetree"
	"github.com/wso2/wso2-cli/internal/rpc"
	"github.com/wso2/wso2-cli/internal/version"
	"github.com/wso2/wso2-cli/sdk/commandtree"
	"github.com/wso2/wso2-cli/sdk/diag"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/protocol"
)

// productGrantKind names the grant a product is derived by, empty when the
// identity's own session answers for it. It is a scheme name, never a secret.
func productGrantKind(identity contexts.Account, namespace string) string {
	if grant := identity.Products[namespace].Grant; grant != nil {
		return grant.Kind
	}
	return ""
}

// productGrantIssuer names the issuer a product's assertion is presented to,
// empty for a directly served product. The issuer URL is public.
func productGrantIssuer(identity contexts.Account, namespace string) string {
	if grant := identity.Products[namespace].Grant; grant != nil {
		return grant.Issuer
	}
	return ""
}

// productStrategy names how the named product is reached under the selected
// identity, empty when the identity records no such product yet. It is a
// scheme name, never a secret.
func productStrategy(identity contexts.Account, namespace string) string {
	if access, recorded := identity.Access(namespace); recorded {
		return access.Strategy
	}
	return ""
}

// gatewayEndpoint is where the product's gateway is, when the identity
// records one, and empty otherwise. A location, never a permission: the
// module asks the broker for the gateway record before calling it.
func gatewayEndpoint(identity contexts.Account, namespace string) string {
	if gateway := identity.Products[namespace].Gateway; gateway != nil {
		return gateway.Endpoint
	}
	return ""
}

// invokeModule runs one product command in the resolved module and renders its
// outcome.
//
// The shell owns everything a user sees, and everything the module is trusted
// with: it resolves the module, selects the context, mints the invocation the
// broker binds access to, launches the module, renders the result, attributes
// the module's diagnostics, and returns a typed problem for the exit class. The
// module contributes semantics only.
func (s Shell) invokeModule(namespace string, resolved modules.Resolved, args []string, noInput bool) error {
	// The tree comes from the receipt the resolver already verified, and from
	// nowhere else. See internal/parsetree.
	declared := parsetree.FromReceipt(resolved.Receipt)
	line, err := parseProductArgs(namespace, declared, args, s.preferredMode())
	if err != nil {
		return err
	}
	// Help is answered from the declaration, so asking what a command takes
	// launches no process, needs no context, and needs no login. Before the
	// declaration the shell had nothing to answer from and had to forward the
	// question.
	//
	// A command that groups others and runs nothing is answered the same way,
	// because that is what Cobra does with one: there is nothing to run, and
	// help is the useful answer. Launching the module to be told the command
	// does not exist would be a worse account of a command that plainly does.
	// Only the bare group gets here: a word after it that names none of its
	// children was refused by parseProductArgs, so the page never stands in
	// for a usage error.
	if declared.Declared() && (line.help || !line.declared.Runnable) {
		if line.mode == output.ModeJSON {
			return s.renderHelpJSON(s.productHelpDocument(namespace, declared, line.declared,
				resolved.Receipt.Capabilities.Product))
		}
		return s.renderProductHelp(namespace, declared, line.declared, resolved.Receipt.Capabilities.Product)
	}
	// A module that declares no tree cannot have the question answered for it,
	// and forwarding it launched a module that refused its own --help as an
	// unknown command. The refusal here names what is missing instead. Only an
	// explicit -h or --help is caught: a bare namespace may be a legitimate
	// invocation under the old protocol, so it keeps forwarding.
	if !declared.Declared() && line.help {
		return undeclaredModuleHelp(namespace)
	}
	command, arguments := line.command, line.arguments
	// Only a declared tree tells a command word from an argument; without one
	// the namespace alone is recorded.
	if declared.Declared() && s.invocation != nil {
		s.invocation.commandPath = recordedCommand(append([]string{namespace}, command...)...)
	}
	mode, contextName := line.mode, line.contextName
	selection, err := s.selection(contextName)
	if err != nil {
		return err
	}
	// The state root reaches the broker for the session rotation lock alone.
	// No session material is written under it; the OS secure store holds all
	// of that.
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	// The invocation is minted here, before anything is launched, so the
	// broker and the module session bind access to the same command.
	invocationID, err := rpc.NewInvocationID()
	if err != nil {
		return problem.New(problem.CategoryModuleProcess, "shell.invocation_id_unavailable",
			"the shell cannot generate an invocation identifier").
			WithRecovery("Retry the command. Report the failure if it persists.")
	}

	// The broker below performs the whole of this invocation's authentication —
	// it narrows the session to an audience and exchanges it — and refuses in
	// terms a module is allowed to hear, which is deliberately less than a
	// maintainer needs. This is where that missing half is written: the
	// invocation the access will be bound to, the ceiling the receipt declares,
	// and the derivation the selected account will be narrowed by. Everything
	// here is public — a namespace, an audience list, a scheme name — and the
	// credential the broker reads is named nowhere, in keeping with a denial
	// never naming it either.
	s.log.Debug("brokering module access",
		"namespace", namespace,
		"invocation_id", invocationID,
		"context", selection.Context.Name,
		"organization", selection.Context.Organization,
		"grant_kind", selection.Identity.Auth.Kind,
		"declared_audiences", strings.Join(resolved.Receipt.Capabilities.AuthAudiences, " "),
		"declared_scopes", strings.Join(resolved.Receipt.Capabilities.AuthScopes, " "),
		"narrowing", selection.Identity.Auth.Derivation(),
		"grant_kind", productGrantKind(selection.Identity, namespace),
		"grant_issuer", productGrantIssuer(selection.Identity, namespace),
		"strategy", productStrategy(selection.Identity, namespace))

	// The broker is created per invocation and never leaves the shell.
	// The module receipt is its ceiling and the context is its source of
	// organization and credential; the module influences neither. Its
	// EstablishSession is bound here rather than left nil, so a command whose
	// product has no session of its own yet acquires one instead of being
	// refused outright.
	broker := &auth.Broker{
		Namespace:    namespace,
		Capabilities: resolved.Receipt.Capabilities,
		Selection:    selection,
		InvocationID: invocationID,
		StateRoot:    root,
	}
	broker.EstablishSession = s.sessionEstablisher(selection, namespace, noInput)

	launcher := rpc.Launcher{
		Resolved: resolved,
		Shell: rpc.ShellIdentity{
			Version:  version.Shell(),
			Platform: version.Platform(),
		},
		InvocationID: invocationID,
		Broker:       broker,
		// The module's question is asked, or refused, by the same rule as
		// the shell's own confirmations; see moduleconfirm.go.
		Confirmer: s.moduleConfirmer(namespace, command, arguments, noInput),
		// The variables the shell reads its own credentials from, whatever
		// their names, never reach the module.
		WithheldEnvironment: credentialVariables(selection.Identity),
	}
	// The module is told that nothing may prompt through the one variable
	// it already reads, whichever of the flag and the variable asked, so a
	// module needs no second spelling of the shell's flag.
	// A standard input that is not a terminal counts too: nobody could answer
	// whatever the module would have asked.
	if may, _ := s.mayPrompt(noInput); !may {
		launcher.Environment = append(launcher.Environment, NoInputEnvVar+"=1")
	}
	// The module learns that diagnostics are on through the variable the SDK
	// reads, whichever of --verbose and CHOREO_DEBUG asked, and is given room
	// for them: the ordinary limit is sized for a warning, not a log.
	if s.log.Enabled() {
		launcher.Environment = append(launcher.Environment, diag.EnvVar+"=1")
		launcher.DiagnosticLimit = rpc.DebugDiagnosticLimit
	}
	outcome, invokeErr := launcher.Invoke(context.Background(), rpc.Invocation{
		Namespace:   namespace,
		Command:     command,
		Arguments:   arguments,
		OutputMode:  contractOutputMode(mode),
		Context:     invocationContext(selection, namespace, organizationHandleOf(root, selection)),
		Interactive: false,
		// A command that waits on the product declares how long it needs. It
		// is read from the receipt, which is pinned to the executable about to
		// run (ADR 0013), and rpc holds it to MaxTimeout.
		Timeout: declaredTimeout(line.declared),
	})

	// Diagnostics are rendered whatever the outcome, because what a module
	// wrote before failing is usually the only explanation of why.
	output.ModuleDiagnostics(s.Streams.Err, namespace, outcome.Diagnostics.Lines(), outcome.Diagnostics.Truncated)
	for _, line := range outcome.Diagnostics.Lines() {
		s.log.FileDebug("a module wrote a diagnostic", "namespace", namespace, "line", line)
	}

	if invokeErr != nil {
		return invokeErr
	}
	if outcome.Problem != nil {
		return *outcome.Problem
	}
	return output.Result(s.Streams.Out, mode, outcome.Result)
}

// sessionEstablisher is what the broker calls when the product this
// invocation serves has no session of its own yet, or when the issuer will
// not renew the one it has: the login flow for that one product, announced
// first, and refused outright when nothing may open a browser.
//
// The refusal it returns names the control and nothing else. The broker calls
// this hook for two states that read very differently to a user — no session
// at all, and a session that cannot serve the request — and this side of the
// boundary cannot tell them apart: it is handed the product to authorize, not
// what was wrong with what is already stored. Writing the message here made
// every refusal the first one, which is how a product with a live session came
// to be told it had none. The broker knows which state it asked about, so it
// states it; auth.BrowserUnavailable carries the one fact only the shell has.
func (s Shell) sessionEstablisher(selection contexts.Selection, namespace string, noInput bool) func(contexts.ProductAccess) error {
	return func(access contexts.ProductAccess) error {
		settled, err := s.settleProductSessions(selection)
		if err != nil {
			return err
		}
		selection = settled
		// A device secret needs no browser, so it is tried before the gate
		// that refuses one.
		if result, established, err := s.establishFromDeviceSecret(selection, access); err != nil || established {
			if err == nil {
				s.reportWithheldScopes(access, result)
			}
			return err
		}
		if control := s.nonInteractiveControl(noInput); control != "" {
			return auth.BrowserUnavailable{Control: control}
		}
		// Named by the access's own key, so a gateway record is announced
		// as apim/gateway rather than as the product whose session exists.
		if _, err := fmt.Fprintf(s.Streams.Err,
			"The %q product needs to be authorized. Opening the browser to authorize it at %s.\n",
			access.Namespace, access.Issuer); err != nil {
			return err
		}
		result, err := s.establishThroughBrowser(selection, access, nil)
		if err == nil {
			s.reportWithheldScopes(access, result)
		}
		return err
	}
}

// selection resolves the context this invocation runs against: the --context
// flag wins over the CHOREO_CONTEXT environment variable, which wins over the
// document's default context.
//
// A shell with no context document still runs commands: the selection is then
// an empty one, and a module that needs access is refused by the broker with
// guidance rather than run against a guessed target.
func (s Shell) selection(flagName string) (contexts.Selection, error) {
	selected, _, err := s.selectionAndDocument(flagName)
	return selected, err
}

// selectionAndDocument resolves the selection and hands back the document it
// was resolved from.
//
// A command that has to reason about contexts other than the selected one — such
// as choreo logout, which names every context sharing the ended session — reads
// them from this document rather than loading it a second time. Two reads of a
// file a user can edit can disagree, and a command that reported one answer
// about the selection and another about its neighbours would be reporting a
// document that never existed.
func (s Shell) selectionAndDocument(flagName string) (contexts.Selection, contexts.Document, error) {
	name := flagName
	if name == "" {
		name = os.Getenv("CHOREO_CONTEXT")
	}
	root, err := s.stateRoot()
	if err != nil {
		return contexts.Selection{}, contexts.Document{}, err
	}
	document, err := contexts.Load(root)
	if err != nil {
		return contexts.Selection{}, contexts.Document{}, err
	}
	selected, err := document.Select(name)
	return selected, document, err
}

// outputFlagValue reports the value carried by a single argument that spells the
// output flag with its value attached, and the empty string when the argument is
// not that. The separated spellings are handled by the caller, which can see the
// argument that follows.
// The bool reports whether the argument is the shell's attached output flag at
// all, which is separate from whether it carries a usable value. `--output=`
// claims the flag and supplies nothing; reading that as "not the shell's flag"
// would hand the shell's own malformed flag to the module instead of failing
// as the usage error it is.
func outputFlagValue(argument string) (string, bool) {
	for _, prefix := range []string{"--output=", "-o="} {
		if value, found := strings.CutPrefix(argument, prefix); found {
			return value, true
		}
	}
	// A shorthand may carry its value attached with no separator: -ojson. Only
	// an actual mode is claimed that way, so a module flag that merely starts
	// with -o stays the module's to interpret.
	if value, found := strings.CutPrefix(argument, "-o"); found && value != "" && !strings.HasPrefix(value, "=") {
		if _, ok := output.ParseMode(value); ok {
			return value, true
		}
	}
	return "", false
}

// attachedOutput reports whether the argument is the shell's output flag with
// its value attached, however it spells it.
func attachedOutput(argument string) bool {
	_, matched := outputFlagValue(argument)
	return matched
}

// contractOutputMode maps the shell's rendering choice onto the contract value
// the module is told about.
//
// The two are separate types on purpose: output.Mode is what a user asked the
// shell to print, and the contract value is advice sent to a module. They
// happen to coincide today, and nothing should assume they always will.
func contractOutputMode(mode output.Mode) protocol.OutputMode {
	if mode == output.ModeJSON {
		return protocol.OutputModeJSON
	}
	return protocol.OutputModeTable
}

// contextFlagValue reads the value of a --context argument at the front of
// args, in either the "--context <name>" or "--context=<name>" spelling, and
// reports how many arguments it consumed. The caller has already established
// that args starts with one of those two spellings.
//
// An empty name means the flag carried no value. Every command refuses that
// rather than treating the flag as absent: a user who named a context
// explicitly must not silently get another one.
func contextFlagValue(args []string) (name string, consumed int) {
	if value, found := strings.CutPrefix(args[0], "--context="); found {
		return value, 1
	}
	if len(args) < 2 {
		return "", 1
	}
	// A following option is a missing value, not a context named "--output".
	// Taking it would refuse as an unknown context and send the reader looking
	// for a context they never asked for, instead of at the flag they left
	// empty. No context name may begin with "-", so this cannot swallow one.
	if strings.HasPrefix(args[1], "-") {
		return "", 1
	}
	return args[1], 2
}

// missingContextValue refuses a --context flag that carried no value. Every
// command states the refusal identically and differs only in the way back.
func missingContextValue(recovery string) problem.Problem {
	return problem.New(problem.CategoryUsage, "shell.missing_flag_value",
		"--context needs a value").
		WithRecovery(recovery)
}

func missingOutputValue(namespace, flag string) problem.Problem {
	return problem.New(problem.CategoryUsage, "shell.missing_flag_value",
		fmt.Sprintf("%s needs a value", flag)).
		WithRecovery(fmt.Sprintf("Run choreo %s --output %s.", namespace, output.ModeTable))
}

func unknownOutputMode(namespace, value string) problem.Problem {
	supported := make([]string, 0, len(output.Modes()))
	for _, mode := range output.Modes() {
		supported = append(supported, string(mode))
	}
	return problem.New(problem.CategoryUsage, "shell.unknown_output_mode",
		fmt.Sprintf("%q is not an output mode this shell renders", value)).
		WithRecovery(fmt.Sprintf("Run choreo %s --output %s.", namespace, strings.Join(supported, " or --output ")))
}

// credentialVariables names every environment variable the identity reads a
// credential from: its own client secret, and each product's client id and
// secret. Names only, never values.
func credentialVariables(identity contexts.Account) []string {
	var names []string
	for _, name := range []string{identity.Auth.ClientSecretVariable, identity.Auth.CredentialVariable} {
		if name != "" {
			names = append(names, name)
		}
	}
	for _, product := range identity.Products {
		for _, name := range []string{product.ClientIDVariable, product.ClientSecretVariable} {
			if name != "" {
				names = append(names, name)
			}
		}
	}
	return names
}

// declaredTimeout is the deadline a command declares in its module's tree,
// zero (the shell default) when it declares none or the module declares no
// tree at all.
func declaredTimeout(command commandtree.Command) time.Duration {
	return time.Duration(command.TimeoutSeconds) * time.Second
}

// invocationContext is what a module is told about the selected context: its
// name, organization and project, where the product, its gateway and its
// console are, and the organization's handle. Every member is a location or
// a default, never a permission.
func invocationContext(selection contexts.Selection, namespace, organizationHandle string) rpc.InvocationContext {
	return rpc.InvocationContext{
		Name:               selection.Context.Name,
		OrganizationID:     selection.Context.Organization,
		Endpoint:           selection.Identity.Products[namespace].Endpoint,
		GatewayEndpoint:    gatewayEndpoint(selection.Identity, namespace),
		Project:            selection.Context.Project,
		ConsoleEndpoint:    selection.Identity.Products[namespace].Console,
		OrganizationHandle: organizationHandle,
	}
}
