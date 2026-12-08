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

// Package fakeissuer is a deterministic OIDC issuer for authentication tests.
//
// It serves discovery, authorization, token, JWKS, and introspection endpoints
// on an in-test HTTP server and signs real RS256 JWTs, so the code under test
// exercises the same verification path a production issuer would demand. It is
// a test fixture: auto-approving, single-user, and configurable only where a
// test needs to model a backend's behavioral differences (refresh scope
// handling and refresh-token rotation).
package fakeissuer

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// Options configure how the issuer behaves at its token endpoint.
type Options struct {
	// RefreshScopeMode is how the refresh grant treats a narrower scope
	// request: "honor" narrows the issued token (IS-source behavior), "ignore"
	// returns the original full scope set, "reject" answers invalid_scope.
	// The default is "honor".
	RefreshScopeMode string
	// ClientScopeMode is how the client-credentials grant treats the scopes a
	// request asks for: "honor" issues exactly them, "ignore" issues
	// ClientScopes whatever was asked for, "reject" answers invalid_scope. The
	// default is "honor". It is separate from RefreshScopeMode because a
	// deployment may narrow one grant and not the other.
	ClientScopeMode string
	// ClientScopes is the permission set the registered client carries. It is
	// what an "ignore" issuer answers a client-credentials request with,
	// modeling a deployment that hands out the application's whole authority
	// regardless of what a request asked for.
	ClientScopes []string
	// ClientSecret is the secret the registered client must present on the
	// client-credentials grant. When empty the issuer takes any non-empty
	// secret, so only a test whose subject is a wrong credential has to state
	// one.
	ClientSecret string
	// ScopeGatedClaims mints an identity token's profile and email claims only
	// when the grant carries the profile and email scopes, as OpenID Connect
	// Core section 5.4 has it and as ThunderID was measured doing on
	// 2026-09-10. Off by default, because most tests here are about something
	// other than claims and were written against a fixture that minted email
	// unconditionally. A test about what a login learns of the person must turn
	// it on: without it the fixture hands over a name no real deployment
	// would, which is how a login that never asked for one shipped once.
	ScopeGatedClaims bool
	// ExchangeGrant registers RFC 8693 token exchange on this issuer. The
	// grant it runs is modelled on ThunderID as measured on 2026-09-09: the
	// subject token must be one this issuer minted, the resource indicator
	// decides the audience, no refresh token comes back, and the resource
	// server permissions the subject token carried are dropped rather than
	// carried across. A test that asked for scopes here would be asserting
	// behaviour no measured deployment has.
	ExchangeGrant bool
	// ExchangeAudience overrides the audience the exchange stamps in,
	// ignoring the resource the request asked for. It models the deployment
	// that answers 200 with a token bound somewhere else — which is what
	// ThunderID does for a request that says audience where it should say
	// resource, and is the only thing the shell's binding check catches.
	ExchangeAudience string
	// Host replaces the host of the issuer identifier, keeping the port the
	// test server listens on. It exists because 127.0.0.1 is not a name: a
	// caller that derives a name from the issuer host has nothing to derive
	// from, and a test of that derivation needs an issuer identifier with a
	// hostname in it. The substitute must resolve to the loopback interface,
	// so "localhost" is the only value worth passing. The substitution is
	// textual and looks for 127.0.0.1, so it does nothing for a test server
	// bound to an IPv6 loopback address.
	Host string
	// IssuerIdentifier is the issuer this fake names when it is not its URL,
	// such as "example-idp". When set it is the discovery document's issuer
	// member and the iss of every token the fake mints and introspects, while
	// every endpoint is still served from URL.
	IssuerIdentifier string
	// IDTokenIssuer overrides the iss minted into identity tokens alone,
	// modelling a provider whose identity tokens name an issuer other than
	// the one its discovery document does.
	IDTokenIssuer string
	// PlaintextEndpoint advertises the key set on a plain-HTTP host that is
	// not loopback, modelling a deployment configured with an http:// public
	// URL. The key set is never fetched from there; a client that accepts the
	// document has already failed.
	PlaintextEndpoint bool
	// IssuerPath is appended to the server URL to name the issuer, as in
	// "/oauth2/token" for Identity Server and Asgardeo, whose issuer is not
	// the bare host. Every endpoint is served below it.
	IssuerPath string
	// Audience is the aud claim minted into access tokens. A request carrying a
	// resource indicator overrides it, exactly as a deployment that binds tokens
	// to a named resource server does.
	Audience string
	// OrganizationClaim is the org_id an access token names. When it is empty
	// a token carries no organization claim at all, which is what Asgardeo
	// issues outside a sub-organization setup — and therefore what a resource
	// server has to accept, binding the token to an organization through the
	// issuer it trusts rather than through a claim.
	OrganizationClaim string
	// OrganizationUnits are the ThunderID organizations this user belongs
	// to. The first is the one the browser session is in; an authorization
	// at /ou/{id}/authorize is issued in the one it names, as Choreo Cloud was
	// measured doing. Each token carries its organization's ouId, ouName and
	// ouHandle claims. Empty, no token carries them.
	OrganizationUnits []OrganizationUnit
	// ChosenOrganizationUnit is the id of the organization the person picks
	// when an authorization at the root endpoint asks them to sign in again
	// with prompt=login, as ThunderID's organization picker lets them.
	// Empty, the sign-in stays in the browser session's organization; an id
	// none of OrganizationUnits carries issues tokens naming no organization.
	ChosenOrganizationUnit string
	// Name, GivenName, and FamilyName are the OIDC standard name claims minted
	// into the identity token when set, modeling the claims ThunderID's
	// identity token carries alongside email. All three are empty by default:
	// most tests care only about the subject and the fixed email claim below,
	// and a claim this fixture does not model must not appear in a token just
	// because a field exists to carry it.
	Name       string
	GivenName  string
	FamilyName string
	// RequireResource refuses any authorization request that carries no RFC 8707
	// resource indicator, and mints the audience from the one it was given.
	//
	// It models a deployment that decides the audience at authorization time
	// rather than from the application's registration — ThunderID, measured at
	// v1.0.0-beta, which answers invalid_target without one. The consequence
	// worth modeling is not the refusal but what follows from it: a session
	// established this way reaches exactly one protected resource.
	RequireResource bool
	// RegisteredResource is the only protected resource this deployment knows,
	// when it is set. A request naming any other, at authorization or on the
	// client-credentials grant, is refused with invalid_target, modeling a
	// resource server that was never registered — the same OAuth error as a
	// request that named none, arriving for the opposite reason.
	RegisteredResource string
	// WithheldScopes are permissions this user holds no role for. An
	// authorization asking for one answers 200 with it left out of the issued
	// token, as ThunderID was measured doing on 2026-11-13.
	WithheldScopes []string
	// DeviceSSO models ThunderID's device secret, as measured on 2026-11-13:
	// discovery lists the device_sso scope, an authorization that asks for it
	// is answered with a device_secret describing the browser session it
	// started, and a token exchange presenting that secret is answered as a
	// fresh authorization bound to the resource it names.
	DeviceSSO bool
	// ReusedBrowserSession models a sign-in that found a browser session
	// already there: ThunderID then issues no device secret, whatever was
	// asked for.
	ReusedBrowserSession bool
	// SilentRefusal is the error an authorization asking for prompt=none is
	// answered with, as a provider with no sign-on to reuse answers
	// login_required. Empty approves a silent authorization like any other.
	SilentRefusal string
	// RotateRefreshTokens issues a new refresh token on every refresh,
	// invalidating the one presented.
	RotateRefreshTokens bool
	// OmitRefreshScopeField leaves the scope member out of refresh responses,
	// modeling issuers that answer without stating the effective scopes.
	OmitRefreshScopeField bool
	// RefreshTokenExpiresIn states a refresh token's own lifetime, in seconds,
	// on the authorization-code grant's response and on a rotated refresh
	// token's response. Zero leaves the member out entirely, modeling the many
	// issuers that disclose no refresh-token lifetime at all — the expected
	// case R7 (#112) is written against, not the exceptional one.
	RefreshTokenExpiresIn int
	// RefreshTokenExpiresInAsString sends RefreshTokenExpiresIn as a JSON
	// string instead of a JSON number, modeling the non-standard issuers that
	// spell this extension member as text — the shape that used to fail the
	// whole token exchange before internal/auth/narrowing.go's tokenResponse
	// learned to read it leniently. Ignored when RefreshTokenExpiresIn is
	// zero.
	RefreshTokenExpiresInAsString bool
	// AllowAnyLoopbackPort accepts a callback on any 127.0.0.1 port instead of
	// only the four registered ones, so a test can bind an ephemeral port and
	// run in parallel with anything else on the machine.
	AllowAnyLoopbackPort bool
	// OmitS256 leaves code_challenge_methods_supported out of the discovery
	// document, modeling a deployment that does not advertise PKCE.
	OmitS256 bool
	// OmitNonce leaves the nonce out of identity tokens, modeling an issuer
	// that does not echo the value the request bound the login to.
	OmitNonce bool
	// OmitRefreshToken answers the authorization code grant without a refresh
	// token, modeling an application that was never granted offline access.
	OmitRefreshToken bool
	// NegativeSerialCertificate publishes an x5c certificate chain on the JWKS
	// key whose certificate carries a negative serial number: forbidden by RFC
	// 5280 section 4.1.2.2, emitted by WSO2 deployments for years, and rejected
	// outright by Go's x509 parser since 1.23.
	//
	// The signing key itself stays valid — n and e are untouched — so this
	// models the real failure exactly: a deployment whose keys can verify a
	// token perfectly well, behind a certificate that nothing needs to read.
	NegativeSerialCertificate bool

	// DeviceOutcome is how a device authorization ends once the pending and
	// slow-down answers below are exhausted: "approve" issues tokens, "deny"
	// answers access_denied, "expire" answers expired_token. The default is
	// "approve".
	DeviceOutcome string
	// DevicePendingPolls is how many polls answer authorization_pending before
	// DeviceOutcome is applied. The default is zero, so the first poll settles
	// the flow — a test that cares about the waiting states asks for them.
	DevicePendingPolls int
	// DeviceSlowDownPolls is how many polls answer slow_down. They are served
	// before the pending ones, so a test can ask for both and know which
	// arrives first.
	DeviceSlowDownPolls int
	// DeviceInterval is the polling interval the device authorization response
	// advertises, in seconds. Zero leaves the member out entirely, which is how
	// a test reaches the client's own default. Any other value is sent
	// verbatim, negative and absurd ones included: RFC 8628 constrains what a
	// deployment should say and nothing constrains what one can say, and a
	// client that carried such a value into its own arithmetic would fail in a
	// way no refusal describes.
	//
	// It is an int64 because the shell parses the member into one, so a test may
	// advertise a value beyond a 32-bit int on any platform. An int here would
	// instead stop the 32-bit builds compiling at the test that asks for one.
	DeviceInterval int64
	// DeviceExpiresIn is the lifetime the device authorization response
	// advertises, in seconds. The default is 600, which is the order of
	// magnitude real deployments publish.
	DeviceExpiresIn int
	// OmitDeviceEndpoint leaves device_authorization_endpoint and the device
	// grant out of the discovery document, modeling a deployment that does not
	// serve the grant at all. Thunder is such a deployment today.
	OmitDeviceEndpoint bool

	// OmitRevocationEndpoint leaves revocation_endpoint out of the discovery
	// document, modeling a deployment that publishes no way to retract a
	// refresh token. Whether any supported deployment is such a deployment was
	// unmeasured when logout was designed, which is exactly why the shell
	// discovers this rather than assuming it. See
	// docs/adr/0010-best-effort-revocation-on-session-end.md.
	OmitRevocationEndpoint bool
	// RefuseRevocation advertises the endpoint and then answers every
	// revocation request with invalid_request, modeling the deployment that
	// says it revokes and will not. RFC 7009 tells a server to answer 200 even
	// for a token it does not recognize, so a refusal here is a deployment
	// disagreeing with the request itself — a client the endpoint declines to
	// serve, most plausibly a public one.
	RefuseRevocation bool
	// OmitDeviceVerificationURIComplete leaves verification_uri_complete out of
	// the device authorization response, modeling the many deployments that
	// publish only the code and the plain URI. RFC 8628 makes the member
	// optional, so a client may not depend on it.
	OmitDeviceVerificationURIComplete bool
	// OmitDeviceIDToken answers the device grant without an identity token.
	//
	// Whether Asgardeo and Identity Server return one from this grant is not
	// measured, so both answers are modeled rather than assumed. See issue #42.
	OmitDeviceIDToken bool
	// DeviceWithoutUserAttributes answers the device grant with tokens that
	// name the subject alone: no email, name or organization unit, as
	// ThunderID's device grant does (thunder-id/thunderid#6991).
	DeviceWithoutUserAttributes bool
	// ScopesSupportedNotAList advertises scopes_supported as a single string
	// instead of a list, which a client must not read as "none offered".
	ScopesSupportedNotAList bool
	// OmitDeviceRefreshToken answers the device grant without a refresh token,
	// modeling an application that was never granted offline access. A session
	// is a refresh token, so this is the answer that produces a login with
	// nothing to store.
	OmitDeviceRefreshToken bool
	// DeviceIDTokenAudience overrides the audience minted into the device
	// grant's identity token. A value naming another application models the
	// commonest real cause of a token that will not verify: a context document
	// whose client identifier is not the one the deployment signed in.
	DeviceIDTokenAudience string
	// DeviceUnauthorizedClient answers every device authorization request with
	// unauthorized_client, as ThunderID does for a client whose registration
	// does not list the device grant.
	DeviceUnauthorizedClient bool

	// TrustedIssuer makes this issuer a target of the JWT bearer grant: it
	// accepts as an assertion any identity token that issuer minted, when the
	// token names BearerAlias as its audience. Nil leaves the grant
	// unsupported, as a deployment nobody configured trust on.
	TrustedIssuer *Issuer
	// BearerAlias is the audience an assertion must carry. It models the
	// token endpoint alias a deployment registers for a trusted issuer.
	BearerAlias string
	// BearerScopeMode decides what the JWT bearer grant issues: "" or "honor"
	// issues what was asked; "default" issues the single scope "default", as
	// a deployment does for a user it maps no role for; "partial" issues all
	// but the last scope asked for, as one does for a user whose role carries
	// some of them; "refuse" answers invalid_grant, as one that does not
	// accept the assertion.
	BearerScopeMode string
}

// OrganizationUnit is one ThunderID organization.
type OrganizationUnit struct {
	ID, Name, Handle string
}

// Issuer is one running fake issuer. Its URL doubles as the issuer identifier
// unless Options.IssuerIdentifier names another.
type Issuer struct {
	URL string

	discoveryRequests int

	opts   Options
	key    *rsa.PrivateKey
	keyID  string
	client *http.Client
	// certificate is the DER published in the key's x5c chain, empty unless a
	// test asked for one.
	certificate []byte

	mutex         sync.Mutex
	codes         map[string]codeGrant
	refreshTokens map[string]refreshRecord // refresh token -> what it may renew
	accessTokens  map[string]tokenRecord   // access token -> introspectable facts
	idTokens      map[string]string        // identity token -> its audience
	deviceGrants  map[string]*deviceGrant
	devicePolls   []time.Time
	// logouts records every end-session request, in order, so a test can see
	// what a logout told the deployment without a browser in the loop.
	logouts []url.Values
	// lastDeviceCode is the most recently minted device code, recorded because
	// map iteration order could not name "most recent" if a test ever started
	// two authorizations.
	lastDeviceCode string
	// deviceAuthorizations records every device authorization request's form,
	// in order.
	deviceAuthorizations []url.Values
	// refuseExchange makes the exchange grant answer unauthorized_client, as
	// an issuer does for a client the grant is not registered on.
	refuseExchange bool
	// onRevoke runs once, the first time the revocation endpoint is reached.
	onRevoke func()
	// deviceSecrets are the device secrets issued, each live until the
	// browser session it describes ends.
	deviceSecrets map[string]deviceSecretRecord
	// authorizations records every authorization request's query, in order,
	// and authorizationPaths the path each one arrived at.
	authorizations     []url.Values
	authorizationPaths []string
}

type codeGrant struct {
	challenge   string
	scopes      []string
	redirectURI string
	nonce       string
	clientID    string
	resource    string
	ou          *OrganizationUnit
}

// refreshRecord is what a refresh token may renew: the permissions it was
// granted, and the protected resource the authorization bound it to.
//
// The resource travels with the token because that is what the deployments
// requiring one do — the binding is established once, at authorization, and
// every renewal inherits it. A fixture that dropped it would let the shell's
// refresh look correct while a real deployment returned access bound elsewhere.
type refreshRecord struct {
	scopes   []string
	resource string
	ou       *OrganizationUnit
}

// deviceGrant is one device authorization awaiting approval.
type deviceGrant struct {
	userCode string
	scopes   []string
	clientID string
	// resource is the RFC 8707 indicator the request named, which ThunderID
	// binds the approval's tokens to.
	resource string
	// ou is the organization unit the approval lands in: the verification
	// page's sign-in picks it, so it is the chosen one, else the home one.
	ou *OrganizationUnit
	// pending and slowDown count down the answers still owed before the
	// outcome applies. They live on the grant rather than on the issuer so two
	// concurrent tests cannot consume each other's waiting states.
	pending  int
	slowDown int
	// redeemed marks a grant whose approval has already produced tokens. The
	// grant is kept rather than deleted so a later poll is answered the way a
	// deployment answers a spent code, and so LastDeviceCode can still name it.
	redeemed bool
}

type tokenRecord struct {
	scopes   []string
	audience string
	subject  string
}

// loopbackRedirect is the documented registration: the four fixed loopback
// callback ports, path /callback, host 127.0.0.1.
var loopbackRedirect = regexp.MustCompile(`^http://127\.0\.0\.1:(10425|10426|10427|10428)/callback$`)

// New starts the issuer on an httptest server and closes it on test cleanup.
func New(t *testing.T, opts Options) *Issuer {
	t.Helper()
	opts.RefreshScopeMode = scopeMode(t, "RefreshScopeMode", opts.RefreshScopeMode)
	opts.ClientScopeMode = scopeMode(t, "ClientScopeMode", opts.ClientScopeMode)
	opts.DeviceOutcome = deviceOutcome(t, opts.DeviceOutcome)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("fakeissuer: generate signing key: %v", err)
	}
	issuer := &Issuer{
		opts:          opts,
		key:           key,
		keyID:         randomToken("key"),
		codes:         map[string]codeGrant{},
		refreshTokens: map[string]refreshRecord{},
		deviceSecrets: map[string]deviceSecretRecord{},
		accessTokens:  map[string]tokenRecord{},
		idTokens:      map[string]string{},
		deviceGrants:  map[string]*deviceGrant{},
	}
	if opts.NegativeSerialCertificate {
		issuer.certificate = negativeSerialCertificate(t, key)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", issuer.handleDiscovery)
	mux.HandleFunc("GET /jwks", issuer.handleJWKS)
	mux.HandleFunc("GET /authorize", issuer.handleAuthorize)
	mux.HandleFunc("GET /ou/{ou}/authorize", issuer.handleAuthorize)
	mux.HandleFunc("POST /token", issuer.handleToken)
	mux.HandleFunc("POST /ou/{ou}/token", issuer.handleToken)
	mux.HandleFunc("POST /introspect", issuer.handleIntrospect)
	mux.HandleFunc("POST /revoke", issuer.handleRevoke)
	mux.HandleFunc("GET /logout", issuer.handleLogout)
	mux.HandleFunc("POST /device_authorize", issuer.handleDeviceAuthorize)
	var handler http.Handler = mux
	if opts.IssuerPath != "" {
		handler = http.StripPrefix(opts.IssuerPath, mux)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	issuer.URL = server.URL
	if opts.Host != "" {
		// Rewritten everywhere at once: the discovery document, the id_token
		// iss claim and the endpoints are all built from this field, and an
		// issuer identifier that disagreed with any of them would be refused
		// by the client rather than serving the test.
		issuer.URL = strings.Replace(server.URL, "127.0.0.1", opts.Host, 1)
	}
	issuer.URL += opts.IssuerPath
	issuer.client = server.Client()
	return issuer
}

// HTTPClient is a client that reaches this issuer. The issuer speaks plain
// HTTP on the loopback interface, so this is an ordinary client; it exists so a
// test never has to decide which client to hand the code under test.
func (i *Issuer) HTTPClient() *http.Client { return i.client }

// SeedSession mints a live refresh token directly, so broker tests need no
// browser step. The returned value goes into session.Session.RefreshToken.
func (i *Issuer) SeedSession(scopes []string) string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	seeded := randomToken("rt")
	i.refreshTokens[seeded] = refreshRecord{scopes: append([]string(nil), scopes...)}
	return seeded
}

// SeedSessionFor stores a session established against one protected resource,
// as a login carrying a resource indicator leaves behind.
//
// It is separate from SeedSession because the binding is the point: a test that
// seeds without one and then asserts the audience would be asserting the
// registration's audience, and would pass whether or not the renewal carried
// anything forward.
func (i *Issuer) SeedSessionFor(scopes []string, resource string) string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	seeded := randomToken("rt")
	i.refreshTokens[seeded] = refreshRecord{
		scopes:   append([]string(nil), scopes...),
		resource: resource,
	}
	return seeded
}

// Introspect answers whether the issuer minted this exact access token, with
// its scopes and audience. Backed by the issuer's /introspect endpoint.
func (i *Issuer) Introspect(t *testing.T, token string) (active bool, scopes, audience []string) {
	t.Helper()
	response, err := http.PostForm(i.URL+"/introspect", map[string][]string{"token": {token}})
	if err != nil {
		t.Fatalf("fakeissuer: introspect: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	var report struct {
		Active   bool     `json:"active"`
		Scope    string   `json:"scope"`
		Audience []string `json:"aud"`
	}
	if err := json.NewDecoder(response.Body).Decode(&report); err != nil {
		t.Fatalf("fakeissuer: introspect decode: %v", err)
	}
	return report.Active, splitScopes(report.Scope), report.Audience
}

// Identifier is the issuer this fake names in its discovery document and its
// tokens: Options.IssuerIdentifier when set, else its URL.
func (i *Issuer) Identifier() string {
	if i.opts.IssuerIdentifier != "" {
		return i.opts.IssuerIdentifier
	}
	return i.URL
}

func (i *Issuer) handleDiscovery(w http.ResponseWriter, _ *http.Request) {
	i.mutex.Lock()
	i.discoveryRequests++
	i.mutex.Unlock()
	document := map[string]any{
		"issuer":                                i.Identifier(),
		"authorization_endpoint":                i.URL + "/authorize",
		"token_endpoint":                        i.URL + "/token",
		"jwks_uri":                              i.URL + "/jwks",
		"introspection_endpoint":                i.URL + "/introspect",
		"revocation_endpoint":                   i.URL + "/revoke",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"code_challenge_methods_supported":      []string{"S256"},
		"grant_types_supported": []string{
			"authorization_code", "refresh_token", "client_credentials", deviceGrantType,
		},
		"device_authorization_endpoint": i.URL + "/device_authorize",
		"end_session_endpoint":          i.URL + "/logout",
	}
	if i.opts.OmitS256 {
		delete(document, "code_challenge_methods_supported")
	}
	if i.opts.DeviceSSO {
		document["scopes_supported"] = []string{"openid", "offline_access", "profile", "email", deviceSSOScope}
	}
	if i.opts.ScopesSupportedNotAList {
		document["scopes_supported"] = deviceSSOScope
	}
	if i.opts.OmitRevocationEndpoint {
		delete(document, "revocation_endpoint")
	}
	if i.opts.PlaintextEndpoint {
		document["jwks_uri"] = "http://keys.example.test/jwks"
	}
	if i.opts.OmitDeviceEndpoint {
		// Both go, because a deployment without the grant advertises neither.
		// Dropping only the endpoint would model something that does not exist
		// and would let a client pass by reading the wrong member.
		delete(document, "device_authorization_endpoint")
		document["grant_types_supported"] = []string{
			"authorization_code", "refresh_token", "client_credentials",
		}
	}
	writeJSON(w, http.StatusOK, document)
}

func (i *Issuer) handleJWKS(w http.ResponseWriter, _ *http.Request) {
	key := jose.JSONWebKey{
		Key: i.key.Public(), KeyID: i.keyID, Algorithm: string(jose.RS256), Use: "sig",
	}
	if len(i.certificate) == 0 {
		writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{key}})
		return
	}
	// The chain is attached after go-jose has rendered the key, because
	// go-jose cannot marshal a certificate it would refuse to parse — which is
	// the entire point of this fixture.
	rendered, err := key.MarshalJSON()
	if err != nil {
		http.Error(w, "fakeissuer: render key: "+err.Error(), http.StatusInternalServerError)
		return
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(rendered, &members); err != nil {
		http.Error(w, "fakeissuer: reread key: "+err.Error(), http.StatusInternalServerError)
		return
	}
	chain, err := json.Marshal([]string{base64.StdEncoding.EncodeToString(i.certificate)})
	if err != nil {
		http.Error(w, "fakeissuer: render chain: "+err.Error(), http.StatusInternalServerError)
		return
	}
	members["x5c"] = chain
	writeJSON(w, http.StatusOK, map[string]any{"keys": []any{members}})
}

// negativeSerialCertificate returns a self-signed certificate for key whose
// serial number is negative.
//
// It cannot be minted directly: crypto/x509.CreateCertificate refuses a
// negative serial ("serial number must be positive"), which is why the value
// is edited into the encoding afterwards. A serial whose leading value byte
// has its high bit set is encoded by Go with a 0x00 pad to keep it positive;
// removing that pad reinterprets the same four bytes as a negative
// two's-complement integer, which is precisely the encoding real deployments
// publish. Removing a byte shortens the two enclosing SEQUENCEs by one each.
func negativeSerialCertificate(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()
	const padded = "\x02\x05\x00\xc5\xb0\x7c\x97" // INTEGER, 5 bytes, positive
	const negative = "\x02\x04\xc5\xb0\x7c\x97"   // INTEGER, 4 bytes, negative
	template := &x509.Certificate{
		SerialNumber: big.NewInt(0xC5B07C97),
		Subject:      pkix.Name{CommonName: "fakeissuer negative serial"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("fakeissuer: create certificate: %v", err)
	}
	at := strings.Index(string(der), padded)
	if at < 0 {
		t.Fatal("fakeissuer: the serial number is not encoded where this fixture expects it")
	}
	edited := make([]byte, 0, len(der)-1)
	edited = append(edited, der[:at]...)
	edited = append(edited, negative...)
	edited = append(edited, der[at+len(padded):]...)
	// Both the Certificate and the TBSCertificate SEQUENCE use a long-form
	// two-byte length, and each now describes one byte less.
	for _, offset := range []int{2, 6} {
		if edited[offset-2] != 0x30 || edited[offset-1] != 0x82 {
			t.Fatalf("fakeissuer: unexpected DER header at offset %d", offset-2)
		}
		binary.BigEndian.PutUint16(edited[offset:], binary.BigEndian.Uint16(edited[offset:])-1)
	}
	if _, err := x509.ParseCertificate(edited); err == nil {
		t.Fatal("fakeissuer: the certificate this fixture exists to make unparseable parses")
	}
	return edited
}

// handleAuthorize auto-approves: the "user" always consents, so a test's whole
// login is one redirect-following request chain.
func (i *Issuer) handleAuthorize(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	i.mutex.Lock()
	i.authorizations = append(i.authorizations, query)
	i.authorizationPaths = append(i.authorizationPaths, r.URL.Path)
	i.mutex.Unlock()
	redirectURI := query.Get("redirect_uri")
	switch {
	case query.Get("client_id") == "":
		http.Error(w, "missing client_id", http.StatusBadRequest)
	case !i.acceptsRedirect(redirectURI):
		http.Error(w, "redirect_uri is not a registered loopback callback", http.StatusBadRequest)
	case query.Get("code_challenge") == "" || query.Get("code_challenge_method") != "S256":
		http.Error(w, "an S256 code challenge is required", http.StatusBadRequest)
	case i.opts.RequireResource && query.Get("resource") == "":
		// The refusal is redirected rather than served, because that is what a
		// deployment requiring a resource indicator does: the browser comes back
		// to the callback carrying an error, and the login reads it there.
		refusal := url.Values{
			"error":             {"invalid_target"},
			"error_description": {"No resource parameter supplied and no default resource server is configured"},
			"state":             {query.Get("state")},
		}
		http.Redirect(w, r, redirectURI+"?"+refusal.Encode(), http.StatusFound)
	case i.opts.RegisteredResource != "" && query.Get("resource") != i.opts.RegisteredResource:
		// A resource server the deployment never registered, refused the
		// same way and for the opposite reason.
		refusal := url.Values{
			"error":             {"invalid_target"},
			"error_description": {"The requested resource is not registered"},
			"state":             {query.Get("state")},
		}
		http.Redirect(w, r, redirectURI+"?"+refusal.Encode(), http.StatusFound)
	case i.opts.SilentRefusal != "" && query.Get("prompt") == "none":
		refusal := url.Values{"error": {i.opts.SilentRefusal}, "state": {query.Get("state")}}
		http.Redirect(w, r, redirectURI+"?"+refusal.Encode(), http.StatusFound)
	case r.PathValue("ou") != "" && i.organizationUnit(r.PathValue("ou")) == nil:
		refusal := url.Values{
			"error":             {"invalid_request"},
			"error_description": {"The user does not belong to the organization unit"},
			"state":             {query.Get("state")},
		}
		http.Redirect(w, r, redirectURI+"?"+refusal.Encode(), http.StatusFound)
	default:
		code := randomToken("code")
		ou := i.homeOrganizationUnit()
		switch {
		case r.PathValue("ou") != "":
			ou = i.organizationUnit(r.PathValue("ou"))
		case query.Get("prompt") == "login" && i.chosenOrganizationUnit() != "":
			ou = i.organizationUnit(i.chosenOrganizationUnit())
		}
		i.mutex.Lock()
		i.codes[code] = codeGrant{
			ou:          ou,
			challenge:   query.Get("code_challenge"),
			scopes:      i.withoutWithheld(splitScopes(query.Get("scope"))),
			redirectURI: redirectURI,
			nonce:       query.Get("nonce"),
			clientID:    query.Get("client_id"),
			resource:    query.Get("resource"),
		}
		i.mutex.Unlock()
		callback := url.Values{"code": {code}, "state": {query.Get("state")}}
		http.Redirect(w, r, redirectURI+"?"+callback.Encode(), http.StatusFound)
	}
}

// Authorizations is every authorization request's query, in the order they
// arrived.
func (i *Issuer) Authorizations() []url.Values {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return slices.Clone(i.authorizations)
}

// AuthorizationPaths is the path every authorization request arrived at, in
// the order they arrived.
func (i *Issuer) AuthorizationPaths() []string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return slices.Clone(i.authorizationPaths)
}

// acceptsRedirect reports whether the callback URL is one this issuer is
// registered for. The registration is the four documented loopback ports; a
// test that binds an ephemeral port opts into the wider check explicitly, so
// the strict rule is what every other test exercises.
func (i *Issuer) acceptsRedirect(raw string) bool {
	if loopbackRedirect.MatchString(raw) {
		return true
	}
	if !i.opts.AllowAnyLoopbackPort {
		return false
	}
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "http" &&
		parsed.Hostname() == "127.0.0.1" && parsed.Path == "/callback"
}

func (i *Issuer) handleToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		i.exchangeCode(w, r)
	case "refresh_token":
		i.refreshGrant(w, r)
	case "client_credentials":
		i.clientCredentialsGrant(w, r)
	case deviceGrantType:
		i.deviceGrant(w, r)
	case bearerGrantType:
		i.bearerGrant(w, r)
	case exchangeGrantType:
		i.exchangeGrant(w, r)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
	}
}

const exchangeGrantType = "urn:ietf:params:oauth:grant-type:token-exchange"

// OnRevoke runs fn the first time a client reaches the revocation endpoint,
// before the endpoint answers.
//
// It exists for the one race a command that revokes and then writes has to
// survive: another invocation changing the document while the network call is
// in flight. Running fn inside the request places the change exactly between
// the two, which no amount of scheduling from the test could do reliably. It
// runs once, so a command revoking several sessions sees one change.
func (i *Issuer) OnRevoke(fn func()) {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.onRevoke = fn
}

// RefuseExchange makes every later exchange answer unauthorized_client, the
// way an issuer answers a client the grant is not registered on.
func (i *Issuer) RefuseExchange() {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.refuseExchange = true
}

// exchangeGrant is RFC 8693 as ThunderID runs it, measured 2026-09-09.
//
// Three details are the fixture's whole reason to exist, because each is a
// way a real deployment answers 200 with something the shell must not hand a
// module. The resource indicator decides the audience, so a request that
// named none, or that named it under the wrong parameter, gets a token bound
// somewhere else. No refresh token comes back, so nothing here could be
// stored as a session even if the shell wanted to. And the subject token's
// resource server permissions do not cross: what comes back carries the
// OIDC scopes and nothing more, which is why an exchanged product is
// authorized by the claims it carries rather than by a scope set.
func (i *Issuer) exchangeGrant(w http.ResponseWriter, r *http.Request) {
	if i.opts.DeviceSSO && r.PostForm.Get("subject_token_type") == jwtTokenType {
		i.deviceSecretGrant(w, r)
		return
	}
	i.mutex.Lock()
	refusing, registered := i.refuseExchange, i.opts.ExchangeGrant
	subject, minted := i.accessTokens[r.PostForm.Get("subject_token")]
	i.mutex.Unlock()
	if !registered || refusing {
		oauthError(w, http.StatusBadRequest, "unauthorized_client")
		return
	}
	if presentedClientID(r) == "" {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	if !minted {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	_ = subject
	audience := r.PostForm.Get("resource")
	if i.opts.RegisteredResource != "" && audience != i.opts.RegisteredResource {
		oauthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	if i.opts.ExchangeAudience != "" {
		audience = i.opts.ExchangeAudience
	}
	// Only the OIDC scopes survive; the permissions the subject token held on
	// a resource server do not, exactly as measured.
	issued := []string{"openid"}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":      i.mintAccessTokenFor("user-1", issued, audience),
		"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		"token_type":        "Bearer",
		"expires_in":        300,
		"scope":             strings.Join(issued, " "),
	})
}

const bearerGrantType = "urn:ietf:params:oauth:grant-type:jwt-bearer"

// bearerGrant is RFC 7523 as a deployment configured to trust another issuer
// runs it: the assertion must be an identity token the trusted issuer minted
// for the registered alias, the client presents only its identifier, and what
// is issued is decided by BearerScopeMode.
func (i *Issuer) bearerGrant(w http.ResponseWriter, r *http.Request) {
	if i.opts.TrustedIssuer == nil {
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type")
		return
	}
	if presentedClientID(r) == "" {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	trusted := i.opts.TrustedIssuer
	trusted.mutex.Lock()
	audience, minted := trusted.idTokens[r.PostForm.Get("assertion")]
	trusted.mutex.Unlock()
	if !minted || audience != i.opts.BearerAlias || i.opts.BearerScopeMode == "refuse" {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	issued := splitScopes(r.PostForm.Get("scope"))
	switch {
	case i.opts.BearerScopeMode == "default":
		issued = []string{"default"}
	case i.opts.BearerScopeMode == "partial" && len(issued) > 1:
		issued = issued[:len(issued)-1]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  i.mintAccessTokenFor("user-1", issued, ""),
		"refresh_token": randomToken("rt"),
		"token_type":    "Bearer",
		"expires_in":    300,
		"scope":         strings.Join(issued, " "),
	})
}

func (i *Issuer) exchangeCode(w http.ResponseWriter, r *http.Request) {
	i.mutex.Lock()
	grant, found := i.codes[r.PostForm.Get("code")]
	delete(i.codes, r.PostForm.Get("code")) // a code is single-use, spent even on failure
	i.mutex.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	proof := base64.RawURLEncoding.EncodeToString(sum[:])
	if ou := r.PathValue("ou"); ou != "" && (grant.ou == nil || grant.ou.ID != ou) {
		found = false
	}
	if !found || grant.clientID != presentedClientID(r) ||
		grant.redirectURI != r.PostForm.Get("redirect_uri") ||
		subtle.ConstantTimeCompare([]byte(proof), []byte(grant.challenge)) != 1 {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	response := map[string]any{
		"access_token": i.mintAccessTokenIn(grant.ou, "user-1", grant.scopes, grant.resource),
		"token_type":   "Bearer",
		"expires_in":   300,
		"id_token":     i.mintIDTokenIn(grant.ou, grant.clientID, grant.nonce, grant.scopes),
		"scope":        strings.Join(grant.scopes, " "),
	}
	if !i.opts.OmitRefreshToken {
		refreshToken := randomToken("rt")
		i.mutex.Lock()
		i.refreshTokens[refreshToken] = refreshRecord{scopes: grant.scopes, resource: grant.resource, ou: grant.ou}
		i.mutex.Unlock()
		response["refresh_token"] = refreshToken
		if value, stated := i.refreshTokenExpiresInValue(); stated {
			response["refresh_token_expires_in"] = value
		}
	}
	if i.opts.DeviceSSO && !i.opts.ReusedBrowserSession && slices.Contains(grant.scopes, deviceSSOScope) {
		response["device_secret"] = i.mintDeviceSecret(grant.ou)
	}
	writeJSON(w, http.StatusOK, response)
}

const (
	deviceSSOScope = "device_sso"
	jwtTokenType   = "urn:ietf:params:oauth:token-type:jwt"
)

// deviceSecretRecord is one issued device secret: whether the sign-on it
// describes still stands, and the organization unit it was signed in to.
type deviceSecretRecord struct {
	live bool
	ou   *OrganizationUnit
}

func (i *Issuer) mintDeviceSecret(ou *OrganizationUnit) string {
	now := time.Now()
	secret := i.sign(map[string]any{
		"iss": i.Identifier(), "aud": i.Identifier(), "sub": "user-1", "sid": randomToken("sid"),
		"iat": now.Unix(), "exp": now.Add(24 * time.Hour).Unix(),
	})
	i.mutex.Lock()
	i.deviceSecrets[secret] = deviceSecretRecord{live: true, ou: ou}
	i.mutex.Unlock()
	return secret
}

// EndBrowserSession ends the browser session every device secret describes,
// as a sign-out or a session timeout at the provider does.
func (i *Issuer) EndBrowserSession() {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	for secret, record := range i.deviceSecrets {
		record.live = false
		i.deviceSecrets[secret] = record
	}
}

// deviceSecretGrant answers a token exchange presenting a device secret the
// way ThunderID does: a fresh authorization, with a refresh token of its own,
// bound to the one resource named and carrying the requested scopes the user
// holds, or interaction_required once the browser session has ended.
func (i *Issuer) deviceSecretGrant(w http.ResponseWriter, r *http.Request) {
	i.mutex.Lock()
	record, issued := i.deviceSecrets[r.PostForm.Get("subject_token")]
	i.mutex.Unlock()
	live := record.live
	switch {
	case presentedClientID(r) == "":
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	case !issued:
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	case !live:
		oauthError(w, http.StatusBadRequest, "interaction_required")
		return
	}
	resource := r.PostForm.Get("resource")
	scopes := i.withoutWithheld(splitScopes(r.PostForm.Get("scope")))
	ou := record.ou
	if ou == nil {
		ou = i.homeOrganizationUnit()
	}
	refreshToken := randomToken("rt")
	i.mutex.Lock()
	i.refreshTokens[refreshToken] = refreshRecord{scopes: scopes, resource: resource, ou: ou}
	i.mutex.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":      i.mintAccessTokenIn(ou, "user-1", scopes, resource),
		"refresh_token":     refreshToken,
		"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
		"token_type":        "Bearer",
		"expires_in":        300,
		"scope":             strings.Join(scopes, " "),
	})
}

// refreshTokenExpiresInValue reports the refresh_token_expires_in value this
// issuer states, and whether it states one at all, in whichever shape
// RefreshTokenExpiresInAsString asks for. It exists so the authorization-code
// exchange and a rotated refresh grant — the two call sites that may send
// this member — cannot disagree about the shape a single test configured.
func (i *Issuer) refreshTokenExpiresInValue() (any, bool) {
	if i.opts.RefreshTokenExpiresIn == 0 {
		return nil, false
	}
	if i.opts.RefreshTokenExpiresInAsString {
		return strconv.Itoa(i.opts.RefreshTokenExpiresIn), true
	}
	return i.opts.RefreshTokenExpiresIn, true
}

// presentedClientID reads the client identifier a token request identifies
// itself with. A public client states it in the body and a confidential one
// presents it as HTTP Basic credentials; a real issuer accepts both, so the
// fixture does too rather than pinning the code under test to one style.
func presentedClientID(r *http.Request) string {
	id, _ := presentedClientCredentials(r)
	return id
}

func (i *Issuer) refreshGrant(w http.ResponseWriter, r *http.Request) {
	presented := r.PostForm.Get("refresh_token")

	// Finding the presented token and retiring it happen in one critical
	// section. Split across two, a pair of concurrent refreshes presenting the
	// same token both pass the lookup and both rotate, so the issuer honors a
	// token it had already replaced. That matters more here than it would in a
	// product: the rotation assertions in test/acceptance/login_test.go and
	// source_browser_test.go treat this issuer as the oracle for "the previous
	// refresh token is dead", and an oracle that admits the replay would let a
	// real double-rotation defect through.
	//
	// The scope decision is inside the lock because a refusal must leave the
	// presented token alive — a deployment that rejects a request does not
	// retire the credential that made it — and that cannot be decided before
	// the lookup it depends on. It is map reads and a slice scan, so nothing
	// blocks on it.
	requested := splitScopes(r.PostForm.Get("scope"))

	i.mutex.Lock()
	record, found := i.refreshTokens[presented]
	original := record.scopes
	issued := original
	rejected := false
	if found && len(requested) > 0 {
		switch i.opts.RefreshScopeMode {
		case "honor":
			for _, scope := range requested {
				if !slices.Contains(original, scope) {
					rejected = true
				}
			}
			if !rejected {
				issued = requested
			}
		case "ignore":
			issued = original
		case "reject":
			rejected = true
		}
	}
	var rotated string
	if found && !rejected && i.opts.RotateRefreshTokens {
		rotated = randomToken("rt")
		delete(i.refreshTokens, presented)
		// The replacement inherits the resource as well as the permissions. A
		// rotation that dropped the binding would leave the session renewable
		// but bound to nothing, which no deployment does.
		i.refreshTokens[rotated] = record
	}
	i.mutex.Unlock()

	if !found {
		oauthError(w, http.StatusBadRequest, "invalid_grant")
		return
	}
	if rejected {
		oauthError(w, http.StatusBadRequest, "invalid_scope")
		return
	}
	// The renewal carries the binding the authorization established, which is
	// what makes a resource indicator unnecessary on this grant.
	response := map[string]any{
		"access_token": i.mintAccessTokenIn(record.ou, "user-1", issued, record.resource),
		"token_type":   "Bearer",
		"expires_in":   300,
	}
	if rotated != "" {
		response["refresh_token"] = rotated
		if value, stated := i.refreshTokenExpiresInValue(); stated {
			response["refresh_token_expires_in"] = value
		}
	}
	// A renewal under openid carries a fresh identity token, as OpenID Connect
	// Core section 12 permits, for the client that presented the refresh token.
	if slices.Contains(issued, "openid") {
		response["id_token"] = i.mintIDTokenIn(record.ou, presentedClientID(r), "", issued)
	}
	if !i.opts.OmitRefreshScopeField {
		response["scope"] = strings.Join(issued, " ")
	}
	writeJSON(w, http.StatusOK, response)
}

func (i *Issuer) clientCredentialsGrant(w http.ResponseWriter, r *http.Request) {
	clientID, clientSecret := presentedClientCredentials(r)
	if clientID == "" || clientSecret == "" ||
		(i.opts.ClientSecret != "" && clientSecret != i.opts.ClientSecret) {
		oauthError(w, http.StatusUnauthorized, "invalid_client")
		return
	}
	resource := r.PostForm.Get("resource")
	// There is no earlier authorization for this grant to inherit a binding
	// from, so a deployment that decides the audience per request has nothing to
	// go on and refuses outright.
	if i.opts.RequireResource && resource == "" {
		oauthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	if i.opts.RegisteredResource != "" && resource != i.opts.RegisteredResource {
		oauthError(w, http.StatusBadRequest, "invalid_target")
		return
	}
	requested := splitScopes(r.PostForm.Get("scope"))
	issued := requested
	switch i.opts.ClientScopeMode {
	case "honor":
		issued = requested
	case "ignore":
		// The deployment hands back the registered client's whole authority,
		// whatever the request narrowed itself to.
		issued = i.opts.ClientScopes
	case "reject":
		oauthError(w, http.StatusBadRequest, "invalid_scope")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token": i.mintAccessTokenFor("client-1", issued, resource),
		"token_type":   "Bearer",
		"expires_in":   300,
		"scope":        strings.Join(issued, " "),
	})
}

// deviceGrantType is RFC 8628's grant type identifier.
const deviceGrantType = "urn:ietf:params:oauth:grant-type:device_code"

// defaultDeviceExpiresIn is the device code lifetime this issuer advertises
// when a test states none, in seconds.
const defaultDeviceExpiresIn = 600

// handleDeviceAuthorize starts one device authorization.
//
// It mints both codes and records what the eventual approval will be worth.
// Nothing here waits: the waiting states a real deployment produces while a
// human walks to another device are modeled by the counters the token endpoint
// draws down, so a test states the shape of the wait rather than living
// through it.
func (i *Issuer) handleDeviceAuthorize(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if i.opts.OmitDeviceEndpoint {
		// A deployment that does not advertise the grant does not serve it
		// either. Answering here anyway would let a client that ignored
		// discovery pass a test it should fail.
		oauthError(w, http.StatusNotFound, "invalid_request")
		return
	}
	i.mutex.Lock()
	i.deviceAuthorizations = append(i.deviceAuthorizations, r.PostForm)
	i.mutex.Unlock()
	clientID := presentedClientID(r)
	if clientID == "" {
		oauthError(w, http.StatusBadRequest, "invalid_client")
		return
	}
	if i.opts.DeviceUnauthorizedClient {
		oauthError(w, http.StatusBadRequest, "unauthorized_client")
		return
	}
	chosen := i.chosenOrganizationUnit()
	ou := i.homeOrganizationUnit()
	if chosen != "" {
		ou = i.organizationUnit(chosen)
	}
	deviceCode := randomToken("dc")
	userCode := randomUserCode()
	i.mutex.Lock()
	i.deviceGrants[deviceCode] = &deviceGrant{
		userCode: userCode,
		scopes:   i.withoutWithheld(splitScopes(r.PostForm.Get("scope"))),
		clientID: clientID,
		resource: r.PostForm.Get("resource"),
		ou:       ou,
		pending:  i.opts.DevicePendingPolls,
		slowDown: i.opts.DeviceSlowDownPolls,
	}
	i.lastDeviceCode = deviceCode
	i.mutex.Unlock()

	expiresIn := i.opts.DeviceExpiresIn
	if expiresIn == 0 {
		expiresIn = defaultDeviceExpiresIn
	}
	response := map[string]any{
		"device_code":      deviceCode,
		"user_code":        userCode,
		"verification_uri": i.URL + "/device",
		"expires_in":       expiresIn,
	}
	if !i.opts.OmitDeviceVerificationURIComplete {
		response["verification_uri_complete"] = i.URL + "/device?user_code=" + userCode
	}
	// A zero interval is left out rather than sent as zero. RFC 8628 gives the
	// member a default precisely so a deployment may omit it, and a client that
	// reads a missing member as "poll as fast as you like" is a client this
	// fixture exists to catch. Every other value, negative ones included, is
	// sent exactly as the test asked for it.
	if i.opts.DeviceInterval != 0 {
		response["interval"] = i.opts.DeviceInterval
	}
	writeJSON(w, http.StatusOK, response)
}

// deviceGrant answers one poll of the token endpoint.
//
// Every poll is timestamped before anything else, including the ones that end
// the flow. That record is what lets a test assert the client honored the
// interval it was given and backed off when told to — a property observable
// only from the deployment's side, which is where this fixture stands.
func (i *Issuer) deviceGrant(w http.ResponseWriter, r *http.Request) {
	i.mutex.Lock()
	i.devicePolls = append(i.devicePolls, time.Now())
	grant, found := i.deviceGrants[r.PostForm.Get("device_code")]
	// A grant already redeemed is treated as one that was never here. A device
	// code is single-use, exactly as an authorization code is, and this fixture
	// is the oracle the device tests read "the session came from one approval"
	// off — one that answered a replay would let a real double-redemption
	// defect through.
	if found && grant.redeemed {
		found = false
	}
	var answer string
	if found {
		switch {
		case grant.slowDown > 0:
			grant.slowDown--
			answer = "slow_down"
		case grant.pending > 0:
			grant.pending--
			answer = "authorization_pending"
		case i.opts.DeviceOutcome == "deny":
			answer = "access_denied"
		case i.opts.DeviceOutcome == "expire":
			answer = "expired_token"
		}
	}
	// The grant is read, its counters drawn down, and its redemption recorded in
	// one critical section, so two concurrent polls can neither both consume the
	// last pending answer nor both be approved.
	var approved deviceGrant
	if found {
		approved = *grant
		if answer == "" {
			grant.redeemed = true
		}
	}
	i.mutex.Unlock()

	switch {
	case !found:
		// An unknown device code is a spent or forged one. RFC 8628 sends the
		// client to RFC 6749's invalid_grant for both.
		oauthError(w, http.StatusBadRequest, "invalid_grant")
	case answer != "":
		oauthError(w, http.StatusBadRequest, answer)
	default:
		i.issueDeviceTokens(w, approved)
	}
}

// issueDeviceTokens answers an approved device authorization.
//
// The token set matches what the authorization code grant produces, minus the
// nonce: RFC 8628 defines no nonce parameter, so an identity token here carries
// none and a client that demanded one would be demanding something the flow
// cannot supply.
func (i *Issuer) issueDeviceTokens(w http.ResponseWriter, grant deviceGrant) {
	scopes, clientID := grant.scopes, grant.clientID
	tokenOU := grant.ou
	if i.opts.DeviceWithoutUserAttributes {
		tokenOU = nil
	}
	response := map[string]any{
		"access_token": i.mintAccessTokenIn(tokenOU, "user-1", scopes, grant.resource),
		"token_type":   "Bearer",
		"expires_in":   300,
		"scope":        strings.Join(scopes, " "),
	}
	if !i.opts.OmitDeviceRefreshToken {
		refreshToken := randomToken("rt")
		i.mutex.Lock()
		i.refreshTokens[refreshToken] = refreshRecord{scopes: scopes, resource: grant.resource, ou: grant.ou}
		i.mutex.Unlock()
		response["refresh_token"] = refreshToken
	}
	if i.opts.DeviceSSO && !i.opts.ReusedBrowserSession && slices.Contains(scopes, deviceSSOScope) {
		response["device_secret"] = i.mintDeviceSecret(grant.ou)
	}
	if !i.opts.OmitDeviceIDToken {
		audience := clientID
		if i.opts.DeviceIDTokenAudience != "" {
			audience = i.opts.DeviceIDTokenAudience
		}
		response["id_token"] = i.mintIDTokenIn(grant.ou, audience, "", scopes)
		if i.opts.DeviceWithoutUserAttributes {
			now := time.Now()
			response["id_token"] = i.sign(map[string]any{"iss": i.Identifier(), "sub": "user-1", "aud": audience,
				"exp": now.Add(5 * time.Minute).Unix(), "iat": now.Unix()})
		}
	}
	writeJSON(w, http.StatusOK, response)
}

// ChooseOrganizationUnit makes later device authorizations land in the
// organization with the given id, as a person choosing it on the verification
// page does.
func (i *Issuer) ChooseOrganizationUnit(id string) {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	i.opts.ChosenOrganizationUnit = id
}

func (i *Issuer) chosenOrganizationUnit() string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return i.opts.ChosenOrganizationUnit
}

// DeviceAuthorizations is every device authorization request's form, in the
// order they arrived.
func (i *Issuer) DeviceAuthorizations() []url.Values {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return append([]url.Values(nil), i.deviceAuthorizations...)
}

// DiscoveryRequests is how many times the discovery document was read.
func (i *Issuer) DiscoveryRequests() int {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return i.discoveryRequests
}

// DevicePolls returns when each poll of the device grant arrived, in order.
// A test reads the gaps between them; the absolute times mean nothing.
func (i *Issuer) DevicePolls() []time.Time {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return append([]time.Time(nil), i.devicePolls...)
}

// LastDeviceCode is the device code this issuer most recently minted.
//
// It exists for the non-disclosure sweep: the device code is the one value in
// this flow that is exchangeable for a session, and a test cannot prove the
// shell kept it off the terminal without knowing what to look for.
func (i *Issuer) LastDeviceCode() string {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return i.lastDeviceCode
}

// userCodeAlphabet is RFC 8628 section 6.1's recommended character set: upper
// case, and free of the pairs a person mishears or mistypes — no 0/O, no 1/I.
const userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

// randomUserCode mints a code in the WDJB-MJHT shape the RFC uses as its
// example. The separator is part of the value, so a client that strips or
// reformats it fails against this fixture exactly as it would against a
// deployment that expects its own code back.
func randomUserCode() string {
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("fakeissuer: random user code: %v", err))
	}
	letters := make([]byte, 0, 9)
	for at, value := range raw {
		if at == 4 {
			letters = append(letters, '-')
		}
		letters = append(letters, userCodeAlphabet[int(value)%len(userCodeAlphabet)])
	}
	return string(letters)
}

// deviceOutcome validates a configured outcome, so a typo in a test's options
// fails the test rather than silently approving the login it meant to refuse.
func deviceOutcome(t *testing.T, configured string) string {
	t.Helper()
	switch configured {
	case "":
		return "approve"
	case "approve", "deny", "expire":
		return configured
	default:
		t.Fatalf("fakeissuer: DeviceOutcome = %q, want approve, deny, or expire", configured)
		return ""
	}
}

// presentedClientCredentials reads the client identifier and secret a
// confidential client identified itself with. RFC 6749 requires the values to
// be form-encoded before they are used as HTTP Basic credentials, so they are
// decoded here — a real authorization server has to, and a fixture that did not
// would quietly accept a client the deployment would reject.
func presentedClientCredentials(r *http.Request) (id, secret string) {
	id, secret, ok := r.BasicAuth()
	if !ok {
		return r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	}
	if decoded, err := url.QueryUnescape(id); err == nil {
		id = decoded
	}
	if decoded, err := url.QueryUnescape(secret); err == nil {
		secret = decoded
	}
	return id, secret
}

// scopeMode validates a configured scope mode, so a typo in a test's options
// fails the test rather than silently selecting the permissive default.
func scopeMode(t *testing.T, option, configured string) string {
	t.Helper()
	switch configured {
	case "":
		return "honor"
	case "honor", "ignore", "reject":
		return configured
	default:
		t.Fatalf("fakeissuer: %s = %q, want honor, ignore, or reject", option, configured)
		return ""
	}
}

// handleRevoke retracts a refresh token per RFC 7009.
//
// An unknown token is answered 200 with an empty body, which is the RFC's
// instruction rather than this fixture's leniency: a client must not be able to
// tell a token that was already dead from one it just killed, or revocation
// becomes an oracle for guessing tokens. The consequence for the shell is that
// a confirmed revocation confirms the deployment was told, not that anything
// was found to retract.
//
// No client authentication is required, because this fixture stands in for a
// deployment that lets its public client revoke. RefuseRevocation is how a test
// asks for the other kind.
func (i *Issuer) handleRevoke(w http.ResponseWriter, r *http.Request) {
	i.mutex.Lock()
	hook := i.onRevoke
	i.onRevoke = nil
	i.mutex.Unlock()
	if hook != nil {
		hook()
	}
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if i.opts.OmitRevocationEndpoint {
		// A deployment that advertises no endpoint serves none either.
		// Answering here anyway would let a client that never read discovery
		// pass a test it should fail.
		oauthError(w, http.StatusNotFound, "invalid_request")
		return
	}
	if i.opts.RefuseRevocation {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	if presentedClientID(r) == "" {
		// RFC 7009 leaves client authentication to the deployment, but a
		// request that names no client at all is malformed on any of them.
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	presented := r.PostForm.Get("token")
	if presented == "" {
		// RFC 7009 section 2.1 makes token a required parameter. Answering 200
		// to a request that carries none would let a client regression that
		// stopped sending the refresh token look like a successful revocation
		// in every test that asserts the outcome.
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	i.mutex.Lock()
	delete(i.refreshTokens, presented)
	i.mutex.Unlock()
	w.WriteHeader(http.StatusOK)
}

// RefreshTokenLive reports whether this issuer would still renew a session with
// the given refresh token.
//
// It exists because revocation is otherwise unobservable from the client side:
// the endpoint answers 200 whether or not it found anything, so a test that
// only read the response could not tell a revocation that worked from one that
// was politely ignored.
func (i *Issuer) RefreshTokenLive(token string) bool {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	_, found := i.refreshTokens[token]
	return found
}

// LiveRefreshTokens is how many refresh tokens this issuer would still renew.
func (i *Issuer) LiveRefreshTokens() int {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return len(i.refreshTokens)
}

// MintAccessToken mints a live access token directly, as a code exchange
// would, so a test can seed a session that already holds one. resource binds
// the audience as a resource indicator would; empty takes the registration's.
func (i *Issuer) MintAccessToken(scopes []string, resource string) string {
	return i.mintAccessTokenFor("user-1", scopes, resource)
}

// LogoutRequests reports every end-session request this issuer received, as
// the query each carried.
func (i *Issuer) LogoutRequests() []url.Values {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	return append([]url.Values(nil), i.logouts...)
}

// handleLogout is the OpenID Connect end-session endpoint as this fixture
// serves it: it records what it was told and answers with a page, since a
// deployment's sign-out page is what a browser would land on.
func (i *Issuer) handleLogout(w http.ResponseWriter, r *http.Request) {
	i.mutex.Lock()
	i.logouts = append(i.logouts, r.URL.Query())
	i.mutex.Unlock()
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("signed out"))
}

func (i *Issuer) handleIntrospect(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	i.mutex.Lock()
	record, found := i.accessTokens[r.PostForm.Get("token")]
	i.mutex.Unlock()
	if !found {
		writeJSON(w, http.StatusOK, map[string]any{"active": false})
		return
	}
	report := map[string]any{
		"active": true,
		"scope":  strings.Join(record.scopes, " "),
		"sub":    record.subject,
		"iss":    i.Identifier(),
	}
	if record.audience != "" {
		report["aud"] = []string{record.audience}
	}
	writeJSON(w, http.StatusOK, report)
}

// mintAccessToken signs a real RS256 access token and records it for
// introspection.
// mintAccessTokenFor mints access bound to one named resource, falling back to
// the registration's audience when the request named none. A deployment that
// takes a resource indicator binds the token to it and to nothing else, which
// is the whole reason the indicator is worth sending.
func (i *Issuer) mintAccessTokenFor(subject string, scopes []string, resource string) string {
	return i.mintAccessTokenIn(i.homeOrganizationUnit(), subject, scopes, resource)
}

// homeOrganizationUnit is the organization the browser session is in.
func (i *Issuer) homeOrganizationUnit() *OrganizationUnit {
	if len(i.opts.OrganizationUnits) == 0 {
		return nil
	}
	return &i.opts.OrganizationUnits[0]
}

// organizationUnit is the user's organization with the given id.
func (i *Issuer) organizationUnit(id string) *OrganizationUnit {
	for index := range i.opts.OrganizationUnits {
		if i.opts.OrganizationUnits[index].ID == id {
			return &i.opts.OrganizationUnits[index]
		}
	}
	return nil
}

func withOrganizationUnit(claims map[string]any, ou *OrganizationUnit) {
	if ou == nil {
		return
	}
	claims["ouId"], claims["ouName"], claims["ouHandle"] = ou.ID, ou.Name, ou.Handle
}

func (i *Issuer) mintAccessTokenIn(ou *OrganizationUnit, subject string, scopes []string, resource string) string {
	audience := i.opts.Audience
	if resource != "" {
		audience = resource
	}
	now := time.Now()
	claims := map[string]any{
		"iss":   i.Identifier(),
		"sub":   subject,
		"aud":   audience,
		"scope": strings.Join(scopes, " "),
		"exp":   now.Add(5 * time.Minute).Unix(),
		"iat":   now.Unix(),
	}
	if i.opts.OrganizationClaim != "" {
		claims["org_id"] = i.opts.OrganizationClaim
	}
	withOrganizationUnit(claims, ou)
	token := i.sign(claims)
	i.mutex.Lock()
	i.accessTokens[token] = tokenRecord{
		scopes:   append([]string(nil), scopes...),
		audience: audience,
		subject:  subject,
	}
	i.mutex.Unlock()
	return token
}

func (i *Issuer) mintIDTokenIn(ou *OrganizationUnit, clientID, nonce string, scopes []string) string {
	now := time.Now()
	issuer := i.Identifier()
	if i.opts.IDTokenIssuer != "" {
		issuer = i.opts.IDTokenIssuer
	}
	claims := map[string]any{
		"iss":   issuer,
		"sub":   "user-1",
		"aud":   clientID,
		"exp":   now.Add(5 * time.Minute).Unix(),
		"iat":   now.Unix(),
		"nonce": nonce,
	}
	// Under ScopeGatedClaims each claim is disclosed only under the scope
	// that governs it; otherwise the fixture keeps its historical behaviour.
	disclosesEmail := !i.opts.ScopeGatedClaims || slices.Contains(scopes, "email")
	disclosesProfile := !i.opts.ScopeGatedClaims || slices.Contains(scopes, "profile")
	if disclosesEmail {
		claims["email"] = "dev@example.test"
	}
	if disclosesProfile && i.opts.Name != "" {
		claims["name"] = i.opts.Name
	}
	if disclosesProfile && i.opts.GivenName != "" {
		claims["given_name"] = i.opts.GivenName
	}
	if disclosesProfile && i.opts.FamilyName != "" {
		claims["family_name"] = i.opts.FamilyName
	}
	if i.opts.OmitNonce {
		delete(claims, "nonce")
	}
	withOrganizationUnit(claims, ou)
	token := i.sign(claims)
	i.mutex.Lock()
	i.idTokens[token] = clientID
	i.mutex.Unlock()
	return token
}

func (i *Issuer) sign(claims map[string]any) string {
	payload, err := json.Marshal(claims)
	if err != nil {
		panic(fmt.Sprintf("fakeissuer: marshal claims: %v", err))
	}
	signer, err := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: i.key},
		(&jose.SignerOptions{}).WithHeader("kid", i.keyID).WithType("JWT"))
	if err != nil {
		panic(fmt.Sprintf("fakeissuer: build signer: %v", err))
	}
	signature, err := signer.Sign(payload)
	if err != nil {
		panic(fmt.Sprintf("fakeissuer: sign token: %v", err))
	}
	serialized, err := signature.CompactSerialize()
	if err != nil {
		panic(fmt.Sprintf("fakeissuer: serialize token: %v", err))
	}
	return serialized
}

func randomToken(prefix string) string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("fakeissuer: random token: %v", err))
	}
	return prefix + "-" + hex.EncodeToString(raw)
}

func (i *Issuer) withoutWithheld(scopes []string) []string {
	return slices.DeleteFunc(scopes, func(scope string) bool {
		return slices.Contains(i.opts.WithheldScopes, scope)
	})
}

func splitScopes(value string) []string {
	return strings.Fields(value)
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		panic(fmt.Sprintf("fakeissuer: encode response: %v", err))
	}
}

func oauthError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}
