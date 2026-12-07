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

package contexts

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/wso2/wso2-cli/internal/auth/issuertrust"
)

// The deployment kinds an identity may declare in its type member.
const (
	// TypeCloud marks an identity targeting a WSO2-operated cloud deployment.
	TypeCloud = "cloud"
	// TypeOnprem marks an identity targeting a self-hosted deployment.
	TypeOnprem = "onprem"
)

// The authentication kinds a schema version 2 document may declare.
const (
	// KindOAuthBrowser is an interactive browser Authorization Code + PKCE
	// login against the identity's issuer.
	KindOAuthBrowser = "oauth-browser"
	// KindOAuthDevice is an interactive device-code login for terminals
	// without a browser.
	KindOAuthDevice = "oauth-device"
	// KindClientCredentials is a non-interactive client-credentials grant
	// whose client secret is read from a named environment variable.
	KindClientCredentials = "client-credentials"
	// KindPAT is a personal access token held in the OS secure store.
	KindPAT = "pat"
)

// legalKinds are the authentication kinds a v2 document may declare. Which of
// them this release implements is broker policy; a legal-but-unimplemented
// kind stays readable and is refused when a command needs access.
var legalKinds = map[string]bool{
	KindOAuthBrowser: true, KindOAuthDevice: true,
	KindClientCredentials: true, KindPAT: true,
}

// How a product with a session of its own at the login issuer gets it.
const (
	// ProductSessionsExchange trades the login session's device secret for
	// each product's session, with no browser.
	ProductSessionsExchange = "exchange"
	// ProductSessionsBrowser authorizes each product in the browser, chained
	// in the login's one tab.
	ProductSessionsBrowser = "browser"
)

// The identity providers a document may name.
//
// Naming one is how a document says what it points at, which is what the person
// writing it knows. What that product requires of a token request is what this
// shell knows, and the list exists so the two do not have to be written twice.
// Omitting the member entirely is the open-world case: any conforming OpenID
// provider stays describable, and derives the way every deployment did before
// this member existed.
const (
	// ProviderAsgardeo is WSO2's identity cloud.
	ProviderAsgardeo = "asgardeo"
	// ProviderIdentityServer is a self-hosted WSO2 Identity Server.
	ProviderIdentityServer = "identity-server"
	// ProviderThunder is a ThunderID deployment.
	ProviderThunder = "thunder"
)

// The derivations a document may declare.
const (
	// DerivationScopedRefresh narrows the login session by asking the refresh
	// grant for the module's own permissions. It is what every deployment this
	// shell served before resource indicators existed, and the default.
	DerivationScopedRefresh = "scoped-refresh"
	// DerivationTokenResource binds each request to one protected resource with
	// an RFC 8707 resource indicator, and narrows permissions alongside it.
	DerivationTokenResource = "token-resource"
)

// providerDerivation is the derivation each named product requires.
//
// Asgardeo and Identity Server take no audience at authorization time, so one
// session serves every product and the scoped refresh answers for both. Thunder
// requires a resource indicator on the authorization request and accepts only
// one, so its sessions are bound to a single protected resource from the moment
// they are established.
var providerDerivation = map[string]string{
	ProviderAsgardeo:       DerivationScopedRefresh,
	ProviderIdentityServer: DerivationScopedRefresh,
	ProviderThunder:        DerivationTokenResource,
}

// legalDerivations are the derivations this shell implements.
var legalDerivations = map[string]bool{
	DerivationScopedRefresh: true, DerivationTokenResource: true,
}

// Providers are the identity providers a document may name, in a stable order.
//
// It is exported because the list has readers outside this package — the live
// runs describe a deployment before building a document from it, and a harness
// that accepted a name the shell then refused would report a configuration
// mistake as a failed deployment. One list, one place to add the next product.
func Providers() []string {
	return slices.Sorted(maps.Keys(providerDerivation))
}

// IdentityTypeForIssuer says which deployment kind an issuer URL points at:
// an issuer on a WSO2-operated cloud host is TypeCloud, and anything else is
// TypeOnprem, because a host WSO2 does not operate can only be self-hosted.
//
// The answer is mostly descriptive: the type member selects defaults and
// wording (docs/reference/context-file.md). Beyond how the login report
// phrases itself, the one branch on it is that a cloud context signing in
// with thunder sets aside a product descriptor's grant. The derivation exists
// so the document tells the truth about the deployment kind — a login against
// Asgardeo must not record WSO2's own cloud as an on-premises deployment.
//
// Two zones are WSO2-operated clouds: asgardeo.io, where Asgardeo issuers live
// on api.asgardeo.io, and cloud.wso2.com, where Choreo Cloud serves its identity
// provider per environment. Each whole zone is recognized so a regional,
// per-environment or future host is described the same way.
// A URL that does not parse yields TypeOnprem — the open-world default — but
// login refuses such a URL before this question is ever asked.
func IdentityTypeForIssuer(issuer string) string {
	parsed, err := url.Parse(issuer)
	if err != nil {
		return TypeOnprem
	}
	if host := parsed.Hostname(); asgardeoHost(host) || wso2CloudHost(host) {
		return TypeCloud
	}
	return TypeOnprem
}

// wso2CloudHost reports whether a host lies in the cloud.wso2.com zone, with
// one terminal DNS root dot trimmed as asgardeoHost does.
func wso2CloudHost(host string) bool {
	return inZone(host, "cloud.wso2.com")
}

// asgardeoHost reports whether a host lies in the asgardeo.io zone. It is the
// one place the zone is spelled, shared by the deployment-kind and tenant
// derivations so the two cannot disagree about what counts as Asgardeo.
//
// A fully-qualified spelling with the DNS root dot — api.asgardeo.io. — names
// the same host, so one terminal dot is trimmed before matching; without that,
// an issuer a user wrote in the fully-qualified form would be recorded as
// self-hosted (review on #161).
func asgardeoHost(host string) bool {
	return inZone(host, "asgardeo.io")
}

// inZone reports whether a host is zone itself or a name below it, compared
// case-insensitively with one terminal DNS root dot trimmed.
func inZone(host, zone string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == zone || strings.HasSuffix(host, "."+zone)
}

// asgardeoTenantPath matches the tenant-qualified path an Asgardeo issuer
// carries: /t/<tenant>, followed by the rest of the issuer's path.
var asgardeoTenantPath = regexp.MustCompile(`^/t/([^/]+)(?:/|$)`)

// TenantForIssuer says which Asgardeo tenant an issuer URL belongs to, and
// answers the empty string for every other issuer.
//
// Asgardeo qualifies its issuers by tenant in the URL path —
// https://api.asgardeo.io/t/<tenant>/oauth2/token — so on that host the path,
// not the host, says whose organization a login lands in. Every tenant shares
// the host, which is why anything derived from the host alone describes the
// vendor rather than the tenant. The tenant is read here, once, so the name a
// login derives and the organization it records come from the same parse.
//
// The derivation fails closed. An issuer off the Asgardeo zone keeps its path
// to itself — a self-hosted deployment may put anything there, including a
// /t/<something> that is not a tenant claim this shell can stand behind — and
// an Asgardeo issuer without the /t/<tenant> prefix names no tenant to derive.
// Both answer empty, and empty means everything behaves as it did before this
// function existed.
func TenantForIssuer(issuer string) string {
	parsed, err := url.Parse(issuer)
	if err != nil || !asgardeoHost(parsed.Hostname()) {
		return ""
	}
	match := asgardeoTenantPath.FindStringSubmatch(parsed.Path)
	if match == nil {
		return ""
	}
	return match[1]
}

// refPattern constrains a credential reference to one readable word, exactly
// as context names are constrained. A credential value pasted where a
// reference belongs — a JWT, anything with dots, equals signs, or upper-case
// runs — fails this pattern by construction and is rejected rather than stored.
//
// That is what makes the invariant checkable: a document holds a name for a
// credential and never a credential, so writing one grants the writer nothing.
// See docs/adr/0012-writing-a-context-or-identity-grants-nothing.md, which
// this pattern is the enforcement of.
var refPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

// Derivation is how access for one module is derived under this identity.
//
// It is decided in one place because everything downstream — the login that
// establishes a session, and the grant that narrows it — has to agree, and a
// disagreement between them is a token bound to the wrong thing rather than a
// failure anyone can read.
//
// The order is a default and an override, not two assertions that could
// contradict each other: a provider states what its product ordinarily
// requires, and an explicit derivation states what this deployment actually
// does. Saying both is legal, because a deployment that has not registered a
// resource server is a real state and the document has to be able to say so.
func (a AccountAuth) Derivation() string {
	if a.Narrowing != "" {
		return a.Narrowing
	}
	if derivation, named := providerDerivation[a.Provider]; named {
		return derivation
	}
	return DerivationScopedRefresh
}

// ProductSessionMethod is how a product with a session of its own at the
// login issuer gets it: the stated value, else the exchange.
func (a AccountAuth) ProductSessionMethod() string {
	if a.ProductSessions == "" {
		return ProductSessionsExchange
	}
	return a.ProductSessions
}

// Product is one product service reachable under an identity.
type Product struct {
	// Endpoint is the product service's base URL, written as url.
	Endpoint string `json:"url"`
	// Audience is the token audience the product's services accept.
	Audience string `json:"audience,omitempty"`
	// Scopes are the permissions the shell may request for this product. An
	// empty list is kept as stated, apart from an absent one, so a context
	// that asks for no scope on purpose says so.
	Scopes []string `json:"scopes,omitzero"`
	// Grant says how access for this product is obtained from the identity's
	// session when the product's issuer is not the identity's. Absent, the
	// session itself is narrowed to the product, as it always was.
	Grant *Grant `json:"grant,omitempty"`
	// ClientIDVariable and ClientSecretVariable name the environment
	// variables holding a credential of the product's own, for a
	// client-credentials identity whose machine client the product cannot
	// map to its roles. Names, never values. The client id variable may be
	// omitted for a product reached through a grant, whose public client
	// the secret then belongs to.
	ClientIDVariable     string `json:"clientIdVariable,omitempty"`
	ClientSecretVariable string `json:"clientSecretVariable,omitempty"`
	// Gateway is the product's gateway record, when it has one: a second
	// record beside this management one, reached at the identity's login
	// provider for the API's own resource server. Absent for a product
	// recorded without a gateway, which a document written before the field
	// existed always is.
	Gateway *Gateway `json:"gateway,omitempty"`
	// Console is where the product's web console is served, when a WSO2
	// Cloud login read it from the environment's console list. A location
	// for links, never called with a credential. Absent when unknown.
	Console string `json:"console,omitempty"`
}

// GatewayRecord names a product's gateway record, as a broker request and
// the session key spell it.
const GatewayRecord = "gateway"

// APIRecord names, in a broker request, access to one API the product serves,
// bound to the resource the request states. Nothing is stored under it: a
// context records no API, so the access is derived per command from the
// product's own record.
const APIRecord = "api"

// GatewayKey is the key a product's gateway record is reported and stored
// under: the namespace, a slash, and GatewayRecord. The slash is admitted by
// neither a namespace nor a credential reference, so the key can collide
// with neither.
func GatewayKey(namespace string) string { return namespace + "/" + GatewayRecord }

// SplitGatewayKey reports the namespace a gateway key names, and whether the
// key is one.
func SplitGatewayKey(key string) (string, bool) {
	namespace, found := strings.CutSuffix(key, "/"+GatewayRecord)
	return namespace, found && namespace != ""
}

// Gateway is a product's gateway record. Like the product it belongs to it
// names a location and what a token for it is bound to, and holds no
// credential.
type Gateway struct {
	// Endpoint is the gateway's base URL, written as url.
	Endpoint string `json:"url"`
	// Audience is the API's own resource identifier, the audience a gateway
	// session is bound to.
	Audience string `json:"audience,omitempty"`
	// Scopes are the API's own permissions, the scope set a gateway session
	// is authorized for.
	Scopes []string `json:"scopes,omitzero"`
}

// GrantJWTBearer presents an identity token from the session to the product's
// own token endpoint under RFC 7523's JWT bearer grant, as a public client.
const GrantJWTBearer = "jwt-bearer"

// GrantFederated obtains the product's session at the product's own issuer,
// as the public client the grant names, through the login provider's
// sign-on. The session is the product issuer's own refresh token.
const GrantFederated = "federated"

// GrantExchange exchanges the login session's own access token at the
// identity's issuer, under RFC 8693, for one bound to the product's
// audience. It names neither an issuer nor a client because it uses the
// identity's own: the product never authorizes anything itself.
const GrantExchange = "exchange"

// legalGrants are the grant kinds this shell implements.
var legalGrants = map[string]bool{GrantJWTBearer: true, GrantFederated: true, GrantExchange: true}

// Grant is one way of deriving a product's access from the session. It names
// where the assertion goes and what the assertion must carry; like everything
// else in a document it holds no credential, and the type has nowhere to put
// one.
type Grant struct {
	// Kind names the grant. Only GrantJWTBearer is read.
	Kind string `json:"kind"`
	// Issuer is the product's own OpenID issuer, whose token endpoint takes
	// the assertion. Omitted for an exchange grant, which runs at the
	// identity's own issuer and would otherwise write a member that is not
	// unset but meaningless.
	Issuer string `json:"issuer,omitempty"`
	// ClientID is the public client the shell presents at that issuer.
	// Omitted for an exchange grant, for the same reason as Issuer.
	ClientID string `json:"clientId,omitempty"`
	// Scopes are what the identity's issuer is asked for when the session is
	// refreshed for the assertion: the scopes that make the identity token
	// carry the claims the product maps. openid is always among them.
	Scopes []string `json:"scopes,omitempty"`
	// Resource is the RFC 8707 resource indicator the authorization for this
	// grant's session carries, when the issuer it runs at requires one. For a
	// jwt-bearer grant that issuer is the identity's; for a federated grant it
	// is the product's own. Optional.
	Resource string `json:"resource,omitempty"`
}

// AssertionScopes are the scopes the session is refreshed with to obtain the
// assertion: the grant's own, with openid added when absent, sorted and
// de-duplicated. An identity token is issued only under openid, so a grant
// that omits it would ask for an assertion the issuer never mints.
func (g Grant) AssertionScopes() []string {
	scopes := []string{"openid"}
	for _, scope := range g.Scopes {
		if !slices.Contains(scopes, scope) {
			scopes = append(scopes, scope)
		}
	}
	slices.Sort(scopes)
	return scopes
}

// Direct reports whether the account's own session answers for this product.
// A product with a grant is derived instead, at another issuer.
func (p Product) Direct() bool { return p.Grant == nil }

// Synthetic reports whether this view was built from a context the v1
// compatibility read manufactured. Such a context is readable but never
// written back.
func (i Account) Synthetic() bool { return i.synthetic }

// label names the record a refusal is about: the context the view was built
// from, or the schema version 3 account a migration is reading.
func (i Account) label() string {
	if i.noun != "" {
		return fmt.Sprintf("%s %q", i.noun, i.Name)
	}
	return fmt.Sprintf("context %q", i.Name)
}

func (i Account) validate() error {
	if !namePattern.MatchString(i.Name) {
		return malformed(fmt.Sprintf("declares an invalid name for the %s", i.label()))
	}
	if i.Type != TypeCloud && i.Type != TypeOnprem {
		return malformed(fmt.Sprintf("declares a type for the %s that is neither cloud nor onprem", i.label()))
	}
	if err := i.Auth.validate(i.label()); err != nil {
		return err
	}
	if err := i.validateDerivation(); err != nil {
		return err
	}
	// The namespaces are walked in sorted order so a document with more than
	// one unreadable product is refused for the same reason on every run.
	for _, namespace := range slices.Sorted(maps.Keys(i.Products)) {
		if !namePattern.MatchString(namespace) {
			return malformed(fmt.Sprintf("declares an invalid product namespace on the %s", i.label()))
		}
		if namespace == PlatformKey && i.Type == TypeCloud {
			return malformed(fmt.Sprintf("records a %q product on the %s; on a Choreo Cloud context that "+
				"name is the platform's, which the shell reaches by itself", PlatformKey, i.label()))
		}
		if err := i.Products[namespace].validate(i.label()); err != nil {
			return err
		}
		if i.Products[namespace].ClientSecretVariable != "" && i.Auth.Kind != KindClientCredentials {
			return malformed(fmt.Sprintf(
				"declares a product credential on the interactive %s; a product credential "+
					"belongs to a client-credentials context", i.label()))
		}
	}
	if i.LoginProduct != "" {
		pinned, recorded := i.Products[i.LoginProduct]
		if !recorded || !pinned.Direct() {
			return malformed(fmt.Sprintf(
				"pins the login of the %s to a product it does not reach directly", i.label()))
		}
	}
	return nil
}

// validateDerivation refuses a document whose derivation cannot be carried out
// as written.
//
// A resource-bound derivation names the protected resource it binds to, and
// takes that name from the product the module asks for. What follows is
// refused here rather than at the end of a browser sign-in: a product that
// names no audience leaves nothing to bind to. An identity naming no product
// at all is legal: its login names no resource, which a deployment with a
// default resource server accepts and any other refuses at sign-in. An
// identity may still record several direct
// products — each becomes its own resource-bound session, the login's or a
// sibling's, since the deployments this derivation serves accept only one
// resource indicator per authorization, not one product per identity.
func (i Account) validateDerivation() error {
	if i.Auth.Derivation() != DerivationTokenResource {
		return nil
	}
	for _, namespace := range slices.Sorted(maps.Keys(i.Products)) {
		if !i.Products[namespace].Direct() {
			continue
		}
		audience := i.Products[namespace].Audience
		if audience == "" {
			return malformed(fmt.Sprintf(
				"declares the %q product on the %s without the audience its deployment "+
					"binds access to", namespace, i.label()))
		}
		// The audience travels as an RFC 8707 resource indicator, which section
		// 2 of that specification requires to be an absolute URI carrying no
		// fragment. A bare identifier is the shape the other two products use
		// and is accepted by neither the specification nor a deployment reading
		// it, so it is refused here rather than at the end of a browser sign-in
		// that ends in invalid_target.
		//
		// The rule is the specification's and stops there. Requiring a
		// particular scheme, or a host, would refuse identifiers RFC 8707
		// permits — a URN names a resource server perfectly well — and this
		// shell never dereferences the value, so it has no reason to hold an
		// opinion the specification does not.
		if !absoluteURI(audience) {
			return malformed(fmt.Sprintf(
				"declares the %q product on the %s with an audience that is not an "+
					"absolute URI, which is what its deployment binds access by", namespace, i.label()))
		}
	}
	// A gateway record is always reached at the login provider, so its
	// audience is bound the way a direct product's is, grant or no grant.
	for _, namespace := range slices.Sorted(maps.Keys(i.Products)) {
		gateway := i.Products[namespace].Gateway
		if gateway == nil {
			continue
		}
		if gateway.Audience == "" {
			return malformed(fmt.Sprintf(
				"declares the %q product's gateway on the %s without the audience its "+
					"deployment binds access to", namespace, i.label()))
		}
		if !absoluteURI(gateway.Audience) {
			return malformed(fmt.Sprintf(
				"declares the %q product's gateway on the %s with an audience that is not an "+
					"absolute URI, which is what its deployment binds access by", namespace, i.label()))
		}
	}
	return nil
}

// absoluteURI reports whether value is an absolute URI carrying no fragment,
// which is what RFC 8707 section 2 requires of a resource indicator.
func absoluteURI(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && parsed.Scheme != "" && parsed.Fragment == ""
}

func (a AccountAuth) validate(identity string) error {
	if a.Provider != "" {
		if _, known := providerDerivation[a.Provider]; !known {
			return malformed(fmt.Sprintf(
				"declares an identity provider for the %s that this shell does not read", identity))
		}
	}
	if a.Narrowing != "" && !legalDerivations[a.Narrowing] {
		return malformed(fmt.Sprintf(
			"declares a derivation for the %s that this shell does not implement", identity))
	}
	if a.ProductSessions != "" && a.ProductSessions != ProductSessionsExchange &&
		a.ProductSessions != ProductSessionsBrowser {
		return malformed(fmt.Sprintf("declares product sessions for the %s that this shell does not "+
			"implement; use %q or %q", identity, ProductSessionsExchange, ProductSessionsBrowser))
	}
	if !legalKinds[a.Kind] {
		return malformed(fmt.Sprintf("declares an authentication kind for the %s that this shell does not read", identity))
	}
	if a.ProductSessions != "" && a.Kind != KindOAuthBrowser && a.Kind != KindOAuthDevice {
		return malformed(fmt.Sprintf("declares product sessions on the %s, whose kind holds no session", identity))
	}
	switch a.Kind {
	case KindOAuthBrowser, KindOAuthDevice:
		if a.Issuer == "" || a.ClientID == "" {
			return malformed(fmt.Sprintf("declares the interactive %s without an issuer and client identifier", identity))
		}
		if a.CredentialRef == "" || !refPattern.MatchString(a.CredentialRef) {
			// The rejected value is not echoed: what was pasted where a
			// reference belongs may be a credential.
			return contextProblem("contexts.document_malformed",
				fmt.Sprintf("the %s does not name a secure-store reference as its credential source", identity),
				"Name the secure-store entry, not a credential value. A reference is one lower-case word.")
		}
		if a.ClientSecretVariable != "" {
			return malformed(fmt.Sprintf("declares a client secret source on the interactive %s", identity))
		}
	case KindClientCredentials:
		if a.Issuer == "" || a.ClientID == "" {
			return malformed(fmt.Sprintf("declares the %s without an issuer and client identifier", identity))
		}
		if a.ClientSecretVariable == "" || !variablePattern.MatchString(a.ClientSecretVariable) {
			return contextProblem("contexts.document_malformed",
				fmt.Sprintf("the %s does not name an environment variable as its client secret source", identity),
				"Name the environment variable holding the client secret, not the secret itself.")
		}
		if a.CredentialRef != "" {
			return malformed(fmt.Sprintf("declares a secure-store reference on the non-interactive %s", identity))
		}
	case KindPAT:
		if a.CredentialRef == "" || !refPattern.MatchString(a.CredentialRef) {
			return contextProblem("contexts.document_malformed",
				fmt.Sprintf("the %s does not name a secure-store reference as its credential source", identity),
				"Name the secure-store entry, not a credential value. A reference is one lower-case word.")
		}
		// A personal access token has no client secret. Accepting the member
		// anyway would leave the one field this shell pattern-checks for a
		// pasted value unchecked on the kind whose users are most likely to be
		// holding a raw token, so it is refused rather than ignored.
		if a.ClientSecretVariable != "" {
			return malformed(fmt.Sprintf("declares a client secret source on the token %s", identity))
		}
	}
	// The issuer URL, like an endpoint, may not embed user information.
	if a.Issuer != "" {
		parsed, err := url.Parse(a.Issuer)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return malformed(fmt.Sprintf("declares an issuer for the %s that this shell cannot read", identity))
		}
		if parsed.User != nil {
			return malformed(fmt.Sprintf("declares an issuer for the %s that embeds credentials in its URL", identity))
		}
		if !issuertrust.Secure(parsed) {
			return plaintextIssuer(fmt.Sprintf("the issuer for the %s", identity))
		}
	}
	return a.validateIssuerID(identity)
}

// validateIssuerID refuses an issuer identifier the shell would not hold a
// provider to. It is declared only for a provider that names something other
// than its URL (ADR 0020), so one that is the issuer itself is a mistake
// rather than a no-op, and one that is an http or https URL keeps the issuer's
// transport rule. The identifier is never echoed, like every configured issuer.
//
// An empty issuerId member decodes the same as none; refuseIssuerIDMembers
// refuses that one, for both readers, before it reaches here.
func (a AccountAuth) validateIssuerID(identity string) error {
	if a.IssuerID == "" {
		return nil
	}
	if a.Kind != KindOAuthBrowser && a.Kind != KindOAuthDevice && a.Kind != KindClientCredentials {
		return issuerIDProblem(fmt.Sprintf("the %s declares an issuer identifier, and its kind logs in "+
			"through no issuer", identity), "Remove login.issuerId.")
	}
	if strings.ContainsFunc(a.IssuerID, unicode.IsSpace) {
		return issuerIDProblem(fmt.Sprintf("the issuer identifier for the %s contains whitespace", identity),
			"Set login.issuerId to the issuer exactly as the provider's OpenID configuration names it.")
	}
	// Compared as the issuer is written: choreo context create trims a trailing
	// slash from it, and go-oidc reads the configuration from the same URL with
	// or without one.
	if strings.TrimRight(a.IssuerID, "/") == strings.TrimRight(a.Issuer, "/") {
		return issuerIDProblem(fmt.Sprintf("the issuer identifier for the %s is its issuer", identity),
			"Remove login.issuerId. It is only for a provider that names an issuer other than the URL "+
				"its configuration is read from.")
	}
	// Only an http or https identifier is a URL a credential could be sent to;
	// a URN or any other scheme is an identifier and nothing more.
	parsed, err := url.Parse(a.IssuerID)
	if err != nil || (!strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https")) {
		return nil
	}
	if parsed.User != nil {
		return issuerIDProblem(fmt.Sprintf("the issuer identifier for the %s embeds credentials in its URL",
			identity), "Remove the user information from login.issuerId.")
	}
	if !issuertrust.Secure(parsed) {
		return plaintextURL(fmt.Sprintf("the issuer identifier for the %s", identity), "issuerId",
			"an identifier that is a URL keeps the issuer's rule")
	}
	return nil
}

// issuerIDProblem is a refusal of a login's issuer identifier.
func issuerIDProblem(message, recovery string) error {
	return contextProblem("contexts.document_malformed", message, recovery)
}

// plaintextIssuer refuses an issuer the shell would send credentials to in the
// clear. The issuer is not echoed, for the same reason no rejected URL is.
func plaintextIssuer(subject string) error {
	return plaintextURL(subject, "issuer", "the shell sends credentials to the issuer")
}

// plaintextEndpoint refuses a product or gateway url a module would send the
// shell's access token to in the clear. Like every rejected URL, it is not
// echoed.
func plaintextEndpoint(subject string) error {
	return plaintextURL(subject, "url", "the access token for it is sent there")
}

// plaintextURL is the one refusal for a URL issuertrust.Secure rejects: what
// is not served over HTTPS, what to write instead, and why loopback is the
// only exception.
func plaintextURL(subject, member, reason string) error {
	return contextProblem("contexts.document_malformed",
		subject+" is not served over HTTPS",
		"Use an https:// "+member+". Plain http is accepted only on a loopback host (localhost, "+
			"127.0.0.1, ::1), because "+reason+".")
}

func (p Product) validate(identity string) error {
	// The same endpoint rules the v1 context enforced, including the
	// credentials-in-URL rejection. The endpoint is never echoed: a rejected
	// one is the most likely place for a credential to have been typed by
	// mistake.
	if p.Endpoint == "" {
		return malformed(fmt.Sprintf("declares a product without a url on the %s", identity))
	}
	parsed, err := url.Parse(p.Endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return malformed(fmt.Sprintf("declares a product url on the %s that this shell cannot read", identity))
	}
	if parsed.User != nil {
		return contextProblem("contexts.document_malformed",
			fmt.Sprintf("a product url on the %s embeds credentials in its URL", identity),
			"Remove the user information from the url. A context names a credential source; "+
				"it never carries a credential.")
	}
	if !issuertrust.Secure(parsed) {
		return plaintextEndpoint(fmt.Sprintf("a product url on the %s", identity))
	}
	// A product credential is a secret variable and the client it belongs
	// to: the client id from its own variable, or, for a product reached
	// through a grant, the grant's public client. A client id variable
	// without a secret names half of nothing.
	if p.ClientIDVariable != "" && p.ClientSecretVariable == "" {
		return malformed(fmt.Sprintf(
			"declares a product credential on the %s with a client id variable and no secret", identity))
	}
	if p.ClientSecretVariable != "" && p.ClientIDVariable == "" && p.Grant == nil {
		return malformed(fmt.Sprintf(
			"declares a product credential on the %s with no client id for it: name one with "+
				"clientIdVariable, or reach the product through a grant naming its client", identity))
	}
	if p.ClientSecretVariable != "" {
		if !variablePattern.MatchString(p.ClientSecretVariable) ||
			(p.ClientIDVariable != "" && !variablePattern.MatchString(p.ClientIDVariable)) {
			return contextProblem("contexts.document_malformed",
				fmt.Sprintf("a product on the %s does not name environment variables as its credential source", identity),
				"Name the environment variables holding the product's client id and secret, not the values.")
		}
	}
	if p.Gateway != nil {
		if err := p.Gateway.validate(identity); err != nil {
			return err
		}
	}
	if p.Console != "" {
		if err := validateConsole(p.Console, identity); err != nil {
			return err
		}
	}
	if p.Grant != nil {
		// A derived token is proved bound to the product's audience, exactly as
		// a narrowed one is. Without an audience there is nothing to prove it
		// against, and the refusal belongs here rather than at the first
		// command that needs the product.
		if p.Audience == "" {
			return malformed(fmt.Sprintf(
				"declares a product with a grant on the %s without the audience the "+
					"derived access is proved against", identity))
		}
		if p.Grant.Kind == GrantExchange && !absoluteURI(p.Audience) {
			// An exchange sends the audience as an RFC 8707 resource
			// indicator, which must be an absolute URI. A deployment answers a
			// bare name with invalid_target, which reads as a resource server
			// nobody registered and sends the reader to create one that is
			// already there. The true cause is stated once, here.
			return malformed(fmt.Sprintf(
				"declares an exchange product on the %s whose audience is not an absolute "+
					"URI, and an exchange asks for it as a resource indicator", identity))
		}
		return p.Grant.validate(identity)
	}
	return nil
}

// validate refuses a gateway record this shell could not reach as written.
// The endpoint follows the product endpoint's rules and, like it, is never
// echoed.
func (g Gateway) validate(identity string) error {
	if g.Endpoint == "" {
		return malformed(fmt.Sprintf("declares a product gateway without a url on the %s", identity))
	}
	parsed, err := url.Parse(g.Endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return malformed(fmt.Sprintf("declares a product gateway url on the %s that this shell cannot read", identity))
	}
	if parsed.User != nil {
		return contextProblem("contexts.document_malformed",
			fmt.Sprintf("a product gateway url on the %s embeds credentials in its URL", identity),
			"Remove the user information from the url. A context names a credential source; "+
				"it never carries a credential.")
	}
	if !issuertrust.Secure(parsed) {
		return plaintextEndpoint(fmt.Sprintf("a product gateway url on the %s", identity))
	}
	return nil
}

// validateConsole refuses a product console this shell would not link to:
// one that is not an absolute URL, embeds credentials, or is served in plain
// http off a loopback host. Like an endpoint, it is never echoed.
func validateConsole(console, identity string) error {
	parsed, err := url.Parse(console)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return malformed(fmt.Sprintf("declares a product console on the %s that this shell cannot read", identity))
	}
	if parsed.User != nil {
		return contextProblem("contexts.document_malformed",
			fmt.Sprintf("a product console on the %s embeds credentials in its URL", identity),
			"Remove the user information from the console.")
	}
	if !issuertrust.Secure(parsed) {
		return plaintextURL(fmt.Sprintf("a product console on the %s", identity), "console",
			"a link to it is handed to the person signing in")
	}
	return nil
}

// validate refuses a grant this shell could not carry out as written. The
// issuer URL is never echoed: like an endpoint, it is where a credential is
// likeliest to have been typed by mistake.
func (g Grant) validate(identity string) error {
	if !legalGrants[g.Kind] {
		return malformed(fmt.Sprintf(
			"declares a product grant on the %s of a kind this shell does not implement", identity))
	}
	if g.Kind == GrantExchange {
		// An exchange is run at the account's own issuer, as its own client,
		// for the product's own audience. A document that named an issuer or
		// a client here would be stating something the shell already holds and
		// could contradict, so naming either is refused rather than ignored.
		if g.Issuer != "" || g.ClientID != "" {
			return malformed(fmt.Sprintf(
				"declares an exchange grant on the %s that names its own issuer or client, "+
					"which an exchange never uses", identity))
		}
		return nil
	}
	if g.ClientID == "" {
		return malformed(fmt.Sprintf(
			"declares a product grant on the %s without the client it presents", identity))
	}
	parsed, err := url.Parse(g.Issuer)
	if g.Issuer == "" || err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return malformed(fmt.Sprintf(
			"declares a product grant on the %s whose issuer this shell cannot read", identity))
	}
	if parsed.User != nil {
		return contextProblem("contexts.document_malformed",
			fmt.Sprintf("a product grant on the %s embeds credentials in its issuer URL", identity),
			"Remove the user information from the issuer. A context names a credential source; "+
				"it never carries a credential.")
	}
	if !issuertrust.Secure(parsed) {
		return plaintextIssuer(fmt.Sprintf("a product grant's issuer on the %s", identity))
	}
	if g.Resource != "" && !absoluteURI(g.Resource) {
		return malformed(fmt.Sprintf(
			"declares a product grant on the %s with a resource that is not an absolute URI",
			identity))
	}
	return nil
}
