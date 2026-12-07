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

package auth_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	keyring "github.com/zalando/go-keyring"

	"github.com/wso2/wso2-cli/internal/auth"
	"github.com/wso2/wso2-cli/internal/auth/fakeissuer"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/contexts"
)

const (
	// siblingNamespace sorts after "example" so the fixture's login product
	// (seeded by seedBrowserSession, under the bare session ref) stays the one
	// Identity.LoginAccess picks: it names the first direct product by
	// namespace, and a namespace that sorted earlier would make the sibling
	// itself the login instead of a second session beside it.
	siblingNamespace = "scim"
	siblingAudience  = "https://localhost:8090/mcp"
	siblingScope     = "system"
)

// thunderLikeDeployment is a resource-bound issuer with the login session
// seeded for the reference product and, optionally, a sibling session for
// a second resource.
func thunderLikeDeployment(t *testing.T, seedSibling bool) browserDeployment {
	t.Helper()
	deployment := seedBrowserSession(t, fakeissuer.Options{RequireResource: true})
	if seedSibling {
		seeded := deployment.issuer.SeedSessionFor([]string{siblingScope}, siblingAudience)
		store := session.Store{StateRoot: deployment.stateRoot}
		if err := store.Save(contexts.ProductSessionRef(sessionRef, siblingNamespace),
			session.Session{Issuer: deployment.issuer.URL, RefreshToken: seeded,
				Bound: true, Resource: siblingAudience}); err != nil {
			t.Fatal(err)
		}
	}
	return deployment
}

// siblingBroker is the broker the scim module would build on that deployment.
func siblingBroker(t *testing.T, deployment browserDeployment) *auth.Broker {
	t.Helper()
	broker := deployment.broker(t)
	broker.Selection.Identity.Auth.Provider = contexts.ProviderThunder
	broker.Selection.Identity.Products[siblingNamespace] = contexts.Product{
		Endpoint: deployment.issuer.URL, Audience: siblingAudience, Scopes: []string{siblingScope},
	}
	broker.Namespace = siblingNamespace
	broker.Capabilities.AuthAudiences = []string{siblingAudience}
	broker.Capabilities.AuthScopes = []string{siblingScope}
	return broker
}

func TestASiblingProductIsAnsweredFromItsOwnSession(t *testing.T) {
	deployment := thunderLikeDeployment(t, true)
	broker := siblingBroker(t, deployment)
	grant, err := broker.Acquire(auth.Request{Audience: siblingAudience, Scopes: []string{siblingScope}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	active, scopes, audiences := deployment.issuer.Introspect(t, grant.Token)
	if !active || len(scopes) != 1 || scopes[0] != siblingScope || audiences[0] != siblingAudience {
		t.Fatalf("token scopes %v audiences %v", scopes, audiences)
	}
	// The login session is untouched: it still holds the seeded refresh token.
	if deployment.storedSession(t).RefreshToken != deployment.seeded {
		t.Fatal("the sibling derivation rotated the login session")
	}
}

func TestAMissingSiblingSessionIsEstablishedOnFirstUse(t *testing.T) {
	deployment := thunderLikeDeployment(t, false)
	broker := siblingBroker(t, deployment)
	var asked contexts.ProductAccess
	broker.EstablishSession = func(access contexts.ProductAccess) error {
		asked = access
		seeded := deployment.issuer.SeedSessionFor(access.Scopes, access.Resource)
		return session.Store{StateRoot: deployment.stateRoot}.Save(access.SessionRef,
			session.Session{Issuer: access.Issuer, RefreshToken: seeded, Strategy: access.Strategy,
				Bound: true, Resource: access.Resource})
	}
	if _, err := broker.Acquire(auth.Request{Audience: siblingAudience, Scopes: []string{siblingScope}}); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if asked.Namespace != siblingNamespace || asked.Strategy != contexts.StrategySibling ||
		asked.Resource != siblingAudience || asked.SessionRef != contexts.ProductSessionRef(sessionRef, siblingNamespace) {
		t.Fatalf("the hook was asked for %+v", asked)
	}
}

func TestAMissingSiblingSessionWithNoWayToEstablishItIsRefused(t *testing.T) {
	deployment := thunderLikeDeployment(t, false)
	broker := siblingBroker(t, deployment)
	_, err := broker.Acquire(auth.Request{Audience: siblingAudience, Scopes: []string{siblingScope}})
	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.session_required" {
		t.Fatalf("got %v, want auth.session_required", err)
	}
	if !containsText(denial.Problem.Recovery, "choreo login --only scim") {
		t.Fatalf("recovery %q does not name the login to run", denial.Problem.Recovery)
	}
}

func TestAMissingLoginSessionIsNeverEstablishedByTheBroker(t *testing.T) {
	// The bare login session is choreo login's to establish; the broker only
	// fills in a product's own session beside an existing login.
	keyring.MockInit()
	deployment := thunderLikeDeployment(t, false)
	if _, err := (session.Store{StateRoot: deployment.stateRoot}).Delete(sessionRef); err != nil {
		t.Fatal(err)
	}
	broker := deployment.broker(t)
	broker.EstablishSession = func(contexts.ProductAccess) error {
		t.Fatal("the broker tried to establish the login session")
		return nil
	}
	_, err := broker.Acquire(auth.Request{Audience: audience, Scopes: []string{readScope}})
	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.login_required" {
		t.Fatalf("got %v, want auth.login_required", err)
	}
}

func TestAFederatedProductIsRefreshedAtItsOwnIssuerAsItsOwnClient(t *testing.T) {
	deployment := seedBrowserSession(t, fakeissuer.Options{})
	const apimAudience = "apim-cli-client"
	product := fakeissuer.New(t, fakeissuer.Options{Audience: apimAudience})
	seeded := product.SeedSession([]string{"apim:api_view"})
	ref := contexts.ProductSessionRef(sessionRef, "apim")
	if err := (session.Store{StateRoot: deployment.stateRoot}).Save(ref,
		session.Session{Issuer: product.URL, RefreshToken: seeded, Strategy: contexts.StrategyFederated}); err != nil {
		t.Fatal(err)
	}
	broker := deployment.broker(t)
	broker.Selection.Identity.Products["apim"] = contexts.Product{
		Endpoint: product.URL, Audience: apimAudience, Scopes: []string{"apim:api_view"},
		Grant: &contexts.Grant{Kind: contexts.GrantFederated, Issuer: product.URL, ClientID: apimAudience},
	}
	broker.Namespace = "apim"
	broker.Capabilities.AuthAudiences = []string{apimAudience}
	broker.Capabilities.AuthScopes = []string{"apim:api_view"}
	broker.HTTPClient = product.HTTPClient()
	grant, err := broker.Acquire(auth.Request{Audience: apimAudience, Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	active, scopes, audiences := product.Introspect(t, grant.Token)
	if !active || scopes[0] != "apim:api_view" || audiences[0] != apimAudience {
		t.Fatalf("token scopes %v audiences %v", scopes, audiences)
	}
	if issuedBy, _, _ := deployment.issuer.Introspect(t, grant.Token); issuedBy {
		t.Fatal("the login issuer minted the federated product's token")
	}
}

func containsText(text, want string) bool { return len(want) > 0 && strings.Contains(text, want) }

// TestALoginProductDriftIsRefused covers F1: a product whose namespace sorts
// before the identity's current login product silently becomes the login
// product itself, once it is recorded. Without a guard, the session stored
// for the old login product — established for a different client or a
// different scope set — would be presented as the new one's.
func TestALoginProductDriftIsRefused(t *testing.T) {
	deployment := seedBrowserSession(t, fakeissuer.Options{RefreshScopeMode: "honor"})
	// The stored session records what an ordinary login for "example" —
	// today's login product — would have left behind.
	store := session.Store{StateRoot: deployment.stateRoot}
	if err := store.Save(sessionRef, session.Session{
		Issuer: deployment.issuer.URL, RefreshToken: deployment.seeded,
		Strategy: contexts.StrategyDirect, ClientID: "wso2cli", Scopes: []string{readScope, writeScope},
	}); err != nil {
		t.Fatal(err)
	}
	broker := deployment.broker(t)
	// "apim" sorts before "example", so recording it as a second direct
	// product makes it the login product LoginAccess picks, and Access("apim")
	// would otherwise inherit the bare session ref the "example" login
	// established, with "example"'s scopes rather than apim's own.
	const apimAudience = "apim-status"
	const apimScope = "apim:view"
	broker.Selection.Identity.Products["apim"] = contexts.Product{
		Endpoint: "https://apim.example.test", Audience: apimAudience, Scopes: []string{apimScope},
	}
	broker.Namespace = "apim"
	broker.Capabilities.AuthAudiences = []string{apimAudience}
	broker.Capabilities.AuthScopes = []string{apimScope}

	_, err := broker.Acquire(auth.Request{Audience: apimAudience, Scopes: []string{apimScope}})
	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.login_required" {
		t.Fatalf("got %v, want auth.login_required", err)
	}
	if !containsText(denial.Problem.Recovery, "choreo login --only apim") {
		t.Fatalf("recovery %q does not name the login to run", denial.Problem.Recovery)
	}
	if stored, loadErr := store.Load(sessionRef); loadErr != nil || stored.RefreshToken != deployment.seeded {
		t.Fatalf("the drift refusal touched the stored session: %v %+v", loadErr, stored)
	}
}

// federatedDeployment seeds a login session and a federated apim product
// whose own issuer is product, storing under the product's ref whatever
// stored describes. It returns the broker the apim module would build.
func federatedDeployment(t *testing.T, product *fakeissuer.Issuer, stored session.Session) (browserDeployment, *auth.Broker) {
	t.Helper()
	deployment := seedBrowserSession(t, fakeissuer.Options{})
	const apimAudience = "apim-cli-client"
	stored.Issuer = product.URL
	stored.Strategy = contexts.StrategyFederated
	ref := contexts.ProductSessionRef(sessionRef, "apim")
	if err := (session.Store{StateRoot: deployment.stateRoot}).Save(ref, stored); err != nil {
		t.Fatal(err)
	}
	broker := deployment.broker(t)
	broker.Selection.Identity.Products["apim"] = contexts.Product{
		Endpoint: product.URL, Audience: apimAudience, Scopes: []string{"apim:api_view"},
		Grant: &contexts.Grant{Kind: contexts.GrantFederated, Issuer: product.URL, ClientID: apimAudience},
	}
	broker.Namespace = "apim"
	broker.Capabilities.AuthAudiences = []string{apimAudience}
	broker.Capabilities.AuthScopes = []string{"apim:api_view"}
	broker.HTTPClient = product.HTTPClient()
	return deployment, broker
}

// The code exchange at a federated issuer answers with an access token the
// product accepts; some issuers (API Manager, measured) then refuse to renew
// the management scope on a refresh. While that token is valid it is the
// answer, and a refresh the issuer would refuse is never attempted.
func TestAFederatedSessionServesItsStoredAccessTokenWhileValid(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RefreshScopeMode: "reject"})
	minted := product.MintAccessToken([]string{"openid", "offline_access", "apim:api_view"}, "")
	_, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
		AccessToken:  minted, ExpiresAt: time.Now().Add(time.Hour),
	})
	grant, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if grant.Token != minted {
		t.Fatal("the broker did not serve the stored access token")
	}
}

// An expired stored token is not served; the session is refreshed as before.
// The issuer rotates on refresh, so a rotated stored refresh token is the
// proof the refresh happened (a re-minted token can be byte-identical to the
// stale one within the same second, so the token itself proves nothing).
func TestAnExpiredFederatedAccessTokenIsRefreshed(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RotateRefreshTokens: true})
	seeded := product.SeedSession([]string{"apim:api_view"})
	deployment, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: seeded,
		AccessToken:  product.MintAccessToken([]string{"apim:api_view"}, ""), ExpiresAt: time.Now().Add(-time.Minute),
	})
	grant, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if active, _, _ := product.Introspect(t, grant.Token); !active {
		t.Fatal("the refreshed token was not minted by the product issuer")
	}
	stored, err := session.Store{StateRoot: deployment.stateRoot}.Load(contexts.ProductSessionRef(sessionRef, "apim"))
	if err != nil || stored.RefreshToken == seeded {
		t.Fatalf("the session was not refreshed (rotated): %v", err)
	}
}

// A stored token that does not carry the scopes asked for is not served
// either: the request is what the module is owed, whatever the exchange
// granted.
func TestAStoredAccessTokenWithOtherScopesIsNotServed(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client"})
	other := product.MintAccessToken([]string{"openid", "apim:api_create"}, "")
	_, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
		AccessToken:  other, ExpiresAt: time.Now().Add(time.Hour),
	})
	grant, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if grant.Token == other {
		t.Fatal("the broker served a token carrying other permissions")
	}
}

// When the issuer refuses to renew the session to what was asked, the shell
// authorizes the product again through the hook, outside the lock, and
// serves the access token that authorization stored.
func TestAFederatedSessionTheIssuerWillNotRenewIsAuthorizedAgain(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RefreshScopeMode: "reject"})
	deployment, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
	})
	calls := 0
	fresh := ""
	broker.EstablishSession = func(access contexts.ProductAccess) error {
		calls++
		fresh = product.MintAccessToken([]string{"openid", "offline_access", "apim:api_view"}, "")
		return session.Store{StateRoot: deployment.stateRoot}.Save(access.SessionRef, session.Session{
			Issuer: access.Issuer, RefreshToken: product.SeedSession([]string{"apim:api_view"}),
			AccessToken: fresh, ExpiresAt: time.Now().Add(time.Hour), Strategy: access.Strategy,
		})
	}
	grant, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if calls != 1 || grant.Token != fresh {
		t.Fatalf("hook called %d times, served the fresh token: %v", calls, grant.Token == fresh)
	}
}

// One re-authorization, never a loop: when the session it establishes still
// cannot serve the request, the narrowing refusal is reported as it always was.
func TestAReauthorizationThatStillCannotServeIsRefusedOnce(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RefreshScopeMode: "reject"})
	deployment, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
	})
	calls := 0
	broker.EstablishSession = func(access contexts.ProductAccess) error {
		calls++
		return session.Store{StateRoot: deployment.stateRoot}.Save(access.SessionRef, session.Session{
			Issuer: access.Issuer, RefreshToken: product.SeedSession([]string{"apim:api_view"}), Strategy: access.Strategy,
		})
	}
	_, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.narrowing_unavailable" {
		t.Fatalf("got %v, want auth.narrowing_unavailable", err)
	}
	if calls != 1 {
		t.Fatalf("hook called %d times, want exactly once", calls)
	}
	// The refusal says what an administrator has to do, not what the
	// protocol did: the user is not authorized for the product.
	if !containsText(denial.Problem.Message, "not authorized for the product") ||
		!containsText(denial.Problem.Recovery, "map this user's group to a role that carries apim:api_view") ||
		!containsText(denial.Problem.Recovery, "choreo login --only apim") {
		t.Fatalf("refusal reads: %s / %s", denial.Problem.Message, denial.Problem.Recovery)
	}
}

// TestARequestWithNoScopesMeansTheProductsRecordedScopes is what lets a module
// stop carrying a --scope flag on every command: the record consents to the
// scopes, and a request naming none asks for exactly those.
func TestARequestWithNoScopesMeansTheProductsRecordedScopes(t *testing.T) {
	deployment := thunderLikeDeployment(t, true)
	broker := siblingBroker(t, deployment)
	grant, err := broker.Acquire(auth.Request{Audience: siblingAudience})
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	active, scopes, audience := deployment.issuer.Introspect(t, grant.Token)
	if !active || !slices.Equal(scopes, []string{siblingScope}) || !slices.Equal(audience, []string{siblingAudience}) {
		t.Fatalf("token: active %v scopes %q audience %q", active, scopes, audience)
	}
}

// TestASessionThatCannotServeUnderNoInputSaysRenewalNeedsABrowser covers the
// state the shell used to misreport: a session is stored for the product, the
// issuer will not renew it to what the module asked for, and the invocation
// may not open a browser to authorize the product again. Saying the product
// "has no session under this identity yet" was false on its face — choreo whoami
// showed the session at the same moment — and its recovery, another login, is
// exactly what the invocation had just refused to do.
func TestASessionThatCannotServeUnderNoInputSaysRenewalNeedsABrowser(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RefreshScopeMode: "reject"})
	_, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
	})
	broker.EstablishSession = func(contexts.ProductAccess) error {
		return auth.BrowserUnavailable{Control: "--no-input"}
	}

	_, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})

	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.reauthorization_required" {
		t.Fatalf("got %v, want auth.reauthorization_required", err)
	}
	if containsText(denial.Problem.Message, "no session") {
		t.Fatalf("the refusal still says the product has no session: %s", denial.Problem.Message)
	}
	if !containsText(denial.Problem.Message, "has a session") ||
		!containsText(denial.Problem.Message, "apim:api_view") {
		t.Fatalf("the refusal does not say a session exists that cannot serve: %s", denial.Problem.Message)
	}
	// Both causes are named, because the shell cannot tell them apart from
	// here: another login may fix it, and if it does not, nothing the reader
	// runs will — an administrator has to.
	if !containsText(denial.Problem.Recovery, "choreo login --only apim") ||
		!containsText(denial.Problem.Recovery, product.URL) ||
		!containsText(denial.Problem.Recovery, "apim:api_view") {
		t.Fatalf("the recovery does not name the login, the issuer and the permissions: %s",
			denial.Problem.Recovery)
	}
	if !containsText(denial.Guidance, "--no-input") {
		t.Fatalf("the guidance does not name the control that refused: %s", denial.Guidance)
	}
}

// TestAProductWithNoSessionUnderNoInputStillSaysSessionRequired pins the other
// half of the distinction: nothing is stored, so the old message and its
// recovery are the true ones and stay exactly as they were.
func TestAProductWithNoSessionUnderNoInputStillSaysSessionRequired(t *testing.T) {
	deployment := thunderLikeDeployment(t, false)
	broker := siblingBroker(t, deployment)
	broker.EstablishSession = func(contexts.ProductAccess) error {
		return auth.BrowserUnavailable{Control: "CHOREO_NO_INPUT"}
	}

	_, err := broker.Acquire(auth.Request{Audience: siblingAudience, Scopes: []string{siblingScope}})

	var denial auth.Denial
	if !errors.As(err, &denial) || denial.Problem.Code != "auth.session_required" {
		t.Fatalf("got %v, want auth.session_required", err)
	}
	if !containsText(denial.Guidance, "choreo login --only scim") ||
		!containsText(denial.Guidance, "CHOREO_NO_INPUT") {
		t.Fatalf("the guidance does not name the login and the control: %s", denial.Guidance)
	}
}

// thunderBroker is the reference module's broker on a deployment that binds a
// session to one resource server and mints only the permissions the roles
// held on it carry: the login session, seeded with the given permissions.
func thunderBroker(t *testing.T, options fakeissuer.Options, scopes []string) (browserDeployment, *auth.Broker) {
	t.Helper()
	keyring.MockInit()
	options.RequireResource = true
	options.Audience = audience
	issuer := fakeissuer.New(t, options)
	root := t.TempDir()
	store := session.Store{StateRoot: root}
	seeded := issuer.SeedSessionFor(scopes, audience)
	if err := store.Save(sessionRef, session.Session{Issuer: issuer.URL, RefreshToken: seeded,
		Bound: true, Resource: audience}); err != nil {
		t.Fatal(err)
	}
	deployment := browserDeployment{issuer: issuer, stateRoot: root, seeded: seeded}
	broker := deployment.broker(t)
	broker.Selection.Identity.Auth.Provider = contexts.ProviderThunder
	return deployment, broker
}

// The refusal a resource-bound deployment produces names what a person can go
// and change: the permissions asked for, the resource server the session was
// minted for, the role that grants them, and that the session has to be
// established again once it is granted. Nothing about the token reaches it.
func TestAResourceBoundRefusalToNarrowNamesTheRoleAndTheReLogin(t *testing.T) {
	deployment, broker := thunderBroker(t, fakeissuer.Options{RefreshScopeMode: "reject"}, nil)

	refusal := denied(t, broker, declaredRequest())

	if refusal.Problem.Code != "auth.narrowing_unavailable" {
		t.Fatalf("code = %q, want auth.narrowing_unavailable", refusal.Problem.Code)
	}
	for _, want := range []string{
		"refused to narrow this session", "reference:status:read", `"reference-status"`,
	} {
		if !containsText(refusal.Problem.Message, want) {
			t.Errorf("message %q does not name %q", refusal.Problem.Message, want)
		}
	}
	for _, want := range []string{
		"choreo iam role create <role> --resource-server <name> --permission reference:status:read --assign-user <username>",
		"choreo iam role assign <role> --user <username>",
		"choreo logout --context reference-cloud",
		"choreo login --context reference-cloud",
	} {
		if !containsText(refusal.Problem.Recovery, want) {
			t.Errorf("recovery %q does not say %q", refusal.Problem.Recovery, want)
		}
	}
	if containsText(refusal.Problem.Message+refusal.Problem.Recovery, deployment.seeded) {
		t.Error("the refusal carries the refresh token")
	}
}

// Thunder answers a user who holds no role with a token stating no
// permissions rather than a refusal. The refusal that produces says so in
// the same terms, and that the token was minted for the resource server.
func TestAResourceBoundTokenWithNoPermissionsNamesWhatWasAskedFor(t *testing.T) {
	_, broker := thunderBroker(t, fakeissuer.Options{RefreshScopeMode: "ignore"}, nil)

	refusal := denied(t, broker, declaredRequest())

	if refusal.Problem.Code != "auth.narrowing_unavailable" {
		t.Fatalf("code = %q, want auth.narrowing_unavailable", refusal.Problem.Code)
	}
	for _, want := range []string{
		"did not state which permissions", `"reference-status"`,
		"carries none of the permissions the module asked for (reference:status:read)",
	} {
		if !containsText(refusal.Problem.Message, want) {
			t.Errorf("message %q does not say %q", refusal.Problem.Message, want)
		}
	}
	if !containsText(refusal.Problem.Recovery, "choreo logout --context reference-cloud") {
		t.Errorf("recovery %q does not say how to re-establish the session", refusal.Problem.Recovery)
	}
}

// A module that declares no permissions asks for none, and a token stating
// none is exactly that: it is granted, still bound to the resource server.
func TestAResourceBoundTokenWithNoPermissionsIsGrantedWhenNoneWereAskedFor(t *testing.T) {
	_, broker := thunderBroker(t, fakeissuer.Options{RefreshScopeMode: "ignore"}, nil)
	withProduct(broker, contexts.Product{Endpoint: "https://reference.example.test", Audience: audience})
	broker.Capabilities.AuthScopes = nil

	grant, err := broker.Acquire(auth.Request{Audience: audience})
	if err != nil {
		t.Fatalf("Acquire returned %v, want a grant", err)
	}
	if grant.Token == "" {
		t.Error("the grant carries no token")
	}
}

// A token carrying a subset is reported with both sides, as before, and with
// the resource-bound way back.
func TestAResourceBoundTokenWithASubsetNamesBothSides(t *testing.T) {
	_, broker := thunderBroker(t, fakeissuer.Options{RefreshScopeMode: "ignore"}, []string{readScope})
	withProduct(broker, contexts.Product{
		Endpoint: "https://reference.example.test", Audience: audience, Scopes: []string{readScope, writeScope},
	})
	broker.Capabilities.AuthScopes = []string{readScope, writeScope}

	refusal := denied(t, broker, auth.Request{Audience: audience, Scopes: []string{readScope, writeScope}})

	if !containsText(refusal.Problem.Message, "asked for the permissions reference:status:read, reference:status:write "+
		"and the deployment issued reference:status:read") || !containsText(refusal.Problem.Message, `"reference-status"`) {
		t.Errorf("message reads: %s", refusal.Problem.Message)
	}
	if !containsText(refusal.Problem.Recovery, "--permission reference:status:read --permission reference:status:write") {
		t.Errorf("recovery reads: %s", refusal.Problem.Recovery)
	}
}

// A product beside the login one is re-established with choreo login --only,
// and the second refusal after that says so in the resource-bound terms.
func TestAResourceBoundSiblingRefusalPointsAtLoginOnly(t *testing.T) {
	deployment, _ := thunderBroker(t, fakeissuer.Options{RefreshScopeMode: "reject"}, []string{readScope, writeScope})
	store := session.Store{StateRoot: deployment.stateRoot}
	ref := contexts.ProductSessionRef(sessionRef, siblingNamespace)
	seedSibling := func() error {
		return store.Save(ref, session.Session{
			Issuer: deployment.issuer.URL, RefreshToken: deployment.issuer.SeedSessionFor(nil, siblingAudience),
			Bound: true, Resource: siblingAudience,
		})
	}
	if err := seedSibling(); err != nil {
		t.Fatal(err)
	}
	broker := siblingBroker(t, deployment)
	broker.EstablishSession = func(contexts.ProductAccess) error { return seedSibling() }

	refusal := denied(t, broker, auth.Request{Audience: siblingAudience, Scopes: []string{siblingScope}})

	if refusal.Problem.Code != "auth.narrowing_unavailable" {
		t.Fatalf("code = %q, want auth.narrowing_unavailable", refusal.Problem.Code)
	}
	for _, want := range []string{
		`"https://localhost:8090/mcp"`, "--permission system --assign-user <username>",
		"choreo login --only scim --context " + broker.Selection.Context.Name,
	} {
		if !containsText(refusal.Problem.Recovery, want) {
			t.Errorf("recovery %q does not say %q", refusal.Problem.Recovery, want)
		}
	}
	if containsText(refusal.Problem.Recovery, "choreo logout") {
		t.Errorf("recovery %q tells a sibling product to log the whole context out", refusal.Problem.Recovery)
	}
}

// A login now asks for the profile and email scopes, so the access token it
// stores carries them beside the product's own. They say who signed in, not
// what the product may do, and must not make the stored token look like one
// minted for some other request: if they did, every command would fall
// through to a refresh, which an issuer that will not renew the management
// scope (API Manager, measured) refuses — sending the user back to the browser
// on every command, for a token that was valid all along.
func TestAStoredTokenCarryingTheIdentityScopesIsStillServed(t *testing.T) {
	product := fakeissuer.New(t, fakeissuer.Options{Audience: "apim-cli-client", RefreshScopeMode: "reject"})
	minted := product.MintAccessToken(
		[]string{"openid", "offline_access", "profile", "email", "apim:api_view"}, "")
	_, broker := federatedDeployment(t, product, session.Session{
		RefreshToken: product.SeedSession([]string{"apim:api_view"}),
		AccessToken:  minted, ExpiresAt: time.Now().Add(time.Hour),
	})
	grant, err := broker.Acquire(auth.Request{Audience: "apim-cli-client", Scopes: []string{"apim:api_view"}})
	if err != nil {
		t.Fatalf("a valid stored token carrying the identity scopes was not served: %v", err)
	}
	if grant.Token != minted {
		t.Fatal("the broker did not serve the stored access token")
	}
}
