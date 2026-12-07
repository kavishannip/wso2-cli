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

package app_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	keyring "github.com/zalando/go-keyring"

	"github.com/wso2/wso2-cli/internal/app"
	"github.com/wso2/wso2-cli/internal/auth/fakeissuer"
	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/contexts/fixture"
	"github.com/wso2/wso2-cli/internal/exit"
	"github.com/wso2/wso2-cli/internal/output"
)

// credentialRef is the secure-store entry the login fixtures store under.
const credentialRef = "acme-cloud-login"

// browserDoc is the document a browser login runs against.
func browserDoc(issuerURL string) contexts.Document {
	return contexts.Document{
		SchemaVersion:  contexts.SchemaVersion,
		DefaultContext: "acme-dev",

		Contexts: []contexts.Context{{Name: "acme-dev", Type: "cloud", CredentialRef: credentialRef, Login: contexts.Login{Kind: contexts.KindOAuthBrowser, Issuer: issuerURL, ClientID: "client-123", Tenant: "acme"}, Organization: "acme", Products: map[string]contexts.Product{
			"reference": {
				Endpoint: "https://reference.example.test",
				Audience: "reference-status",
				Scopes:   []string{"reference:status:read"},
			},
		}},
		},
	}
}

// identityDoc is a document declaring one identity of the given kind.
func identityDoc(kind string) func(string) contexts.Document {
	return func(issuerURL string) contexts.Document {
		document := browserDoc(issuerURL)
		document.Contexts[0].Login.Kind = kind
		if kind == contexts.KindClientCredentials {
			document.Contexts[0].CredentialRef = ""
			document.Contexts[0].Login.ClientSecretVariable = "CHOREO_ACME_CLIENT_SECRET"
		}
		return document
	}
}

// installLogin writes a v2 context document into the shell's isolated state.
func installLogin(t *testing.T, shell app.Shell, document contexts.Document) {
	t.Helper()
	if err := fixture.WriteV2(shell.StateRoot, document); err != nil {
		t.Fatalf("install context document: %v", err)
	}
}

// newLoginShell is a shell with the login environment neutralized, so a
// developer's own WSO2 variables cannot decide what a test proves. Its browser
// hook fails the test if it is reached, which is how every refusal below proves
// it refused before starting a login rather than during one.
func newLoginShell(t *testing.T) (app.Shell, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv("CHOREO_CONTEXT", "")
	t.Setenv("CHOREO_NO_INPUT", "")
	shell, out, errOut := newShell(t)
	shell.OpenBrowser = func(string) error {
		t.Error("the shell opened a browser for a login it should have refused")
		return nil
	}
	return shell, out, errOut
}

func TestLoginRefusals(t *testing.T) {
	cases := []struct {
		name string
		doc  func(string) contexts.Document // nil installs no document
		args []string
		env  map[string]string
		code string
	}{
		{"no context", nil, nil, nil, "auth.context_not_selected"},
		{"no-input flag", browserDoc, []string{"--no-input"}, nil, "auth.non_interactive"},
		{"no-input environment", browserDoc, nil,
			map[string]string{"CHOREO_NO_INPUT": "1"}, "auth.non_interactive"},
		{"client credentials", identityDoc(contexts.KindClientCredentials), nil, nil, "auth.login_not_required"},
		{"no-input with an inline identity", identityDoc(contexts.KindClientCredentials),
			[]string{"--no-input"}, nil, "auth.login_not_required"},
		// A device login is interactive too, so it is refused in CI for the
		// same reason a browser login is: nothing may wait on a human there.
		// Both doors are checked, because a job that sets the variable rather
		// than passing the flag is the commoner of the two.
		{"no-input flag with a device identity", identityDoc(contexts.KindOAuthDevice),
			[]string{"--no-input"}, nil, "auth.non_interactive"},
		{"no-input environment with a device identity", identityDoc(contexts.KindOAuthDevice),
			nil, map[string]string{"CHOREO_NO_INPUT": "1"}, "auth.non_interactive"},
		{"personal access token kind", identityDoc(contexts.KindPAT), nil, nil, "auth.kind_not_implemented"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			shell, out, errOut := newLoginShell(t)
			for name, value := range testCase.env {
				t.Setenv(name, value)
			}
			if testCase.doc != nil {
				installLogin(t, shell, testCase.doc("https://issuer.example.test"))
			}

			if code := shell.Run(append([]string{"login"}, testCase.args...)); code != exit.AuthPolicy {
				t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
			}
			requireRefusal(t, errOut.String(), testCase.code)
			if out.String() != "" {
				t.Fatalf("a refused login wrote to standard output:\n%s", out)
			}
		})
	}
}

// TestLoginRefusesADevelopmentCredentialContext covers the synthetic identity a
// schema version 1 document is read as: it acquires access inline, so it has no
// login step either.
func TestLoginRefusesADevelopmentCredentialContext(t *testing.T) {
	shell, _, errOut := newLoginShell(t)
	if err := fixture.Install(shell.StateRoot, fixture.LegacyDocument{
		SchemaVersion:  1,
		DefaultContext: "proof",
		Contexts: []fixture.LegacyContext{{
			Name:           "proof",
			OrganizationID: "acme",
			Endpoint:       "https://reference.example.test",
			Auth: fixture.LegacyAuth{
				Method:             contexts.MethodDevelopmentCredential,
				CredentialVariable: "CHOREO_DEV_CREDENTIAL",
			},
		}},
	}); err != nil {
		t.Fatalf("install legacy document: %v", err)
	}

	if code := shell.Run([]string{"login"}); code != exit.AuthPolicy {
		t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
	}
	requireRefusal(t, errOut.String(), "auth.login_not_required")
}

// TestTheNoInputRefusalNamesTheControlThatFired covers the hint a developer
// needs most: the environment variable can have been set in a shell profile
// months ago, and a refusal that named neither control left them nothing to
// search for.
func TestTheNoInputRefusalNamesTheControlThatFired(t *testing.T) {
	for _, testCase := range []struct {
		name string
		args []string
		env  string
		want string
	}{
		{"the flag", []string{"--no-input"}, "", "--no-input"},
		{"the environment variable", nil, "1", "CHOREO_NO_INPUT"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			shell, _, errOut := newLoginShell(t)
			if testCase.env != "" {
				t.Setenv("CHOREO_NO_INPUT", testCase.env)
			}
			installLogin(t, shell, browserDoc("https://issuer.example.test"))

			if code := shell.Run(append([]string{"login"}, testCase.args...)); code != exit.AuthPolicy {
				t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
			}
			requireRefusal(t, errOut.String(), "auth.non_interactive")
			if !strings.Contains(errOut.String(), testCase.want) {
				t.Errorf("the refusal does not name %s:\n%s", testCase.want, errOut)
			}
			// The phrase that ties the message to auth.non_interactive and to
			// the command reference survives either way.
			if !strings.Contains(errOut.String(), "non-interactive mode") {
				t.Errorf("the refusal no longer names non-interactive mode:\n%s", errOut)
			}
			// choreo context create --client-secret-variable creates the
			// client-credentials context automation needs (#220), so the
			// recovery names that command rather than a file to edit by hand.
			if !strings.Contains(errOut.String(), "--client-secret-variable") {
				t.Errorf("the recovery does not name the command that creates a client-credentials context:\n%s", errOut)
			}
		})
	}
}

func TestLoginRefusesUnknownArguments(t *testing.T) {
	// --non-interactive is the spelling choreo login shipped before #122 renamed
	// it. It is listed here so the rename cannot be half-applied: a build that
	// still answered to it would fail this test rather than quietly accept both.
	//
	// A flag and an argument are refused by different parts now that login
	// declares its flags: an unknown flag by the root's flag-error hook, which
	// names the flag and points at choreo help exactly as it does for every other
	// declared-flag command, and a stray argument by login's own Args
	// validator, whose recovery is login's usage line. Both are usage
	// refusals, which is the part a caller branches on.
	for _, testCase := range []struct {
		argument string
		names    string
	}{
		{"--nope", "--nope"},
		{"extra", "choreo login"},
		{"--non-interactive", "--non-interactive"},
	} {
		t.Run(testCase.argument, func(t *testing.T) {
			shell, _, errOut := newLoginShell(t)
			installLogin(t, shell, browserDoc("https://issuer.example.test"))

			if code := shell.Run([]string{"login", testCase.argument}); code != exit.Usage {
				t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
			}
			if !strings.Contains(errOut.String(), testCase.names) {
				t.Fatalf("the refusal does not name %s:\n%s", testCase.names, errOut)
			}
		})
	}
}

// TestLoginRefusesOnlyAndNoProductsTogether covers M1: the flags conflict
// whether or not the identity already exists, and the check has to run ahead
// of the creating path — --url and --client-id together open a browser
// before any --only/--no-products conflict downstream could catch it.
func TestLoginRefusesOnlyAndNoProductsTogether(t *testing.T) {
	t.Run("a configured context", func(t *testing.T) {
		shell, _, errOut := newLoginShell(t)
		installLogin(t, shell, browserDoc("https://issuer.example.test"))

		if code := shell.Run([]string{"login", "--only", "a", "--no-products"}); code != exit.Usage {
			t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
		}
		requireRefusal(t, errOut.String(), "shell.conflicting_arguments")
	})

	t.Run("the creating path", func(t *testing.T) {
		// newLoginShell's OpenBrowser fails the test if the creating path
		// gets far enough to reach it: the conflict is in the flags
		// themselves and must be caught before an issuer is ever contacted.
		shell, _, errOut := newLoginShell(t)

		if code := shell.Run([]string{"login", "--url", "https://issuer.example.test",
			"--client-id", "x", "--only", "a", "--no-products"}); code != exit.Usage {
			t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
		}
		requireRefusal(t, errOut.String(), "shell.conflicting_arguments")
	})
}

func TestLoginHappyPathStoresSessionAndReportsIdentity(t *testing.T) {
	keyring.MockInit()
	// No AllowAnyLoopbackPort: the shell must land on one of the four
	// registered callback URLs, or the issuer refuses the redirect outright.
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
	shell, out, errOut := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(authURL string) error {
		go func() {
			response, err := http.Get(authURL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	if code := shell.Run([]string{"login"}); code != exit.OK {
		t.Fatalf("login failed: exit %d, stderr %s", code, errOut)
	}

	stored, err := session.Store{StateRoot: shell.StateRoot}.Load(credentialRef)
	if err != nil {
		t.Fatalf("session not stored: %v", err)
	}
	if stored.Issuer != issuer.URL {
		t.Fatalf("stored session names the issuer %q, want %q", stored.Issuer, issuer.URL)
	}
	if stored.RefreshToken == "" {
		t.Fatal("the stored session holds no refresh token")
	}
	if stored.ExpiresAt.IsZero() {
		t.Fatal("the stored session holds no expiry")
	}

	for _, field := range [][2]string{{"Email", "dev@example.test"}, {"Status", "logged in"}} {
		if !hasField(out.String(), field[0], field[1]) {
			t.Fatalf("the login report is missing %s %q in:\n%s", field[0], field[1], out)
		}
	}
	// The opener reported success, yet the URL is still printed on the
	// diagnostic stream: an opener that starts can still show nothing.
	if !strings.Contains(errOut.String(), "Opened the browser") ||
		!strings.Contains(errOut.String(), "If the browser does not open, visit: "+issuer.URL+"/authorize") {
		t.Fatalf("a login whose browser opened did not print the fallback URL:\n%s", errOut)
	}
	if strings.Contains(out.String(), "/authorize") {
		t.Fatalf("the authorization URL polluted the result stream:\n%s", out)
	}
	for _, secret := range []string{stored.RefreshToken, stored.AccessToken} {
		if secret == "" {
			continue
		}
		if strings.Contains(out.String(), secret) || strings.Contains(errOut.String(), secret) {
			t.Fatal("token material leaked into the login output")
		}
	}
}

// TestLoginRecordsSubjectAndDisclosedSessionExpiry pins R6/R7 (#112): a login
// records the verified subject and, when the token response discloses a
// refresh_token_expires_in member, the session's own expiry derived from it —
// stored inside the session record login already writes, not the access
// token's much shorter ExpiresAt, which stays whatever the login flow's own
// expiry recorded and is asserted here only as evidence it was left alone.
func TestLoginRecordsSubjectAndDisclosedSessionExpiry(t *testing.T) {
	keyring.MockInit()
	const disclosedLifetimeSeconds = 86400
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", RefreshTokenExpiresIn: disclosedLifetimeSeconds,
	})
	shell, _, _ := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(authURL string) error {
		go func() {
			response, err := http.Get(authURL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	before := time.Now()
	if code := shell.Run([]string{"login"}); code != exit.OK {
		t.Fatalf("login failed: exit %d", code)
	}
	after := time.Now()

	stored, err := session.Store{StateRoot: shell.StateRoot}.Load(credentialRef)
	if err != nil {
		t.Fatalf("session not stored: %v", err)
	}
	if stored.Subject != "user-1" {
		t.Errorf("stored session subject = %q, want %q (fakeissuer's own subject)", stored.Subject, "user-1")
	}
	// The fixture issuer discloses no name or given/family name claim, so the
	// login's resolved display name falls back to the email claim it already
	// reads — carried through to the stored session rather than read and
	// discarded (#168).
	if stored.Name != "dev@example.test" {
		t.Errorf("stored session name = %q, want %q (fakeissuer's email, the fallback with no name claim)",
			stored.Name, "dev@example.test")
	}
	if stored.SessionExpiresAt.IsZero() {
		t.Fatal("the disclosed refresh-token lifetime was not recorded as SessionExpiresAt")
	}
	earliest := before.Add(disclosedLifetimeSeconds * time.Second)
	latest := after.Add(disclosedLifetimeSeconds * time.Second)
	if stored.SessionExpiresAt.Before(earliest) || stored.SessionExpiresAt.After(latest) {
		t.Errorf("SessionExpiresAt = %v, want between %v and %v", stored.SessionExpiresAt, earliest, latest)
	}
	// The access token's own expiry is a different quantity (R7) and is left
	// exactly as the login flow already computed it; this only proves the new
	// field did not somehow overwrite or blank it out.
	if stored.ExpiresAt.IsZero() {
		t.Error("ExpiresAt (the access token's own expiry) was cleared by the SessionExpiresAt change")
	}
}

// TestLoginRecordsNoSessionExpiryWhenTheIssuerDisclosesNone proves the
// expected case per R7: an issuer that states no refresh_token_expires_in
// leaves SessionExpiresAt at the zero value, rather than substituting the
// access token's own expiry or inventing a default.
func TestLoginRecordsNoSessionExpiryWhenTheIssuerDisclosesNone(t *testing.T) {
	keyring.MockInit()
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
	shell, _, _ := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(authURL string) error {
		go func() {
			response, err := http.Get(authURL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	if code := shell.Run([]string{"login"}); code != exit.OK {
		t.Fatalf("login failed: exit %d", code)
	}

	stored, err := session.Store{StateRoot: shell.StateRoot}.Load(credentialRef)
	if err != nil {
		t.Fatalf("session not stored: %v", err)
	}
	if !stored.SessionExpiresAt.IsZero() {
		t.Errorf("SessionExpiresAt = %v, want the zero value: this issuer disclosed no refresh-token lifetime",
			stored.SessionExpiresAt)
	}
}

// TestLoginRecordsAStringShapedDisclosedSessionExpiry proves login.go reads
// a string-shaped refresh_token_expires_in the same way the rotation path
// does. login.go used to type-assert Extra("refresh_token_expires_in")
// directly to float64, which silently treated a JSON-string-shaped value as
// not stated; internal/auth/narrowing.go's tokenResponse used to fail its
// whole json.Unmarshal on the identical shape instead (see
// TestTokenResponseUnmarshalNeverFailsOnRefreshTokenExpiresIn in
// internal/auth). Both paths now call the shared auth.LifetimeSeconds,
// so a string disclosed at login is recorded exactly as a number would be,
// agreeing with what a rotation does with the same shape.
func TestLoginRecordsAStringShapedDisclosedSessionExpiry(t *testing.T) {
	keyring.MockInit()
	const disclosedLifetimeSeconds = 86400
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", RefreshTokenExpiresIn: disclosedLifetimeSeconds,
		RefreshTokenExpiresInAsString: true,
	})
	shell, _, _ := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(authURL string) error {
		go func() {
			response, err := http.Get(authURL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	before := time.Now()
	if code := shell.Run([]string{"login"}); code != exit.OK {
		t.Fatalf("login failed: exit %d", code)
	}
	after := time.Now()

	stored, err := session.Store{StateRoot: shell.StateRoot}.Load(credentialRef)
	if err != nil {
		t.Fatalf("session not stored: %v", err)
	}
	if stored.SessionExpiresAt.IsZero() {
		t.Fatal("a string-shaped disclosed lifetime was not recorded")
	}
	earliest := before.Add(disclosedLifetimeSeconds * time.Second)
	latest := after.Add(disclosedLifetimeSeconds * time.Second)
	if stored.SessionExpiresAt.Before(earliest) || stored.SessionExpiresAt.After(latest) {
		t.Errorf("SessionExpiresAt = %v, want between %v and %v", stored.SessionExpiresAt, earliest, latest)
	}
}

// TestLoginCompletesFromThePrintedURL proves the printed URL is enough: the
// browser hook fails outright, and the login still finishes when the URL it
// printed is followed.
func TestLoginCompletesFromThePrintedURL(t *testing.T) {
	keyring.MockInit()
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
	shell, _, _ := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	printed := &syncBuilder{}
	shell.Streams.Err = printed
	shell.OpenBrowser = func(string) error {
		return errNoBrowser
	}

	codes := make(chan exit.Code, 1)
	go func() { codes <- shell.Run([]string{"login"}) }()

	response, err := http.Get(waitForURL(t, printed))
	if err != nil {
		t.Fatalf("follow the printed URL: %v", err)
	}
	_ = response.Body.Close()

	if code := <-codes; code != exit.OK {
		t.Fatalf("login driven from the printed URL failed: exit %d, stderr %s", code, printed)
	}
	if _, err := (session.Store{StateRoot: shell.StateRoot}).Load(credentialRef); err != nil {
		t.Fatalf("session not stored: %v", err)
	}
}

// TestALoginWithNoTerminalStillWaitsOnTheBrowser proves a missing terminal is
// not --no-input for a login: an agent runs the shell without one, prints the
// authorization URL it finds on standard error for a person to open, and the
// login completes. Only an explicit --no-input refuses it (TestLoginRefusals).
func TestALoginWithNoTerminalStillWaitsOnTheBrowser(t *testing.T) {
	if output.StdinIsTerminal() {
		t.Skip("standard input is a terminal; this test needs one that is not")
	}
	keyring.MockInit()
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
	shell, out, _ := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	printed := &syncBuilder{}
	shell.Streams.Err = printed
	shell.OpenBrowser = func(string) error {
		return errNoBrowser
	}

	codes := make(chan exit.Code, 1)
	go func() { codes <- shell.Run([]string{"login", "--output", "json"}) }()

	response, err := http.Get(waitForURL(t, printed))
	if err != nil {
		t.Fatalf("follow the printed URL: %v", err)
	}
	_ = response.Body.Close()

	if code := <-codes; code != exit.OK {
		t.Fatalf("a login with no terminal failed: exit %d, stderr %s", code, printed)
	}
	if !strings.Contains(printed.String(), issuer.URL+"/authorize") {
		t.Errorf("the authorization URL is not on standard error:\n%s", printed)
	}
	if strings.Contains(out.String(), "/authorize") || !json.Valid(out.Bytes()) {
		t.Errorf("standard output is not one JSON document free of the URL:\n%s", out)
	}
}

// TestLoginSelectsTheContextNamedByTheFlag proves --context overrides the
// default rather than merely being read: the default context would start a
// browser login, and the named one has no login step at all.
func TestLoginSelectsTheContextNamedByTheFlag(t *testing.T) {
	shell, _, errOut := newLoginShell(t)
	document := browserDoc("https://issuer.example.test")
	document.Contexts = append(document.Contexts, contexts.Context{
		Name: "acme-ci",
		Type: "cloud",
		Login: contexts.Login{
			Kind:                 contexts.KindClientCredentials,
			Issuer:               "https://issuer.example.test",
			ClientID:             "client-ci",
			ClientSecretVariable: "CHOREO_ACME_CLIENT_SECRET",
		},
		Organization: "acme",
	})
	installLogin(t, shell, document)

	if code := shell.Run([]string{"login", "--context", "acme-ci"}); code != exit.AuthPolicy {
		t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
	}
	// The default context is a browser account, so this code can only come
	// from the context the flag named.
	requireRefusal(t, errOut.String(), "auth.login_not_required")
}

func TestLoginRefusesAContextTheDocumentDoesNotDeclare(t *testing.T) {
	shell, _, errOut := newLoginShell(t)
	installLogin(t, shell, browserDoc("https://issuer.example.test"))

	if code := shell.Run([]string{"login", "--context", "nonexistent"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	// A login is the command that creates a context, so an undeclared one is
	// refused with the flags that would create it (#186).
	if !strings.Contains(errOut.String(), "shell.missing_required_flag") ||
		!strings.Contains(errOut.String(), "choreo login --context nonexistent --url") {
		t.Fatalf("an undeclared context was not refused by name:\n%s", errOut)
	}
}

// TestLoginRefusesAnIssuerWithoutS256 proves the discovery refusal row reaches
// the user through choreo login, with the auth-policy exit class, and not only
// through the flow package that raises it.
func TestLoginRefusesAnIssuerWithoutS256(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", OmitS256: true})
	shell, _, errOut := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(string) error {
		t.Error("the shell opened a browser against an issuer without S256")
		return nil
	}

	if code := shell.Run([]string{"login"}); code != exit.AuthPolicy {
		t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
	}
	requireRefusal(t, errOut.String(), "auth.discovery_failed")
}

// TestLoginRefusesALoginThatYieldsNoRefreshToken covers an issuer that never
// granted offline access: storing the access token alone would leave a session
// that expires in minutes and cannot renew itself.
func TestLoginRefusesALoginThatYieldsNoRefreshToken(t *testing.T) {
	keyring.MockInit()
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", OmitRefreshToken: true,
	})
	shell, _, errOut := newLoginShell(t)
	installLogin(t, shell, browserDoc(issuer.URL))
	shell.OpenBrowser = func(authURL string) error {
		go func() {
			response, err := http.Get(authURL)
			if err == nil {
				_ = response.Body.Close()
			}
		}()
		return nil
	}

	if code := shell.Run([]string{"login"}); code != exit.AuthPolicy {
		t.Fatalf("exit code = %d, want %d (auth policy); stderr: %s", code, exit.AuthPolicy, errOut)
	}
	requireRefusal(t, errOut.String(), "auth.credential_unavailable")
	if _, err := (session.Store{StateRoot: shell.StateRoot}).Load(credentialRef); err == nil {
		t.Fatal("a login without a refresh token was stored as a session")
	}
}

// requireRefusal asserts the rendered problem carries the stable code and
// actionable recovery text.
func requireRefusal(t *testing.T, rendered, code string) {
	t.Helper()
	if !strings.Contains(rendered, "("+code+")") {
		t.Fatalf("expected the problem %q in:\n%s", code, rendered)
	}
	lines := strings.Fields(strings.SplitN(rendered, "\n", 2)[0])
	if rest := strings.SplitN(rendered, "\n", 2); len(lines) == 0 || len(rest) < 2 || strings.TrimSpace(rest[1]) == "" {
		t.Fatalf("the problem %q states no recovery:\n%s", code, rendered)
	}
}

// The next step names the context a login acted on when a command without
// --context would act on another.
func TestLoginNamesTheContextInItsNextStepOnlyWhenItIsNotTheSelectedOne(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want string
	}{
		"the selected context": {args: []string{"login"}, want: "Run `choreo reference status` to see"},
		"another context": {args: []string{"login", "--context", "acme-prod"},
			want: "Run `choreo reference status --context acme-prod` to see"},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
			shell, out, errOut := newLoginShell(t)
			document := browserDoc(issuer.URL)
			prod := document.Contexts[0]
			prod.Name, prod.CredentialRef = "acme-prod", credentialRef+"-prod"
			document.Contexts = append(document.Contexts, prod)
			installLogin(t, shell, document)
			shell.OpenBrowser = func(authURL string) error {
				go func() {
					if response, err := http.Get(authURL); err == nil {
						_ = response.Body.Close()
					}
				}()
				return nil
			}

			if code := shell.Run(tc.args); code != exit.OK {
				t.Fatalf("login failed: exit %d, stderr %s", code, errOut)
			}
			if !strings.Contains(out.String(), tc.want) {
				t.Errorf("stdout = %q, want %q", out.String(), tc.want)
			}
		})
	}
}
