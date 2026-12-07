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

package contexts_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/contexts/fixture"
	"github.com/wso2/wso2-cli/internal/yamldoc"
	"github.com/wso2/wso2-cli/sdk/problem"
)

func validV2() string {
	return `{
  "schemaVersion": 2,
  "defaultContext": "acme-dev",
  "identities": [
    {
      "name": "acme-cloud",
      "type": "cloud",
      "auth": {
        "kind": "oauth-browser",
        "issuer": "https://issuer.example.test/t/acme/oauth2/token",
        "clientId": "client-123",
        "tenant": "acme",
        "credentialRef": "acme-cloud-login"
      },
      "products": {
        "reference": {
          "endpoint": "https://api.example.test",
          "audience": "reference-status",
          "scopes": ["reference:status:read"]
        }
      }
    }
  ],
  "contexts": [
    {"name": "acme-dev", "identity": "acme-cloud", "organization": "acme"}
  ]
}`
}

// documentV2 is the in-memory equivalent of validV2 for tests that encode.
func documentV2() contexts.Document {
	return contexts.Document{
		SchemaVersion:  contexts.SchemaVersion,
		DefaultContext: "acme-dev",

		Contexts: []contexts.Context{{Name: "acme-dev", Type: "cloud", CredentialRef: "acme-cloud-login", Login: contexts.Login{Kind: contexts.KindOAuthBrowser, Issuer: "https://issuer.example.test/t/acme/oauth2/token", ClientID: "client-123", Tenant: "acme"}, Organization: "acme", Products: map[string]contexts.Product{
			"reference": {
				Endpoint: "https://api.example.test",
				Audience: "reference-status",
				Scopes:   []string{"reference:status:read"},
			},
		}},
		},
	}
}

func TestDecodeV2(t *testing.T) {
	document, err := contexts.Decode([]byte(validV2()))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(document.Contexts) != 1 || document.Contexts[0].Login.Kind != contexts.KindOAuthBrowser {
		t.Fatalf("login not decoded: %+v", document.Contexts)
	}
	if document.Contexts[0].CredentialRef != "acme-cloud-login" {
		t.Fatalf("the context did not take its account's credential reference: %+v", document.Contexts[0])
	}
}

func TestAllLegalKindsValidate(t *testing.T) {
	// Which kinds this release implements is broker policy; every legal kind
	// stays readable so a document written for a newer shell still loads.
	for name, mutate := range map[string]func(doc string) string{
		"oauth-browser": func(doc string) string { return doc },
		"oauth-device":  replace(`"kind": "oauth-browser"`, `"kind": "oauth-device"`),
		"pat":           replace(`"kind": "oauth-browser"`, `"kind": "pat"`),
		"client-credentials": func(doc string) string {
			return strings.NewReplacer(
				`"kind": "oauth-browser"`, `"kind": "client-credentials"`,
				`"credentialRef": "acme-cloud-login"`, `"clientSecretVariable": "CHOREO_ACME_SECRET"`,
			).Replace(doc)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := contexts.Decode([]byte(mutate(validV2()))); err != nil {
				t.Fatalf("a legal identity kind failed to validate: %v", err)
			}
		})
	}
}

func TestValidateV2(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(doc string) string
		code   string // expected problem code, "" for valid
	}{
		{"unknown kind rejected", replace(`"kind": "oauth-browser"`, `"kind": "password"`), "contexts.document_malformed"},
		{"context referencing unknown identity", replace(`"identity": "acme-cloud"`, `"identity": "ghost"`), "contexts.document_malformed"},
		{"credentialRef holding a JWT-shaped value", replace(`"credentialRef": "acme-cloud-login"`, `"credentialRef": "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJ4In0.c2ln"`), "contexts.document_malformed"},
		{"clientSecretVariable alongside credentialRef on browser kind", addMember(`"clientSecretVariable": "MY_SECRET"`), "contexts.document_malformed"},
		{"clientSecretVariable on token kind", asKind("pat", addMember(`"clientSecretVariable": "MY_SECRET"`)), "contexts.document_malformed"},
		{"credentialRef alongside clientSecretVariable on client-credentials kind", asClientCredentials(replace(`"clientSecretVariable": "CHOREO_ACME_SECRET"`, `"clientSecretVariable": "CHOREO_ACME_SECRET", "credentialRef": "acme-cloud-login"`)), "contexts.document_malformed"},
		{"missing issuer on browser kind", replace(`"issuer": "https://issuer.example.test/t/acme/oauth2/token",`, ``), "contexts.document_malformed"},
		{"missing clientId on browser kind", replace(`"clientId": "client-123",`, ``), "contexts.document_malformed"},
		{"missing issuer on client-credentials kind", asClientCredentials(replace(`"issuer": "https://issuer.example.test/t/acme/oauth2/token",`, ``)), "contexts.document_malformed"},
		{"missing credentialRef on token kind", asKind("pat", withoutCredentialRef), "contexts.document_malformed"},
		{"issuer embedding credentials", replace(`"issuer": "https://issuer.example.test/t/acme/oauth2/token"`, `"issuer": "https://user:pass@issuer.example.test/t/acme/oauth2/token"`), "contexts.document_malformed"},
		{"issuer this shell cannot read", replace(`"issuer": "https://issuer.example.test/t/acme/oauth2/token"`, `"issuer": "issuer.example.test"`), "contexts.document_malformed"},
		{"invalid identity name", replace(`"name": "acme-cloud"`, `"name": "Acme Cloud"`), "contexts.document_malformed"},
		{"product declared without an endpoint", replace(`"endpoint": "https://api.example.test",`, ``), "contexts.document_malformed"},
		{"product endpoint with embedded credentials", replace(`"endpoint": "https://api.example.test"`, `"endpoint": "https://user:pass@api.example.test"`), "contexts.document_malformed"},
		{"duplicate identity name", duplicateIdentity, "contexts.document_malformed"},
		{"duplicate context name", duplicateContext, "contexts.document_malformed"},
		{"invalid product namespace", replace(`"reference":`, `"Not A Namespace!":`), "contexts.document_malformed"},
		{"invalid identity type", replace(`"type": "cloud"`, `"type": "hybrid"`), "contexts.document_malformed"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			_, err := contexts.Decode([]byte(testCase.mutate(validV2())))
			assertProblemCode(t, err, testCase.code)
		})
	}
}

func TestValidateClientCredentialsIdentity(t *testing.T) {
	doc := strings.NewReplacer(
		`"kind": "oauth-browser"`, `"kind": "client-credentials"`,
		`"credentialRef": "acme-cloud-login"`, `"clientSecretVariable": "CHOREO_ACME_SECRET"`,
	).Replace(validV2())
	if _, err := contexts.Decode([]byte(doc)); err != nil {
		t.Fatalf("client-credentials identity should validate: %v", err)
	}
	// A lowercase variable name is a value-shaped mistake, not a name.
	bad := strings.Replace(doc, `"clientSecretVariable": "CHOREO_ACME_SECRET"`, `"clientSecretVariable": "actual-secret-value"`, 1)
	_, err := contexts.Decode([]byte(bad))
	assertProblemCode(t, err, "contexts.document_malformed")
}

func TestTheSelectedContextIsTheDefaultOne(t *testing.T) {
	root := install(t, documentV2())

	loaded, err := contexts.Load(root)
	if err != nil {
		t.Fatalf("Load returned %v", err)
	}
	selection, err := loaded.Select("")
	if err != nil {
		t.Fatalf("Select returned %v", err)
	}

	if selection.Context.Name != "acme-dev" || selection.Context.Organization != "acme" {
		t.Fatalf("Select(%q) = %+v, want the default context", "", selection.Context)
	}
	if selection.Identity.Name != "acme-dev" || selection.Identity.Auth.Kind != contexts.KindOAuthBrowser ||
		selection.Identity.Auth.CredentialRef != "acme-cloud-login" {
		t.Fatalf("the selection does not carry its identity: %+v", selection.Identity)
	}
	// The endpoint a module is launched against is read off the selected
	// identity's product, so the selection must carry it.
	if endpoint := selection.Identity.Products["reference"].Endpoint; endpoint != "https://api.example.test" {
		t.Errorf("the selection does not carry its product endpoint: %q", endpoint)
	}
}

func TestSelectingAnUnknownContextIsRefused(t *testing.T) {
	document, err := contexts.Decode([]byte(validV2()))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}

	_, err = document.Select("ghost")
	assertProblemCode(t, err, "contexts.unknown_context")
}

func TestAContextRecordsNoCredentialValue(t *testing.T) {
	// The document names where credentials come from. It must have nowhere to
	// put a credential itself, so a reviewer can prove the absence from the
	// types rather than from every writer of them.
	// cloudEnvironment is the name of a Choreo Cloud environment, never a secret.
	allowedContext := []string{
		"name", "type", "credentialRef", "login", "organization", "project", "products", "cloudEnvironment",
	}
	// provider and narrowing say which deployment this is and how access is
	// derived from it, product names which product the login is run for, and
	// issuerId the identifier the provider names, productSessions how products
	// get their sessions. All are names of behaviour, not locations of secrets.
	allowedLogin := []string{
		"kind", "issuer", "issuerId", "clientId", "tenant", "provider", "narrowing", "clientSecretVariable",
		"productSessions", "product",
	}
	// grant says where a product's access is derived and which public client
	// asks for it: an issuer, a client identifier and scope names, no secret.
	// gateway is a second location with its own audience and scope names.
	// console is a location a result links to, which nothing is sent to.
	allowedProduct := []string{"url", "audience", "scopes", "grant", "clientIdVariable", "clientSecretVariable", "gateway",
		"console"}
	allowedGrant := []string{"kind", "issuer", "clientId", "scopes", "resource"}
	allowedGateway := []string{"url", "audience", "scopes"}

	if got := jsonMembers(t, contexts.Context{}); !slices.Equal(got, allowedContext) {
		t.Errorf("a context records %v; it may record only %v", got, allowedContext)
	}
	if got := jsonMembers(t, contexts.Login{}); !slices.Equal(got, allowedLogin) {
		t.Errorf("a context's login records %v; it may record only %v", got, allowedLogin)
	}
	if got := jsonMembers(t, contexts.Product{}); !slices.Equal(got, allowedProduct) {
		t.Errorf("a product records %v; it may record only %v", got, allowedProduct)
	}
	if got := jsonMembers(t, contexts.Grant{}); !slices.Equal(got, allowedGrant) {
		t.Errorf("a product grant records %v; it may record only %v", got, allowedGrant)
	}
	if got := jsonMembers(t, contexts.Gateway{}); !slices.Equal(got, allowedGateway) {
		t.Errorf("a product gateway records %v; it may record only %v", got, allowedGateway)
	}
}

func TestAWrittenDocumentCarriesNoCredentialValue(t *testing.T) {
	const secret = "canary-client-secret-2f8c"
	t.Setenv("CHOREO_ACME_SECRET", secret)
	document := documentV2()
	document.Contexts[0].CredentialRef = ""
	document.Contexts[0].Login = contexts.Login{
		Kind:                 contexts.KindClientCredentials,
		Issuer:               "https://issuer.example.test/t/acme/oauth2/token",
		ClientID:             "client-123",
		ClientSecretVariable: "CHOREO_ACME_SECRET",
	}
	root := install(t, document)

	written, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("cannot read the written context: %v", err)
	}

	if strings.Contains(string(written), secret) {
		t.Fatalf("the context document carries the secret value:\n%s", written)
	}
	if !strings.Contains(string(written), "CHOREO_ACME_SECRET") {
		t.Fatalf("the context document does not name the secret source:\n%s", written)
	}
}

func TestAMissingContextDocumentSelectsTheEmptySelection(t *testing.T) {
	// A shell with no context store still runs a command. A module that needs
	// access is refused by the broker, with guidance; one that does not is
	// unaffected. The fallback carries no name at all: a name here would be
	// reported to users and modules as a context that choreo context list does
	// not show and choreo context use cannot select.
	loaded, err := contexts.Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load returned %v", err)
	}

	selection, err := loaded.Select("")
	if err != nil {
		t.Fatalf("Select returned %v", err)
	}
	if selection.Context.Name != "" {
		t.Errorf("the fallback selection carries the name %q, want none", selection.Context.Name)
	}
	if selection.Context.Organization != "" || selection.Identity.Name != "" || selection.Identity.Auth.Kind != "" {
		t.Errorf("the fallback selection is not empty: %+v", selection)
	}
	// The properties the empty name rests on: no creatable context can share
	// it, and no creatable context can share the "(none)" marker the reference
	// module renders in its place.
	if contexts.ValidName("") {
		t.Error("the empty string is a creatable context name, so the fallback collides with it")
	}
	if contexts.ValidName("(none)") {
		t.Error(`"(none)" is a creatable context name, so a rendered empty selection collides with it`)
	}
}

func TestNamingAContextWhenNoneExistPointsAtCreatingOne(t *testing.T) {
	// With no contexts configured there is nothing to select, so the refusal
	// must not send the user to choreo context use — the recovery that fits a
	// mistyped name among existing contexts.
	loaded, err := contexts.Load(t.TempDir())
	if err != nil {
		t.Fatalf("Load returned %v", err)
	}

	_, err = loaded.Select("default")
	assertProblemCode(t, err, "contexts.unknown_context")
	var refusal problem.Problem
	if !errors.As(err, &refusal) {
		t.Fatalf("the refusal is not a typed problem: %v", err)
	}
	if !strings.Contains(refusal.Message, "no contexts exist") {
		t.Errorf("the refusal does not say no contexts exist: %q", refusal.Message)
	}
	for _, command := range []string{"choreo login", "choreo context create"} {
		if !strings.Contains(refusal.Recovery, command) {
			t.Errorf("the recovery does not name %s: %q", command, refusal.Recovery)
		}
	}
}

func TestADocumentThisShellCannotReadFailsClosed(t *testing.T) {
	for name, contents := range map[string]string{
		"not JSON":           "{",
		"two documents":      validV2() + `{"schemaVersion":2}`,
		"unsupported schema": `{"schemaVersion":99,"defaultContext":"a","contexts":[]}`,
		"unnamed context": `{"schemaVersion":2,"defaultContext":"a","identities":[],` +
			`"contexts":[{"name":"","identity":"x"}]}`,
		"unknown default": `{"schemaVersion":2,"defaultContext":"b",` +
			`"identities":[{"name":"i","type":"onprem","auth":{"kind":"pat","credentialRef":"i-login"}}],` +
			`"contexts":[{"name":"a","identity":"i"}]}`,
		"unreadable product endpoint": `{"schemaVersion":2,"defaultContext":"a",` +
			`"identities":[{"name":"i","type":"onprem",` +
			`"auth":{"kind":"pat","credentialRef":"i-login"},` +
			`"products":{"reference":{"endpoint":"127.0.0.1:8080"}}}],` +
			`"contexts":[{"name":"a","identity":"i"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(contexts.Path(root)), 0o755); err != nil {
				t.Fatalf("cannot create the context directory: %v", err)
			}
			if err := os.WriteFile(contexts.Path(root), []byte(contents), 0o644); err != nil {
				t.Fatalf("cannot write the context document: %v", err)
			}

			_, err := contexts.Load(root)

			var typed problem.Problem
			if err == nil {
				t.Fatal("Load accepted a document this shell cannot read")
			}
			if !errors.As(err, &typed) || typed.Category != problem.CategoryUsage {
				t.Fatalf("Load returned %v, want a usage problem", err)
			}
			if typed.Recovery == "" {
				t.Errorf("the problem %q offers no recovery guidance", typed.Code)
			}
		})
	}
}

func TestAnUnreadableDocumentIsRefusedWithItsPath(t *testing.T) {
	// A user told their file cannot be read needs to know which file. A
	// directory where the document belongs is the portable way to make the
	// read fail for a reason other than absence.
	root := t.TempDir()
	if err := os.MkdirAll(contexts.Path(root), 0o755); err != nil {
		t.Fatalf("cannot occupy the document path with a directory: %v", err)
	}

	_, err := contexts.Load(root)

	assertProblemCode(t, err, "contexts.document_unreadable")
	var typed problem.Problem
	if !errors.As(err, &typed) {
		t.Fatalf("the refusal is not a typed problem: %v", err)
	}
	if !strings.Contains(typed.Message, contexts.Path(root)) {
		t.Errorf("the refusal %q does not name the document's path", typed.Message)
	}
}

func TestAnEndpointThatEmbedsCredentialsIsRefused(t *testing.T) {
	// The endpoint reaches the module. A credential written into its URL would
	// hand one over through the member nobody thinks of as carrying
	// credentials, so the document is refused and the endpoint is not echoed.
	document := documentV2()
	product := document.Contexts[0].Products["reference"]
	product.Endpoint = "http://operator:s3cr3t@127.0.0.1:8080"
	document.Contexts[0].Products["reference"] = product

	_, err := document.Encode()

	var typed problem.Problem
	if err == nil {
		t.Fatal("a product embedding credentials in its endpoint was accepted")
	}
	if !errors.As(err, &typed) || typed.Category != problem.CategoryUsage {
		t.Fatalf("Encode returned %v, want a usage problem", err)
	}
	if strings.Contains(typed.Message+typed.Recovery, "s3cr3t") {
		t.Fatalf("the refusal repeats the endpoint's credentials: %+v", typed)
	}
}

func TestARejectedEndpointIsNeverEchoed(t *testing.T) {
	document := documentV2()
	product := document.Contexts[0].Products["reference"]
	product.Endpoint = "not an endpoint with s3cr3t in it"
	document.Contexts[0].Products["reference"] = product

	_, err := document.Encode()

	if err == nil {
		t.Fatal("an unreadable endpoint was accepted")
	}
	if strings.Contains(err.Error(), "s3cr3t") {
		t.Fatalf("the refusal repeats the rejected endpoint: %v", err)
	}
}

func TestARejectedReferenceIsNeverEchoed(t *testing.T) {
	// What was pasted where a reference belongs may be a credential, so the
	// refusal must not repeat it.
	doc := replace(`"credentialRef": "acme-cloud-login"`,
		`"credentialRef": "eyJhbGciOiJSUzI1NiJ9.c3VidGxlLXNlY3JldA.c2ln"`)(validV2())

	_, err := contexts.Decode([]byte(doc))

	if err == nil {
		t.Fatal("a credential-shaped reference was accepted")
	}
	if strings.Contains(err.Error(), "eyJhbGciOiJSUzI1NiJ9") {
		t.Fatalf("the refusal repeats the rejected value: %v", err)
	}
}

func TestTheFixtureRefusesToWriteIntoRealWSO2State(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CHOREO_HOME", "")

	if err := fixture.WriteV2(filepath.Join(home, ".choreo"), documentV2()); err == nil {
		t.Fatal("the fixture wrote into the developer's real Choreo state")
	}
}

// install writes the document into an isolated state root and returns the root.
func install(t *testing.T, document contexts.Document) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "state")
	if err := fixture.WriteV2(root, document); err != nil {
		t.Fatalf("fixture.WriteV2 returned %v", err)
	}
	return root
}

// replace builds a document mutation that swaps one exact substring.
func replace(old, new string) func(doc string) string {
	return func(doc string) string {
		return strings.Replace(doc, old, new, 1)
	}
}

// addMember inserts one extra JSON member into the identity's auth object,
// leaving everything already there in place. A mutation that swapped a member
// out instead would be refused for the missing member and never reach the rule
// under test.
func addMember(member string) func(doc string) string {
	return replace(`"credentialRef": "acme-cloud-login"`, `"credentialRef": "acme-cloud-login", `+member)
}

// withoutCredentialRef drops the credentialRef member, its comma included, so
// the document stays well-formed JSON rather than shadowing the member with a
// duplicate key.
func withoutCredentialRef(doc string) string {
	return strings.Replace(doc, ",\n        \"credentialRef\": \"acme-cloud-login\"", "", 1)
}

// asKind rewrites the identity's authentication kind, then applies mutate.
func asKind(kind string, mutate func(doc string) string) func(doc string) string {
	return func(doc string) string {
		return mutate(replace(`"kind": "oauth-browser"`, `"kind": "`+kind+`"`)(doc))
	}
}

// asClientCredentials turns the identity into a valid client-credentials one,
// then applies mutate.
func asClientCredentials(mutate func(doc string) string) func(doc string) string {
	return func(doc string) string {
		return mutate(strings.NewReplacer(
			`"kind": "oauth-browser"`, `"kind": "client-credentials"`,
			`"credentialRef": "acme-cloud-login"`, `"clientSecretVariable": "CHOREO_ACME_SECRET"`,
		).Replace(doc))
	}
}

// duplicateIdentity appends a copy of the first identity to the document.
func duplicateIdentity(doc string) string {
	return duplicateElement(doc, "identities")
}

// duplicateContext appends a copy of the first context to the document.
func duplicateContext(doc string) string {
	return duplicateElement(doc, "contexts")
}

func duplicateElement(doc, member string) string {
	var parsed map[string]any
	if err := json.Unmarshal([]byte(doc), &parsed); err != nil {
		panic(err)
	}
	elements := parsed[member].([]any)
	parsed[member] = append(elements, elements[0])
	out, err := json.Marshal(parsed)
	if err != nil {
		panic(err)
	}
	return string(out)
}

func TestAnIssuerOverPlainHTTPIsRefusedUnlessItIsLoopback(t *testing.T) {
	// The shell sends client secrets and refresh tokens to the issuer, so a
	// plaintext issuer on the network hands them to anyone on the path. Only a
	// loopback host, where there is no path, may be spoken to in plain HTTP.
	const declared = `"issuer": "https://issuer.example.test/t/acme/oauth2/token"`
	for issuer, wantCode := range map[string]string{
		"http://issuer.example.test/t/acme/oauth2/token": "contexts.document_malformed",
		"http://10.0.0.5:9443/oauth2/token":              "contexts.document_malformed",
		"http://localhost.example.test/oauth2/token":     "contexts.document_malformed",
		"http://localhost:9443/oauth2/token":             "",
		"http://LOCALHOST:9443/oauth2/token":             "",
		"http://127.0.0.1:8090":                          "",
		"http://127.10.0.1:8090":                         "",
		"http://[::1]:9443/oauth2/token":                 "",
	} {
		t.Run(issuer, func(t *testing.T) {
			_, err := contexts.Decode([]byte(replace(declared, `"issuer": "`+issuer+`"`)(validV2())))
			assertProblemCode(t, err, wantCode)
			if wantCode == "" {
				return
			}
			var typed problem.Problem
			if errors.As(err, &typed) && !strings.Contains(typed.Message, "HTTPS") {
				t.Errorf("the refusal does not name the cause: %q", typed.Message)
			}
			if strings.Contains(err.Error(), issuer) {
				t.Errorf("the refusal echoes the issuer: %q", err.Error())
			}
		})
	}
}

func TestAProductOrGatewayURLOverPlainHTTPIsRefusedUnlessItIsLoopback(t *testing.T) {
	// A module sends the access token the shell brokers for a product to the
	// product's url, and the gateway's to the gateway's. Over plain HTTP on the
	// network either token is readable and replayable by anyone on the path,
	// so the issuer's rule holds for both: HTTPS, or HTTP only on loopback.
	const product = `"endpoint": "https://api.example.test"`
	withProduct := func(endpoint string) string {
		return replace(product, `"endpoint": "`+endpoint+`"`)(validV2())
	}
	withGateway := func(endpoint string) string {
		return replace(product, product+`, "gateway": {"endpoint": "`+endpoint+
			`", "audience": "https://gw.acme.example/orders"}`)(validV2())
	}
	for endpoint, wantCode := range map[string]string{
		"http://api.example.test":        "contexts.document_malformed",
		"http://10.0.0.5:9443":           "contexts.document_malformed",
		"http://localhost.example.test":  "contexts.document_malformed",
		"https://api.example.test":       "",
		"http://localhost:9443":          "",
		"http://127.0.0.1:8090":          "",
		"http://[::1]:9443/api/services": "",
	} {
		for record, document := range map[string]string{
			"product": withProduct(endpoint),
			"gateway": withGateway(endpoint),
		} {
			t.Run(record+" "+endpoint, func(t *testing.T) {
				_, err := contexts.Decode([]byte(document))
				assertProblemCode(t, err, wantCode)
				if wantCode == "" {
					return
				}
				var typed problem.Problem
				if errors.As(err, &typed) && !strings.Contains(typed.Message, "HTTPS") {
					t.Errorf("the refusal does not name the cause: %q", typed.Message)
				}
				if errors.As(err, &typed) && !strings.Contains(typed.Recovery, "loopback") {
					t.Errorf("the recovery does not say what is accepted: %q", typed.Recovery)
				}
				if strings.Contains(err.Error(), endpoint) {
					t.Errorf("the refusal echoes the url: %q", err.Error())
				}
			})
		}
	}
}

func TestAProductURLOverPlainHTTPIsRefusedWhenWritten(t *testing.T) {
	// Encode validates too, so a document built in memory — by a flag, the
	// wizard, or context apply — cannot record a plaintext product url.
	document := documentV2()
	product := document.Contexts[0].Products["reference"]
	product.Endpoint = "http://api.example.test"
	document.Contexts[0].Products["reference"] = product
	_, err := document.Encode()
	assertProblemCode(t, err, "contexts.document_malformed")
}

// A product's console is a link handed to a person, so it follows the URL
// rules every other location in a context does, and round-trips when it does.
func TestAProductConsoleIsALinkTheShellWouldHandOut(t *testing.T) {
	for console, wantCode := range map[string]string{
		"https://console.example.test/agent-management": "",
		"http://localhost:3000/integration":             "",
		"http://console.example.test":                   "contexts.document_malformed",
		"https://user:pass@console.example.test":        "contexts.document_malformed",
		"console.example.test/agent-management":         "contexts.document_malformed",
	} {
		t.Run(console, func(t *testing.T) {
			document := documentV2()
			product := document.Contexts[0].Products["reference"]
			product.Console = console
			document.Contexts[0].Products["reference"] = product
			encoded, err := document.Encode()
			assertProblemCode(t, err, wantCode)
			if wantCode != "" {
				if strings.Contains(err.Error(), console) {
					t.Errorf("the refusal echoes the console: %q", err.Error())
				}
				return
			}
			decoded, err := contexts.Decode(encoded)
			if err != nil {
				t.Fatalf("the encoded document does not decode: %v", err)
			}
			if got := decoded.Contexts[0].Products["reference"].Console; got != console {
				t.Errorf("console = %q after a round trip, want %q", got, console)
			}
		})
	}
}

// assertProblemCode proves an error is a typed problem with the given code.
func assertProblemCode(t *testing.T, err error, code string) {
	t.Helper()
	if code == "" {
		if err != nil {
			t.Fatalf("expected the document to be accepted, got %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected the problem %q, got no error", code)
	}
	var typed problem.Problem
	if !errors.As(err, &typed) {
		t.Fatalf("expected a typed problem, got %v", err)
	}
	if typed.Code != code {
		t.Fatalf("problem code = %q, want %q", typed.Code, code)
	}
}

// jsonMembers reports the JSON member names a value serializes to, in order.
func jsonMembers(t *testing.T, value any) []string {
	t.Helper()
	structure := reflect.TypeOf(value)
	members := make([]string, 0, structure.NumField())
	for index := range structure.NumField() {
		tag, _, _ := strings.Cut(structure.Field(index).Tag.Get("json"), ",")
		if tag == "" || tag == "-" {
			continue
		}
		members = append(members, tag)
	}
	return members
}

func TestAProductWithoutAGatewayDecodesAsBefore(t *testing.T) {
	// A document written before the gateway record existed carries no
	// gateway member, and one written after may carry one; both decode.
	document, err := contexts.Decode([]byte(validV2()))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for namespace, product := range document.Contexts[0].Products {
		if product.Gateway != nil {
			t.Fatalf("product %q decoded a gateway nothing wrote: %+v", namespace, product.Gateway)
		}
	}
	withGateway := strings.Replace(validV2(), `"endpoint": "https://api.example.test"`,
		`"endpoint": "https://api.example.test", "gateway": {"endpoint": "https://gw.acme.example", "audience": "https://gw.acme.example/orders", "scopes": ["orders:read"]}`, 1)
	document, err = contexts.Decode([]byte(withGateway))
	if err != nil {
		t.Fatalf("decode with gateway: %v", err)
	}
	var found *contexts.Gateway
	for _, product := range document.Contexts[0].Products {
		if product.Gateway != nil {
			found = product.Gateway
		}
	}
	if found == nil || found.Endpoint != "https://gw.acme.example" || found.Audience != "https://gw.acme.example/orders" ||
		len(found.Scopes) != 1 || found.Scopes[0] != "orders:read" {
		t.Fatalf("gateway not decoded: %+v", found)
	}
}

func TestAV2DocumentIsMigratedAndWrittenBackAsV4(t *testing.T) {
	// Every document an earlier shell wrote has to keep opening. A v2 document
	// names its accounts "identities"; the shell folds each into the contexts
	// that named it and writes only the current schema back.
	document, err := contexts.Decode([]byte(validV2()))
	if err != nil {
		t.Fatalf("a v2 document no longer decodes: %v", err)
	}
	if len(document.Contexts) != 1 || document.Contexts[0].Name != "acme-dev" ||
		document.Contexts[0].Login.Issuer != "https://issuer.example.test/t/acme/oauth2/token" {
		t.Fatalf("the v2 identity was not folded into its context: %+v", document.Contexts)
	}
	if migration, migrated := document.Migrated(); !migrated || migration.From != 2 {
		t.Fatalf("the migration was not recorded: %+v %v", migration, migrated)
	}
	encoded, err := document.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !strings.Contains(asJSON(t, encoded), `"schemaVersion": 4`) {
		t.Fatalf("a re-encoded document is not v4:\n%s", encoded)
	}
	for _, gone := range []string{`"accounts"`, `"identities"`, `"account":`, `"endpoint"`} {
		if strings.Contains(asJSON(t, encoded), gone) {
			t.Fatalf("the written document still carries %s:\n%s", gone, encoded)
		}
	}
	if !strings.Contains(asJSON(t, encoded), `"url": "https://api.example.test"`) {
		t.Fatalf("the product endpoint was not written as url:\n%s", encoded)
	}
}

// asJSON renders an encoded document as indented JSON, so a test can assert
// on members by their JSON spelling whatever the document is written as.
func asJSON(t *testing.T, data []byte) string {
	t.Helper()
	converted, err := yamldoc.ToJSON(data)
	if err != nil {
		t.Fatalf("the document does not read back as JSON: %v\n%s", err, data)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, converted, "", "  "); err != nil {
		t.Fatalf("the document is not JSON: %v\n%s", err, converted)
	}
	return indented.String()
}
