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
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/oauthflow"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// NoInputEnvVar declares that nothing may prompt, open a browser, or wait for a
// human. A job that sets it wants to fail fast on a misconfigured identity
// rather than hang until its own timeout.
//
// It is named for the flag it stands in for. #112 D12 renamed --non-interactive
// to --no-input, the spelling the architecture already used, on the grounds
// that one flag carrying both meanings beats two adjacent spellings for one
// idea; the variable follows so a reader who knows one knows the other.
const NoInputEnvVar = "CHOREO_NO_INPUT"

// loginDeadline bounds how long a browser login waits for the user to come
// back. It is generous because a human is signing in, and it exists at all
// because without it an abandoned login waits forever holding a callback port.
var loginDeadline = 5 * time.Minute

// deviceLoginDeadline is the same bound for a device login, and is longer for a
// plain reason: the user has to reach a second device before they can even
// begin. It is a ceiling and rarely the thing that fires — the deployment
// publishes its own device code lifetime, which the flow honours and which is
// usually shorter.
var deviceLoginDeadline = 15 * time.Minute

// loginFlags are the flags choreo login acts on. --context is the shell's own,
// read off the root's flag set; the other three are declared by loginCommand.
type loginFlags struct {
	// command is the running choreo login, which the setup wizard renders the
	// context it creates through.
	command *cobra.Command
	// contextName selects the context to log in to, and on the creating path
	// names both the identity and the context that login creates. One flag
	// answers both because it answers one question — which context this login
	// is about — and #112 D6 decides it that way.
	contextName string
	// issuer is --url, and its presence is what turns the creating path on. A
	// login without it selects a configured context and behaves exactly as it
	// did before this command could write anything (#112 D5).
	issuer string
	// clientID is --client-id: the OAuth application the operator registered.
	// No WSO2-published client exists for a self-hosted deployment, so the
	// shell cannot invent one.
	clientID string
	noInput  bool
	// cloudEnv is the Choreo Cloud environment CHOREO_CLOUD_ENV named, for a
	// context that was already there; cloudPrepared says the login that wrote
	// the context already installed and recorded its products.
	cloudEnv      string
	cloudPrepared bool
	// only is --only <namespace>: authorize this one product's access instead
	// of every access the identity records.
	only string
	// noProducts is --no-products: authorize the login session alone, and no
	// product beside it.
	noProducts bool
	// device is --device: a context this login creates signs in with a
	// device code. On a context that exists it must agree with its kind.
	device bool
	// cloudCreated says this login wrote the Choreo Cloud context it signs in
	// to, whose kind --device sets once the sign-in has succeeded.
	cloudCreated bool
	// chooseOrganization asks the provider to sign the person in again, where
	// Choreo Cloud offers its organization picker, and runs every authorization
	// after the first in the organization that sign-in was issued in.
	chooseOrganization bool
}

// login establishes the selected context's interactive session.
//
// What it stores is a session, not a credential the user ever sees: the refresh
// token goes straight into the OS secure store, and what reaches the terminal
// is who the login proved you are and which products that identity reaches.
func (s Shell) login(flags loginFlags) error {
	if flags.only != "" && flags.noProducts {
		// Each asks for a different subset of one identity's accesses, and
		// together they ask for two different subsets at once, which is not a
		// request this login can honour. Checked ahead of both paths below,
		// creating and configured alike: the conflict is in the flags
		// themselves, not in what they would otherwise do, and the creating
		// path must never open a browser to reach a refusal that needed no
		// issuer at all.
		return problem.New(problem.CategoryUsage, "shell.conflicting_arguments",
			"--only and --no-products both narrow which sessions this login establishes").
			WithRecovery("Pass --only <namespace> to authorize one product, " +
				"or --no-products to authorize the login session alone, not both.")
	}
	if flags.issuer == "" && flags.clientID == "" {
		// Which context this login is about, asked when the flags leave it
		// open (#186). An answer that sets up a new context arrives as
		// --url, so it takes the creating path below like the flag would.
		resolved, err := s.resolveLoginTarget(flags)
		if errors.Is(err, errNoLoginNeeded) {
			return nil
		}
		if err != nil {
			return err
		}
		flags = resolved
	}
	if flags.issuer != "" {
		return s.loginCreating(flags)
	}
	if flags.clientID != "" {
		// Without --url there is no issuer for this client to be registered
		// with, so the flag has nothing to act on. Refused rather than ignored:
		// the selection that follows reports a missing context document and
		// tells the user to author one, which is advice about the wrong problem
		// and the instruction #112 exists to delete.
		return problem.New(problem.CategoryUsage, "shell.missing_required_flag",
			"choreo login takes --client-id only with --url, which names the issuer the client is registered with").
			WithRecovery(loginUsageRecovery)
	}
	// --device is checked against the context before a Cloud login installs
	// or records anything for it, so a refusal changes nothing.
	if selected, err := s.selection(flags.contextName); err == nil && !flags.cloudCreated {
		if err := s.checkDeviceFlag(flags, selected.Context); err != nil {
			return err
		}
	}
	if err := s.prepareCloudLogin(flags); err != nil {
		return err
	}
	selected, err := s.selection(flags.contextName)
	if err != nil {
		return err
	}
	outcome, err := s.establishAndStore(selected, flags)
	var notAllowed oauthflow.DeviceGrantNotAllowed
	if err != nil && flags.device && flags.cloudCreated && errors.As(err, &notAllowed) {
		if restored := s.recordKind(selected.Context.Name, contexts.KindOAuthBrowser); restored != nil {
			return errors.Join(err, restored)
		}
	}
	if err != nil {
		return err
	}
	if err := s.reportLogin(selected, outcome); err != nil {
		return err
	}
	return output.NextStep(s.Streams.Out, s.loginNext(selected, outcome))
}

// recordKind records how a context signs in.
func (s Shell) recordKind(name, kind string) error {
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	err = contexts.Update(root, func(document contexts.Document) (contexts.Document, error) {
		found, ok := document.Find(name)
		if !ok {
			return document, nil
		}
		found.Login.Kind = kind
		return document.Put(found), nil
	})
	if err != nil {
		return s.explainWriteRefusal(root, err)
	}
	return nil
}

// checkDeviceFlag refuses --device on a context that signs in another way.
// The context's kind is the setting; a flag that overrode it for one login
// would leave the next one signing in differently with nothing to say why.
func (s Shell) checkDeviceFlag(flags loginFlags, context contexts.Context) error {
	if !flags.device || context.Login.Kind == contexts.KindOAuthDevice {
		return nil
	}
	return problem.New(problem.CategoryUsage, "shell.invalid_argument",
		fmt.Sprintf("--device asks for a device-code sign-in, and the %q context signs in with kind %s",
			context.Name, context.Login.Kind)).
		WithRecovery(fmt.Sprintf("Run choreo context edit and set kind: oauth-device in the login of the %q "+
			"context to sign in with a device code from now on, or, without --device, run choreo login%s.",
			context.Name, s.contextArgument(context.Name)))
}

// loginOutcome is what one choreo login established: the first authorization's
// verified identity and every access it stored a session for.
//
// It exists because Shell's methods take a value receiver: a login that
// establishes several accesses cannot leave the later ones on s for login to
// read back, so it returns them instead.
type loginOutcome struct {
	first       oauthflow.Result
	established []contexts.ProductAccess
	// withheld are the scopes each established session asked for and was not
	// granted, by session reference.
	withheld map[string][]string
	// exchanged says whether the context's exchanged records count as ready
	// once the login session is: they run no authorization of their own, and
	// a login narrowed with --only or --no-products did not ask about them.
	exchanged bool
}

// establishAndStore runs every authorization this login is asked for and
// stores the session each one produced.
//
// Both login paths share it. A login that created its identity and a login
// against a configured one differ in what reaches the context document and in
// nothing else, and a second copy of these gates would be a second place for
// them to drift.
func (s Shell) establishAndStore(selected contexts.Selection, flags loginFlags) (loginOutcome, error) {
	// The kind decides before the mode does, so a context that has no login
	// step is told so whether or not the caller asked for one interactively.
	if err := loginKindGate.check(selected); err != nil {
		return loginOutcome{}, err
	}
	// nonInteractiveControl is the same check resolveClientID's mayPrompt
	// consults, kept to one implementation (prompt.go) so a login's browser
	// gate and a text prompt's gate cannot drift into two different answers to
	// "did --no-input or CHOREO_NO_INPUT ask for this". This gate stops short of
	// mayPrompt's terminal check: a device login waits on a person without
	// ever reading this process's own stdin, so whether that descriptor is a
	// terminal is not what decides it.
	if control := s.nonInteractiveControl(flags.noInput); control != "" {
		// Named for the mode actually refused. Both are interactive and both
		// are wrong in CI, but telling a device login it is a browser login
		// sends the reader looking for a browser that was never involved.
		mode := "browser login"
		if selected.Identity.Auth.Kind == contexts.KindOAuthDevice {
			mode = "device login"
		}
		// choreo login writes interactive contexts only, so the recovery names
		// the command that creates the kind automation needs rather than
		// leaving a reader to find the context document's schema.
		return loginOutcome{}, problem.New(problem.CategoryAuthPolicy, "auth.non_interactive",
			mode+" cannot run in non-interactive mode, which "+control+" asked for").
			WithRecovery("Automation uses a client-credentials context, which acquires access " +
				"inline without a login step. Create one with choreo context create <name> " +
				"--login-product <product> --url <url> --client-id <id> " +
				"--client-secret-variable <VARIABLE>, where the variable holds the client secret.")
	}

	selected, err := s.settleProductSessions(selected)
	if err != nil {
		return loginOutcome{}, err
	}
	accesses, err := s.loginAccesses(selected, flags)
	if err != nil {
		return loginOutcome{}, err
	}
	if err := s.endPlatformSession(selected, flags); err != nil {
		return loginOutcome{}, err
	}
	// One tab serves every authorization this login opens in the browser.
	tab := oauthflow.NewTab()
	if flags.chooseOrganization {
		tab = oauthflow.NewSignInTab()
	}
	defer tab.Close()
	outcome := loginOutcome{withheld: map[string][]string{}, exchanged: flags.only == "" && !flags.noProducts}
	for index, access := range accesses {
		result, err := s.establishProduct(selected, access, tab)
		if err != nil {
			// The first access failing leaves nothing established yet, so
			// there is nothing to report beside the error itself. A later
			// access failing leaves the earlier ones' sessions stored and
			// unmentioned by that error, which is the gap this closes.
			if index > 0 {
				s.reportPartialLogin(outcome.established, access)
				err = extendIncompleteLoginRecovery(err, outcome.established, access)
			}
			return loginOutcome{}, err
		}
		if index == 0 {
			outcome.first = result
			if flags.chooseOrganization && selected.Context.WSO2Cloud() {
				chosen := issuedIn(result).ID
				if chosen == "" {
					return loginOutcome{}, problem.New(problem.CategoryAuthPolicy, "auth.organization_not_selected",
						"the identity provider issued the sign-in in no organization").
						WithRecovery("Run choreo org use <organization-id>, or choreo org use with no argument " +
							"and choose an organization in the browser.")
				}
				// Pinned, so the rest cannot land in another organization
				// unnoticed: checkIssuedIn refuses one that does.
				selected.Context.Organization = chosen
			}
		}
		outcome.established = append(outcome.established, access)
		outcome.withheld[access.SessionRef] = withheldScopes(access, result)
	}
	return outcome, nil
}

// reportWithheldScopes says, on the diagnostic stream, which of the scopes an
// authorization a command ran was not granted; a login names them on its
// Products line instead. A provider such as ThunderID
// answers a scope the user holds no role for by leaving it out of an
// otherwise successful grant, and the login is not refused for it: the
// product may serve commands that need only the rest. An issuer that states
// no scopes at all says nothing either way, so nothing is reported.
func (s Shell) reportWithheldScopes(access contexts.ProductAccess, result oauthflow.Result) {
	withheld := withheldScopes(access, result)
	if len(withheld) == 0 {
		return
	}
	// Best effort, as reportPartialLogin: the login itself succeeded.
	_, _ = fmt.Fprintf(s.Streams.Err, "The identity provider left out %s from %s, usually because "+
		"this user's role does not carry them; commands that need them will be refused.\n",
		strings.Join(withheld, ", "), withheldLabel(access))
}

// grantedScopes are the scopes an authorization issued, or nil when it
// stated none.
func grantedScopes(result oauthflow.Result) []string {
	if result.Token == nil {
		return nil
	}
	responseScope, stated := result.Token.Extra("scope").(string)
	if granted := auth.GrantedScopes(responseScope, result.Token.AccessToken); granted != nil {
		return granted
	}
	if stated {
		// A response that states an empty scope granted none of them, which is
		// not the same as one that says nothing.
		return []string{}
	}
	return nil
}

// withheldScopes are the scopes access asked for that the authorization did
// not grant, or nil when it granted them all or stated nothing.
func withheldScopes(access contexts.ProductAccess, result oauthflow.Result) []string {
	granted := grantedScopes(result)
	if granted == nil {
		return nil
	}
	var withheld []string
	for _, scope := range access.Scopes {
		if !slices.Contains(granted, scope) {
			withheld = append(withheld, scope)
		}
	}
	return withheld
}

func withheldLabel(access contexts.ProductAccess) string {
	if access.Namespace == "" {
		return "the login session"
	}
	return fmt.Sprintf("the %q product's session", access.Namespace)
}

// establishedLabel names one authorized access for a user-facing message: its
// namespace, or "the login session" for the bare access a namespace-less
// identity gets.
func establishedLabel(access contexts.ProductAccess) string {
	if access.Namespace == "" {
		return "the login session"
	}
	return access.Namespace
}

// establishedLabels is establishedLabel applied to every access already
// authorized, in the order they were established.
func establishedLabels(established []contexts.ProductAccess) []string {
	labels := make([]string, len(established))
	for i, access := range established {
		labels[i] = establishedLabel(access)
	}
	return labels
}

// reportPartialLogin prints what a login already established before a later
// access failed, on the diagnostic stream, so the partial state is visible
// even when the error itself renders tersely.
func (s Shell) reportPartialLogin(established []contexts.ProductAccess, failed contexts.ProductAccess) {
	// Best effort: the diagnostic stream is not a place a failure can be
	// reported to, and the refusal that follows carries the same names.
	_, _ = fmt.Fprintf(s.Streams.Err, "Established: %s. Not established: %s.\n",
		strings.Join(establishedLabels(established), ", "), failed.Namespace)
}

// extendIncompleteLoginRecovery tells the user, on a mid-login failure, which
// sessions the earlier accesses already established and how to retry only the
// one that failed, keeping those sessions rather than repeating them.
//
// Only a problem.Problem carries recovery text a user reads, so only a
// problem.Problem gets this treatment; any other error passes through
// unchanged, and the caller has nothing further to add to it.
func extendIncompleteLoginRecovery(err error, established []contexts.ProductAccess, failed contexts.ProductAccess) error {
	var reported problem.Problem
	if !errors.As(err, &reported) {
		return err
	}
	sentence := fmt.Sprintf("Already established: %s.", strings.Join(establishedLabels(established), ", "))
	resume := fmt.Sprintf("Run choreo login --only %s to retry just that product; "+
		"the sessions already established are kept.", failed.Namespace)
	recovery := sentence + " " + resume
	// Retrying the product alone presents the same secret again; only a fresh
	// sign-in or the setting helps, and the refusal already names both.
	if reported.Code == deviceSecretUnavailableCode {
		recovery = sentence
	}
	if reported.Recovery != "" {
		recovery = reported.Recovery + " " + recovery
	}
	return withRecovery(err, reported, recovery)
}

// withRecovery is err with the problem it carries given another recovery.
// The errors wrapped beside the problem are kept, so the diagnostic log still
// names them.
func withRecovery(err error, reported problem.Problem, recovery string) error {
	updated := reported.WithRecovery(recovery)
	causes := causesBeside(err)
	if len(causes) == 0 {
		return updated
	}
	return fmt.Errorf("%w: %w", updated, errors.Join(causes...))
}

// causesBeside are the errors wrapped alongside the problem in err's chain.
func causesBeside(err error) []error {
	if _, isProblem := err.(problem.Problem); isProblem {
		return nil
	}
	switch wrapper := err.(type) {
	case interface{ Unwrap() []error }:
		var causes []error
		for _, wrapped := range wrapper.Unwrap() {
			if _, isProblem := wrapped.(problem.Problem); !isProblem {
				causes = append(causes, wrapped)
			}
		}
		return causes
	case interface{ Unwrap() error }:
		return causesBeside(wrapper.Unwrap())
	}
	return nil
}

// loginAccesses is what this login authorizes: every session by default, the
// login session alone under --no-products, one product under --only — both
// of its records, or one of them when named by key.
func (s Shell) loginAccesses(selected contexts.Selection, flags loginFlags) ([]contexts.ProductAccess, error) {
	switch {
	case flags.only != "":
		access, recorded := selected.Identity.Access(flags.only)
		if !recorded {
			return nil, problem.New(problem.CategoryUsage, "shell.invalid_argument",
				fmt.Sprintf("the %q context records no %q product to authorize",
					selected.Identity.Name, flags.only)).
				WithRecovery("Name a product the context records, or one record of it as " +
					"<namespace>/gateway; choreo context show shows them.")
		}
		accesses := []contexts.ProductAccess{access}
		// A product namespace names the whole product: its own record and its
		// gateway record, when it has one. A gateway key names that record
		// alone.
		if gateway, recorded := selected.Identity.Access(contexts.GatewayKey(flags.only)); recorded {
			accesses = append(accesses, gateway)
		}
		// An exchanged record has no authorization to run: its access is
		// minted from the login session when a command needs it. Accesses()
		// skips one for the same reason, and --only resolves a record directly
		// rather than through Accesses, so without this the shell would open a
		// browser for a product that can never answer one and then wait on a
		// loopback listener until the login deadline.
		return withoutExchanged(accesses), nil
	case flags.noProducts:
		if err := checkLoginAccessBinds(selected.Identity); err != nil {
			return nil, err
		}
		return []contexts.ProductAccess{selected.Identity.LoginAccess()}, nil
	default:
		if err := checkLoginAccessBinds(selected.Identity); err != nil {
			return nil, err
		}
		return withoutPlatform(selected.Identity, selected.Identity.Accesses()), nil
	}
}

// withoutPlatform drops a Choreo Cloud context's platform access, which the
// first project command establishes instead, so a login authorizes nothing a
// user who never touches projects would need.
func withoutPlatform(identity contexts.Account, accesses []contexts.ProductAccess) []contexts.ProductAccess {
	return slices.DeleteFunc(accesses, func(access contexts.ProductAccess) bool {
		return identity.IsPlatform(access.Namespace)
	})
}

// endPlatformSession ends the platform session a full login leaves behind:
// the next project command establishes it again from this sign-in, for the
// user and the role it carries now.
func (s Shell) endPlatformSession(selected contexts.Selection, flags loginFlags) error {
	platform, found := selected.Identity.PlatformAccess()
	if !found || flags.only != "" {
		return nil
	}
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	_, err = s.endSession(session.Store{StateRoot: root}, platform)
	return err
}

// withoutExchanged drops the records a login has no authorization to run.
func withoutExchanged(accesses []contexts.ProductAccess) []contexts.ProductAccess {
	kept := make([]contexts.ProductAccess, 0, len(accesses))
	for _, access := range accesses {
		if access.Strategy == contexts.StrategyExchanged {
			continue
		}
		kept = append(kept, access)
	}
	return kept
}

// checkLoginAccessBinds refuses a login whose first authorization has nothing
// to bind to on a deployment that requires it.
//
// An interactive identity whose products are all reached through a grant
// records no direct product at all, so LoginAccess names no namespace and
// binds no resource. On a scoped-refresh deployment that authorization is
// still legal: it is the bare session every module narrows from. On a
// deployment that binds a login to one protected resource, RFC 8707 gives it
// nothing to name, and sending the authorization anyway would ask an issuer
// that requires a resource indicator for one this identity cannot supply.
func checkLoginAccessBinds(identity contexts.Account) error {
	if identity.Auth.Derivation() != contexts.DerivationTokenResource ||
		len(identity.Products) == 0 || identity.LoginAccess().Namespace != "" {
		return nil
	}
	return problem.New(problem.CategoryAuthPolicy, "auth.product_not_configured",
		fmt.Sprintf("the %q context records no product its login can bind to; every product it "+
			"records is reached by a grant", identity.Name)).
		WithRecovery("Record a direct product with choreo context product add <product> --url <url>, then run choreo login.")
}

// checkDerivedResource refuses to open a browser for a derived access this
// deployment could never carry out: a jwt-bearer grant's assertion session
// runs at the account's own issuer, and on a deployment that binds access by
// resource that session needs one exactly as the login session does. A
// document written before this was required still decodes — see
// contexts.Identity.validateDerivation — so the refusal belongs here, at the
// one place that actually needs the resource, rather than at document load.
func checkDerivedResource(identity contexts.Account, access contexts.ProductAccess) error {
	if access.Strategy != contexts.StrategyDerived || access.Resource != "" ||
		identity.Auth.Derivation() != contexts.DerivationTokenResource {
		return nil
	}
	return problem.New(problem.CategoryAuthPolicy, "auth.product_not_configured",
		fmt.Sprintf("the %q product's jwt-bearer grant names no resource for its assertion "+
			"session, which this deployment binds access by", access.Namespace)).
		WithRecovery(fmt.Sprintf("Set products.%s.grant.resource in the context (choreo context edit, or "+
			"the context file and choreo context apply), then run choreo login --only %s.",
			access.Namespace, access.Namespace))
}

// establishProduct runs one authorization at access's issuer, as its client,
// for its scopes and resource, and stores the session it produced under its
// session reference.
//
// It is what Accesses' every entry runs through, whether that entry is the
// login session or a further product: each is one authorization and one
// stored session, and nothing here needs to know which.
func (s Shell) establishProduct(selected contexts.Selection, access contexts.ProductAccess,
	tab *oauthflow.Tab) (oauthflow.Result, error) {
	result, established, err := s.establishFromDeviceSecret(selected, access)
	if err != nil || established {
		return result, err
	}
	return s.establishThroughBrowser(selected, access, tab)
}

// establishThroughBrowser runs one authorization in the browser and stores
// the session it produced.
func (s Shell) establishThroughBrowser(selected contexts.Selection, access contexts.ProductAccess,
	tab *oauthflow.Tab) (oauthflow.Result, error) {
	if err := checkDerivedResource(selected.Identity, access); err != nil {
		return oauthflow.Result{}, err
	}
	// Recorded before the flow starts, because the commonest login failure is a
	// deployment that answers a request the user cannot see. Who the issuer is,
	// which grant was chosen, and which application asked are the facts that
	// make a refusal from that issuer readable. The client identifier is public
	// by definition and the scopes are the identity document's, so nothing here
	// is credential material.
	s.log.Debug("starting a login",
		"context", selected.Context.Name,
		"product", access.Namespace,
		"strategy", access.Strategy,
		"grant_kind", selected.Identity.Auth.Kind,
		"issuer", access.Issuer,
		"client_id", access.ClientID,
		"scopes", strings.Join(access.Scopes, " "),
		"resource", access.Resource)
	result, err := s.establishSession(selected, access, tab)
	if err != nil {
		return oauthflow.Result{}, err
	}
	// A session is a refresh token. A login that produced none cannot be stored
	// as one, and storing the access token alone would leave a session that
	// expires in minutes and cannot renew itself.
	if result.Token.RefreshToken == "" {
		return oauthflow.Result{}, problem.New(problem.CategoryAuthPolicy, "auth.credential_unavailable",
			"the login completed without a refresh token, so no session can be stored").
			WithRecovery("Grant the registered OAuth application the offline_access scope, " +
				"then run choreo login again.")
	}

	if err := checkIssuedIn(selected.Context, result); err != nil {
		s.revokeUnused(access, result)
		return oauthflow.Result{}, err
	}
	if signsInWithDeviceCode(selected.Identity, access) {
		if err := s.checkConfirmedIn(selected.Context, result); err != nil {
			s.revokeUnused(access, result)
			return oauthflow.Result{}, err
		}
	}
	// The token itself is never logged, here or anywhere: what a reader needs
	// is that the issuer answered and when the access it granted runs out.
	s.log.Debug("the login completed",
		"subject", result.Subject,
		"access_expires_at", result.Token.Expiry.UTC().Format(time.RFC3339),
		"credential_ref", access.SessionRef)
	establishedBy := ""
	if signsInWithDeviceCode(selected.Identity, access) {
		establishedBy = session.EstablishedByDeviceCode
		if err := s.noticeUnnamedSignIn(selected.Identity, result); err != nil {
			return oauthflow.Result{}, err
		}
	}
	return result, s.storeSession(access, result, establishedBy)
}

// unnamedSignInNotice is said once when a device-code sign-in at ThunderID
// names neither the user nor the organization it is in.
const unnamedSignInNotice = "The sign-in service didn't say who you are or which organization you're in, " +
	"so some details may not show."

// noticeUnnamedSignIn says unnamedSignInNotice when a device-code sign-in at
// ThunderID names no email or name, or no organization, as its device grant
// does today (thunder-id/thunderid#6991). The sign-in still counts.
func (s Shell) noticeUnnamedSignIn(identity contexts.Account, result oauthflow.Result) error {
	if !signsInAtThunderID(identity) {
		return nil
	}
	noUser, noOrganization := result.Email == "" && result.Name == "", issuedIn(result).ID == ""
	if !noUser && !noOrganization {
		return nil
	}
	var missing []string
	if result.Email == "" {
		missing = append(missing, "email")
	}
	if result.Name == "" {
		missing = append(missing, "name")
	}
	if noOrganization {
		missing = append(missing, "ouId")
	}
	s.log.Debug("the device-code sign-in named no user or organization",
		"missing_claims", strings.Join(missing, " "), "see", "thunder-id/thunderid#6991")
	_, err := fmt.Fprintln(s.Streams.Err, unnamedSignInNotice)
	return err
}

// signsInWithDeviceCode reports whether access is authorized by a device
// code. At ThunderID that is the sign-in alone on a device-code context: its
// other products follow the productSessions setting, which has no device-code
// value. Elsewhere every authorization of such a context is one.
func signsInWithDeviceCode(identity contexts.Account, access contexts.ProductAccess) bool {
	if identity.Auth.Kind != contexts.KindOAuthDevice {
		return false
	}
	return !signsInAtThunderID(identity) || access.SessionRef == identity.LoginAccess().SessionRef
}

// storeSession stores what one authorization produced as access's session,
// with the scopes it was granted.
func (s Shell) storeSession(access contexts.ProductAccess, result oauthflow.Result, establishedBy string) error {
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	store := session.Store{StateRoot: root}
	// The refresh token's own lifetime, when the token response discloses one
	// as refresh_token_expires_in, read through the same rule
	// internal/auth/narrowing.go's tokenResponse applies to the identical
	// member on the rotation path, so the two paths cannot drift apart on
	// what counts as stated. Any other shape (including absent) leaves this
	// at the zero value, which R7 (#112) treats as the expected case rather
	// than a reason to invent one.
	sessionExpiresAt := time.Time{}
	if seconds, ok := auth.LifetimeSeconds(result.Token.Extra("refresh_token_expires_in")); ok {
		sessionExpiresAt = time.Now().Add(time.Duration(seconds) * time.Second).UTC()
	}
	err = store.WithLock(access.SessionRef, func() error {
		return store.Save(access.SessionRef, session.Session{
			Issuer:           access.Issuer,
			RefreshToken:     result.Token.RefreshToken,
			AccessToken:      result.Token.AccessToken,
			ExpiresAt:        result.Token.Expiry.UTC(),
			Subject:          result.Subject,
			Name:             result.Name,
			Email:            result.Email,
			IDToken:          result.IDToken,
			SessionExpiresAt: sessionExpiresAt,
			Strategy:         access.Strategy,
			ClientID:         access.ClientID,
			Scopes:           access.Scopes,
			Resource:         access.Resource,
			Audience:         access.Audience,
			Bound:            true,
			Granted:          grantedScopes(result),
			DeviceSecret:     result.DeviceSecret,
			// The secret is stored as returned and its expiry read without
			// verifying it: only the provider that signed it ever checks it.
			DeviceSecretExpiresAt: auth.DeviceSecretExpiry(result.DeviceSecret),
			EstablishedBy:         establishedBy,
		})
	})
	return err
}

// establishSession runs the login mode the selected account's kind names, for
// one access.
//
// The two modes differ in how a person proves who they are and in nothing else:
// each returns the same result, and each is given the diagnostic stream to
// print on. What they print is an instruction to act on, not this command's
// result, so a user who redirects standard output still sees the URL or the
// code the login cannot finish without, and the result stream carries only the
// report.
func (s Shell) establishSession(selected contexts.Selection, access contexts.ProductAccess,
	tab *oauthflow.Tab) (oauthflow.Result, error) {
	if signsInWithDeviceCode(selected.Identity, access) {
		// A longer deadline than the browser login's, because a longer errand:
		// the person has to reach another device, open a browser on it, and
		// type a code, where a browser login's user is already looking at the
		// page. The deployment's own code lifetime bounds this further, and
		// almost always to something shorter.
		ctx, cancel := context.WithTimeout(context.Background(), deviceLoginDeadline)
		defer cancel()
		// No organization: ThunderID serves the device grant only at its
		// plain endpoints, so the sign-in lands where the verification page
		// takes the person, and checkIssuedIn holds it to the context's.
		return oauthflow.DeviceLogin{
			Issuer:    access.Issuer,
			IssuerID:  access.IssuerID,
			ClientID:  access.ClientID,
			Scopes:    access.Scopes,
			Resource:  access.Resource,
			DeviceSSO: asksForDeviceSecret(selected.Identity, access),
			Out:       s.Streams.Err,
			Log:       s.log,
		}.Run(ctx)
	}
	ctx, cancel := context.WithTimeout(context.Background(), loginDeadline)
	defer cancel()
	return oauthflow.Login{
		Issuer:       access.Issuer,
		IssuerID:     access.IssuerID,
		ClientID:     access.ClientID,
		Scopes:       access.Scopes,
		Resource:     access.Resource,
		Label:        access.Namespace,
		DeviceSSO:    asksForDeviceSecret(selected.Identity, access),
		Organization: cloudOrganization(selected.Context),
		Tab:          tab,
		OpenBrowser:  s.OpenBrowser,
		Out:          s.Streams.Err,
	}.Run(ctx)
}

// reportLogin states which context the login was for, who it proved you are,
// the organization it was issued in, which products are ready, and that you
// are now logged in. What each product was reached by is choreo whoami -o
// json's to say.
//
// Every value here came out of a verified identity token, the token response
// or the context document. None of it is token material.
func (s Shell) reportLogin(selected contexts.Selection, outcome loginOutcome) error {
	if _, err := fmt.Fprintln(s.Streams.Out); err != nil {
		return err
	}
	fields := [][2]string{
		{"Context", selected.Context.Name},
		{"Email", signedInAs(outcome.first.Email, outcome.first.Name, outcome.first.Subject)},
	}
	if organization := issuedIn(outcome.first); !organization.IsZero() {
		fields = append(fields, [2]string{"Organization", organization.Label()})
	}
	products := "none"
	if ready := readyProducts(selected.Identity, outcome); len(ready) > 0 {
		labels := make([]string, len(ready))
		for i, product := range ready {
			labels[i] = product.label()
		}
		products = strings.Join(labels, ", ")
	}
	fields = append(fields, [2]string{"Products", products}, [2]string{"Status", "logged in"})
	return output.Fields(s.Streams.Out, fields)
}

// loginNext names the command that moves a person on from the login: the
// first ready product's status, or how to add a product when none is.
func (s Shell) loginNext(selected contexts.Selection, outcome loginOutcome) string {
	flag := s.contextFlag(selected.Context.Name)
	if ready := readyProducts(selected.Identity, outcome); len(ready) > 0 {
		return "Run choreo " + ready[0].namespace + " status" + flag + " to see what to run first."
	}
	if len(selected.Identity.Products) > 0 {
		return "Run choreo login" + flag + " to authorize the products the context records."
	}
	if selected.Context.WSO2Cloud() {
		return "Run choreo product install <product>, then choreo login" + flag + " to record it on this context."
	}
	return "Run choreo context product add <product> --url <url>" + flag + " to record where a product runs."
}

// contextFlag is the --context a next step needs to act on the named
// context: none when a command without one already does.
func (s Shell) contextFlag(name string) string {
	if current, err := s.selection(""); err == nil && current.Context.Name == name {
		return ""
	}
	return " --context " + name
}

// readyProduct is one product a login left ready, with the scopes it asked
// for and was not granted.
type readyProduct struct {
	namespace string
	withheld  []string
}

func (p readyProduct) label() string {
	if len(p.withheld) == 0 {
		return p.namespace
	}
	return p.namespace + " (without " + strings.Join(p.withheld, ", ") + ")"
}

// readyProducts are the products the context records whose session this login
// established, or which are reached through the login session it established,
// in the order the context records them. A gateway record counts toward its
// product.
func readyProducts(identity contexts.Account, outcome loginOutcome) []readyProduct {
	established := map[string]bool{}
	for _, access := range outcome.established {
		established[access.SessionRef] = true
	}
	loginReady := established[identity.LoginAccess().SessionRef]
	var ready []readyProduct
	index := map[string]int{}
	for _, key := range identity.RecordKeys() {
		access, ok := identity.Access(key)
		if !ok {
			continue
		}
		reached := established[access.SessionRef] ||
			(access.Strategy == contexts.StrategyExchanged && loginReady && outcome.exchanged)
		if !reached {
			continue
		}
		namespace := key
		if product, gateway := contexts.SplitGatewayKey(key); gateway {
			namespace = product
		}
		at, seen := index[namespace]
		if !seen {
			at = len(ready)
			index[namespace] = at
			ready = append(ready, readyProduct{namespace: namespace})
		}
		for _, scope := range outcome.withheld[access.SessionRef] {
			if !slices.Contains(ready[at].withheld, scope) {
				ready[at].withheld = append(ready[at].withheld, scope)
			}
		}
	}
	return ready
}

// signedInAs names the signed-in person in one value: the email when the
// identity token carried one, the display name when it did not, and the
// subject when it carried neither. A device login may verify none of them,
// because RFC 8628's grant is not defined to carry an identity token; that
// reads "-" rather than a blank a reader would take for a failed load.
func signedInAs(email, name, subject string) string {
	for _, candidate := range []string{email, name, subject} {
		if candidate != "" {
			return candidate
		}
	}
	return "-"
}

// loginUsageRecovery is the way back from every choreo login usage refusal.
const loginUsageRecovery = "Run choreo login [--url <issuer> --client-id <id>] " +
	"[--context <name>] [--no-input]."
