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

package oauthflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"

	oidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/wso2/wso2-cli/internal/auth/oidcdiscovery"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// DeviceLogin runs one RFC 8628 Device Authorization Grant login.
//
// It exists for the machine the browser login cannot serve. That login binds a
// loopback listener and waits to be redirected back to it, so finishing it
// needs a browser that can reach 127.0.0.1 on this machine — which a developer
// working over SSH, or inside a container, does not have. This flow binds
// nothing and waits for nothing local: the shell prints a short URI and a code,
// and the approval happens on whatever device the person actually has a browser
// on.
//
// What it produces is what the browser login produces, so everything downstream
// of a session is identical and no product module can tell the two apart.
type DeviceLogin struct {
	// Issuer is the OpenID provider to discover and authenticate against.
	Issuer string
	// IssuerID is the issuer identifier the context declares the provider
	// names, as on Login.
	IssuerID string
	// ClientID is the public OAuth client this shell presents itself as. As in
	// the browser login there is no client secret; here the device code is what
	// binds the eventual token to the request this process made.
	ClientID string
	// Scopes are the permissions to request beyond openid and offline_access —
	// the identity's product scope union.
	Scopes []string
	// Resource is the RFC 8707 resource indicator the authorization names,
	// for a provider such as ThunderID that binds a session to one resource
	// server when it is authorized. Empty sends none.
	Resource string
	// DeviceSSO asks ThunderID for a device secret beside the tokens, when the
	// discovery document lists the device_sso scope, as Login.DeviceSSO does.
	DeviceSSO bool
	// Log receives the provider's own error and description under --verbose.
	// The refusal shown to the person never repeats them.
	Log *output.Logger
	// HTTPClient serves discovery, the device authorization request, and the
	// polling. It defaults to http.DefaultClient.
	HTTPClient *http.Client
	// Out receives the verification instructions. It defaults to standard
	// output, because a device login whose code goes nowhere is a login nobody
	// can complete.
	Out io.Writer
}

// Run performs the login and returns the issued token with the identity behind
// it.
//
// The protocol is x/oauth2's, deliberately: it owns the polling rule this flow
// most needs to get right — poll no faster than the interval the deployment
// advertised, add five seconds for this and every later request when told to
// slow down, and stop when the code expires. Reimplementing that would put the
// shell in the position of load-testing deployments it does not own.
//
// What this file owns is the part no library can: refusing a deployment that
// does not offer the grant before anything is printed, presenting two values so
// they survive being carried to another device, and turning every failure into
// a typed problem that never repeats the deployment's own words.
func (d DeviceLogin) Run(ctx context.Context) (Result, error) {
	ctx = oidc.ClientContext(ctx, d.httpClient())
	provider, err := oidcdiscovery.Discover(ctx, d.Issuer, d.IssuerID)
	if err != nil {
		return Result{}, err
	}

	endpoint := provider.Endpoint()
	// The advertised endpoint is the capability test, and it is made before a
	// code is printed rather than after. A deployment that does not offer the
	// grant would otherwise leave a user reading out a code towards an approval
	// screen that does not exist, and blaming themselves for it.
	if endpoint.DeviceAuthURL == "" {
		return Result{}, oidcdiscovery.Failed(
			"the identity provider does not advertise the device authorization grant",
			"Enable the device authorization grant on the registered OAuth application, or select a "+
				"context that logs in through the browser. Not every deployment offers this "+
				"grant.")
	}
	// A public client names itself in the request body, as RFC 6749 requires of
	// one. Saying so explicitly also spares every request the library's probe
	// with HTTP Basic credentials this shell does not have.
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	var capabilities struct {
		ScopesSupported []string `json:"scopes_supported"`
	}
	_ = provider.Claims(&capabilities)
	config := oauth2.Config{ClientID: d.ClientID, Endpoint: endpoint,
		Scopes: d.scopes(d.DeviceSSO && slices.Contains(capabilities.ScopesSupported, scopeDeviceSSO))}
	var options []oauth2.AuthCodeOption
	if d.Resource != "" {
		options = append(options, oauth2.SetAuthURLParam("resource", d.Resource))
	}

	authorization, err := config.DeviceAuth(ctx, options...)
	if err != nil {
		d.logRefusal("the identity provider refused the device authorization", err)
		return Result{}, deviceAuthorizationRefused(err)
	}
	authorization.Interval = usableInterval(authorization.Interval) + pollMarginSeconds
	if err := d.present(authorization); err != nil {
		return Result{}, err
	}

	token, err := config.DeviceAccessToken(d.noticingSlowDown(ctx, endpoint.TokenURL), authorization)
	if err != nil {
		d.logRefusal("the device authorization ended without tokens", err)
		return Result{}, approvalFailed(err)
	}
	return d.identify(ctx, provider, token)
}

// slowDownNotice is said once when the provider asks for slower polling,
// which x/oauth2 acts on without telling anyone.
const slowDownNotice = "The sign-in service asked the shell to check less often, so it is waiting a " +
	"little longer between checks."

// noticingSlowDown is ctx with an HTTP client that says slowDownNotice the
// first time the token endpoint answers slow_down.
func (d DeviceLogin) noticingSlowDown(ctx context.Context, tokenURL string) context.Context {
	client := *d.httpClient()
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	client.Transport = &slowDownNoticer{base: base, tokenURL: tokenURL, out: d.out()}
	return oidc.ClientContext(ctx, &client)
}

// slowDownInspectLimit bounds how much of a refused token response is read to
// tell slow_down apart; the client reading it after has its own limit.
const slowDownInspectLimit = 64 << 10

type slowDownNoticer struct {
	base     http.RoundTripper
	tokenURL string
	out      io.Writer
	said     sync.Once
}

func (n *slowDownNoticer) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := n.base.RoundTrip(request)
	if err != nil || response.StatusCode != http.StatusBadRequest || request.URL.String() != n.tokenURL {
		return response, err
	}
	body, readErr := io.ReadAll(io.LimitReader(response.Body, slowDownInspectLimit+1))
	response.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), response.Body), response.Body}
	if readErr != nil || len(body) > slowDownInspectLimit {
		return response, nil
	}
	var answer struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &answer) == nil && answer.Error == "slow_down" {
		n.said.Do(func() { _, _ = fmt.Fprintln(n.out, slowDownNotice) })
	}
	return response, nil
}

const (
	// defaultPollIntervalSeconds is the interval RFC 8628 section 3.2 requires
	// a client to assume when the deployment advertises none.
	defaultPollIntervalSeconds = 5
	// maxPollIntervalSeconds is the longest advertised interval this shell will
	// carry into its polling arithmetic. It is far beyond any deadline a login
	// runs under, so clamping here cannot make the shell poll sooner than a
	// deployment asked: an interval this long means the code expires before a
	// single poll either way.
	maxPollIntervalSeconds = 3600
	// pollMarginSeconds is added to the interval because a deployment may
	// measure it between arrivals with no tolerance, as ThunderID does: polls
	// on an exact ticker then arrive a few milliseconds early after network
	// jitter, and each is answered slow_down.
	pollMarginSeconds = 1
)

// usableInterval replaces a polling interval this shell cannot act on.
//
// RFC 8628 lets the deployment choose the interval, and x/oauth2 substitutes
// the specification's default only when the member is exactly zero. Every other
// unusable value is carried into time.NewTicker, which panics on a non-positive
// duration — so a deployment answering with a negative interval, or one large
// enough to overflow the conversion to nanoseconds, would take the shell down
// with a stack trace.
//
// That matters beyond tidiness. A panic escapes the problem type entirely: it
// prints a Go stack trace rather than a refusal, and it exits with a code
// outside the class list a script branches on. This shell renders typed
// problems; what a deployment says must not be able to stop it doing that.
func usableInterval(advertised int64) int64 {
	switch {
	case advertised <= 0:
		return defaultPollIntervalSeconds
	case advertised > maxPollIntervalSeconds:
		return maxPollIntervalSeconds
	default:
		return advertised
	}
}

// present writes the two values the user has to carry to another device.
//
// Both are printed on their own indented line rather than inside a sentence,
// because a terminal that wraps must not be able to split either one. The user
// code is written exactly as the deployment issued it: RFC 8628 section 6.1
// already asks a deployment to make the value readable, and the deployment is
// the party that validates what gets typed back, so a shell that re-cased it or
// stripped its separator would be prettifying a value it does not own.
//
// The device code is never printed. It is the value exchangeable for a session,
// and only the user code is meant for human eyes.
func (d DeviceLogin) present(authorization *oauth2.DeviceAuthResponse) error {
	_, err := fmt.Fprintf(d.out(),
		"To log in, visit:\n\n    %s\n\nand enter the code:\n\n    %s\n\n",
		authorization.VerificationURI, authorization.UserCode)
	if err != nil {
		return notCompleted("the shell could not print the instructions this login needs",
			"Run choreo login with its diagnostic output attached to your terminal.")
	}
	// The complete URI carries the code already, so it saves typing on a device
	// that can follow a link. It is offered second and never alone: it cannot be
	// read aloud, and RFC 8628 makes it optional, so a login must not depend on
	// a deployment publishing one.
	if authorization.VerificationURIComplete != "" {
		_, _ = fmt.Fprintf(d.out(), "Or open this link, which fills in the code for you to confirm:\n\n    %s\n\n",
			output.Subtle(d.out(), authorization.VerificationURIComplete))
	}
	_, _ = fmt.Fprint(d.out(), "Waiting for you to approve this login...\n")
	return nil
}

// identify reads who the login proved you are.
//
// Absent and invalid are two different answers here, and the difference is the
// whole of this function.
//
// A *missing* identity token does not fail a device login, unlike a browser
// one. The browser login can afford to refuse because the authorization code
// flow is defined to carry one and there is a nonce to check it against; RFC
// 8628 defines no nonce, and whether WSO2 deployments return an identity token
// from this grant is not measured. The session is the refresh token, so a login
// that produced one has produced everything the shell needs, and refusing over
// a claim nothing depends on would let an unmeasured behaviour decide whether
// this flow works at all. What binds the answer to this process instead is the
// device code: it was minted for this request and is spent by it.
//
// A token that is *present and does not verify* is refused, exactly as the
// browser login refuses it. Nothing was wrong with the deployment's silence;
// something is wrong with its answer — a client identifier naming another
// application, an issuer that did not sign what it sent, a clock that disagrees.
// Every one of those is a fault the user can go and fix, and every one of them
// is invisible if the shell quietly reports no subject and carries on. Tolerating
// silence is a decision about an unmeasured protocol; tolerating a bad signature
// would be a decision to stop looking.
func (d DeviceLogin) identify(
	ctx context.Context, provider *oidc.Provider, token *oauth2.Token,
) (Result, error) {
	deviceSecret, _ := token.Extra("device_secret").(string)
	result := Result{Token: token, DeviceSecret: deviceSecret}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return result, nil
	}
	verified, err := provider.Verifier(&oidc.Config{ClientID: d.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Result{}, identityNotVerified(err)
	}
	var claims struct {
		Email      string `json:"email"`
		Name       string `json:"name"`
		GivenName  string `json:"given_name"`
		FamilyName string `json:"family_name"`
	}
	_ = verified.Claims(&claims)
	result.Subject = verified.Subject
	result.IDToken = raw
	result.Email = claims.Email
	// See displayName's own doc comment in login.go for the order it resolves
	// in; a device login reads the identical claims off the identical identity
	// token shape, so the two flows must not learn two different names for the
	// same session.
	result.Name = displayName(claims.Name, claims.GivenName, claims.FamilyName, claims.Email)
	return result, nil
}

// approvalFailed reports a device authorization that ended without a token, and
// says which of the endings it was.
//
// The code is the same for all of them because the caller is left in one place,
// holding no session. The message is not, because the reader is not: a person
// who declined the request themselves, a person who was too slow, and a person
// whose deployment broke have three different things to do, and only one of them
// is helped by simply running the command again.
//
// RFC 8628's two waiting answers — authorization_pending and slow_down — never
// arrive here. They are how the deployment says "keep going", the library acts
// on both, and neither is a failure to report.
func approvalFailed(err error) error {
	var refusal *oauth2.RetrieveError
	if errors.As(err, &refusal) {
		switch refusal.ErrorCode {
		case "access_denied":
			return notCompleted("the login was declined at the identity provider",
				"Run choreo login again and approve the request, checking that the code shown in the "+
					"terminal is the one on the approval screen.")
		case "expired_token":
			return notCompleted("the approval window closed before this login was approved",
				"Run choreo login again and approve the request promptly. The code is short-lived by "+
					"design.")
		}
		return notCompleted("the identity provider refused to complete this device login",
			"Retry choreo login. If it keeps failing, confirm the client identifier and that the OAuth "+
				"application is registered for the device authorization grant.")
	}
	// The library turns an elapsed deadline into the context's own error. The
	// user is where an expired code leaves them, and is told the same thing.
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return notCompleted("this login was not approved in time",
			"Run choreo login again and approve the request promptly. The code is short-lived by design.")
	}
	return notCompleted("the shell lost contact with the identity provider while waiting for approval",
		"Check that this machine can reach the issuer of the selected context, then retry choreo login.")
}

// scopes asks for the same permissions a browser login asks for, so a session
// established either way narrows down to the same product access afterwards.
func (d DeviceLogin) scopes(deviceSSO bool) []string {
	return Login{Scopes: d.Scopes}.scopes(deviceSSO)
}

func (d DeviceLogin) logRefusal(message string, err error) {
	var refusal *oauth2.RetrieveError
	if errors.As(err, &refusal) {
		d.Log.Debug(message, "provider_error", refusal.ErrorCode,
			"provider_error_description", refusal.ErrorDescription)
		return
	}
	d.Log.Debug(message, "error", err.Error())
}

// deviceAuthorizationRefused reports a device authorization the provider
// would not start. unauthorized_client is told apart because its way out is
// the context's own setting: the client is not registered for the grant, so
// retrying cannot help and a browser sign-in can.
// DeviceGrantNotAllowed is a provider's unauthorized_client answer to a
// device authorization: the application is not registered for the grant, so
// no retry gets past it. It unwraps to the problem it is reported as.
type DeviceGrantNotAllowed struct{ problem problem.Problem }

func (d DeviceGrantNotAllowed) Error() string { return d.problem.Error() }

// Unwrap is the problem the refusal is reported as.
func (d DeviceGrantNotAllowed) Unwrap() error { return d.problem }

func deviceAuthorizationRefused(err error) error {
	var refusal *oauth2.RetrieveError
	if errors.As(err, &refusal) && refusal.ErrorCode == "unauthorized_client" {
		return DeviceGrantNotAllowed{problem: notCompleted(
			"the OAuth application this context signs in as is not registered for the device "+
				"authorization grant (unauthorized_client)",
			"Run choreo context edit and set kind: oauth-browser in the selected context's login to sign "+
				"in through the browser, or ask the identity provider's administrator to allow the device "+
				"code grant for the application.")}
	}
	return notCompleted(
		"the identity provider would not start a device authorization for this login",
		"Confirm the client identifier in the selected context, and that its OAuth application is "+
			"registered for the device authorization grant, then retry choreo login.")
}

// httpClient wraps the caller's client so a key set is read for its keys and
// not for the certificates beside them. See certificateStripper — WSO2
// deployments publish certificates Go will not parse, and this flow verifies
// identity tokens against those key sets exactly as the browser login does.
func (d DeviceLogin) httpClient() *http.Client {
	return Login{HTTPClient: d.HTTPClient}.httpClient()
}

func (d DeviceLogin) out() io.Writer {
	return Login{Out: d.Out}.out()
}
