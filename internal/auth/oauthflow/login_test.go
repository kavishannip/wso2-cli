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

package oauthflow_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wso2/wso2-cli/internal/auth/fakeissuer"
	"github.com/wso2/wso2-cli/internal/auth/oauthflow"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// recorder is an output stream a test can read while the login under test is
// still writing to it, which is how a test plays the user who copies the
// printed URL into a browser.
type recorder struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (r *recorder) Write(data []byte) (int, error) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.buffer.Write(data)
}

func (r *recorder) String() string {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	return r.buffer.String()
}

// authorizationURL returns the URL the login printed, waiting for it to appear.
func (r *recorder) authorizationURL(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, line := range strings.Split(r.String(), "\n") {
			if strings.HasPrefix(line, "http://") || strings.HasPrefix(line, "https://") {
				return line
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the login never printed an authorization URL, printed:\n%s", r.String())
	return ""
}

func testContext(t *testing.T, timeout time.Duration) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	return ctx
}

// visit plays the browser: it follows the authorization URL, which the fake
// issuer auto-approves and redirects back to the shell's loopback listener.
func visit(issuer *fakeissuer.Issuer, target string) {
	response, err := issuer.HTTPClient().Get(target)
	if err == nil {
		_ = response.Body.Close()
	}
}

// interceptCode drives the authorization endpoint without following its
// redirect, so a test holds a genuine authorization code the shell has not
// seen. It is how a forged callback carries a real code and a wrong state.
func interceptCode(t *testing.T, issuer *fakeissuer.Issuer, authURL string) (code, callbackURL string) {
	t.Helper()
	client := *issuer.HTTPClient()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Get(authURL)
	if err != nil {
		t.Fatalf("authorize: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	location, err := response.Location()
	if err != nil {
		t.Fatalf("authorize did not redirect: %v", err)
	}
	redirect := *location
	redirect.RawQuery = ""
	return location.Query().Get("code"), redirect.String()
}

// requireProblem asserts the error is a typed problem with the given code in
// the authentication policy class, carrying recovery guidance.
func requireProblem(t *testing.T, err error, code string) problem.Problem {
	t.Helper()
	return requireProblemIn(t, err, code, problem.CategoryAuthPolicy)
}

func requireProblemIn(t *testing.T, err error, code string, category problem.Category) problem.Problem {
	t.Helper()
	var typed problem.Problem
	if !errors.As(err, &typed) {
		t.Fatalf("expected a typed problem, got %v", err)
	}
	if typed.Code != code {
		t.Fatalf("expected problem %q, got %q (%s)", code, typed.Code, typed.Message)
	}
	if typed.Category != category {
		t.Fatalf("problem %q is in category %q, want %q", typed.Code, typed.Category, category)
	}
	if typed.Recovery == "" {
		t.Fatalf("problem %q states no recovery", typed.Code)
	}
	return typed
}

func browserLogin(issuer *fakeissuer.Issuer, out *recorder, open func(string) error) oauthflow.Login {
	return oauthflow.Login{
		Issuer:      issuer.URL,
		ClientID:    "client-123",
		Scopes:      []string{"reference:status:read"},
		HTTPClient:  issuer.HTTPClient(),
		Out:         out,
		Ports:       []int{0},
		OpenBrowser: open,
	}
}

func TestBrowserLoginRoundTrip(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go visit(issuer, authURL)
		return nil
	})

	result, err := login.Run(testContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if result.Token == nil || result.Token.RefreshToken == "" {
		t.Fatal("no refresh token issued")
	}
	if result.Token.AccessToken == "" || result.Token.Expiry.IsZero() {
		t.Fatalf("the login produced no dated access token: %+v", result.Token)
	}
	if result.Subject != "user-1" || result.Email != "dev@example.test" {
		t.Fatalf("identity claims: subject %q email %q", result.Subject, result.Email)
	}
	// The opener reported success, which says only that it started: the URL is
	// printed all the same, for the headless or SSH session where nothing shows.
	got := printed.String()
	if !strings.HasPrefix(got, "Opened the browser to log in.\nIf the browser does not open, visit: "+issuer.URL+"/authorize") ||
		strings.Count(got, "\n") != 2 {
		t.Fatalf("a login whose browser opened did not print the fallback URL line:\n%s", got)
	}
	for _, secret := range []string{result.Token.RefreshToken, result.Token.AccessToken} {
		if strings.Contains(printed.String(), secret) {
			t.Fatalf("token material leaked into the login output:\n%s", printed.String())
		}
	}
}

// TestBrowserLoginResolvesADisplayName proves the login turns whichever of the
// identity token's name claims an issuer discloses into one human-readable
// Result.Name, in the order a person actually recognises themselves by: the
// standard name claim first, given_name and family_name joined when name is
// absent, and the email claim — still more recognisable than a bare subject —
// when the issuer discloses no name at all (#168). ThunderID's identity token
// carries name, given_name, and family_name alongside email, so a login
// against it already knows more than the subject; this is what makes that
// knowledge available to whoami instead of being read and discarded.
func TestBrowserLoginResolvesADisplayName(t *testing.T) {
	for name, testCase := range map[string]struct {
		opts     fakeissuer.Options
		wantName string
	}{
		"the name claim wins outright, even over given_name and family_name": {
			opts: fakeissuer.Options{
				Audience: "reference-status", AllowAnyLoopbackPort: true,
				Name: "Ada Lovelace", GivenName: "Ada", FamilyName: "Lovelace",
			},
			wantName: "Ada Lovelace",
		},
		"given_name and family_name join when name is absent": {
			opts: fakeissuer.Options{
				Audience: "reference-status", AllowAnyLoopbackPort: true,
				GivenName: "Ada", FamilyName: "Lovelace",
			},
			wantName: "Ada Lovelace",
		},
		"email is the fallback when the issuer discloses no name claim at all": {
			opts:     fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true},
			wantName: "dev@example.test",
		},
	} {
		t.Run(name, func(t *testing.T) {
			issuer := fakeissuer.New(t, testCase.opts)
			printed := &recorder{}
			login := browserLogin(issuer, printed, func(authURL string) error {
				go visit(issuer, authURL)
				return nil
			})

			result, err := login.Run(testContext(t, 30*time.Second))
			if err != nil {
				t.Fatalf("login: %v", err)
			}
			if result.Name != testCase.wantName {
				t.Fatalf("result.Name = %q, want %q", result.Name, testCase.wantName)
			}
		})
	}
}

// TestLoginVerifiesThroughACertificateItCannotParse proves a key set is read
// for the keys in it and not for the certificates published beside them.
//
// WSO2 deployments — Asgardeo tenants and Identity Servers alike — publish
// signing certificates whose serial numbers are negative, which RFC 5280
// forbids and which Go's x509 parser has rejected since 1.23. go-jose parses
// x5c eagerly while unmarshalling a key set and fails the whole document when
// one certificate in it does not parse, so such a deployment leaves the shell
// with no readable keys and no login is possible at all. The signing key was
// never the problem: n and e describe it completely.
func TestLoginVerifiesThroughACertificateItCannotParse(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience:                  "reference-status",
		AllowAnyLoopbackPort:      true,
		NegativeSerialCertificate: true,
	})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go visit(issuer, authURL)
		return nil
	})

	result, err := login.Run(testContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("login refused an issuer whose signing keys are perfectly readable: %v", err)
	}
	if result.Token == nil || result.Token.RefreshToken == "" {
		t.Fatal("no refresh token issued")
	}
	if result.Subject != "user-1" {
		t.Fatalf("identity subject %q, want user-1", result.Subject)
	}
}

func TestLoginCompletesFromThePrintedURLWhenTheBrowserCannotOpen(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(string) error {
		return errors.New("this machine has no browser to open")
	})

	type outcome struct {
		result oauthflow.Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := login.Run(testContext(t, 30*time.Second))
		done <- outcome{result, err}
	}()

	// The user copies the printed URL into a browser on another machine.
	visit(issuer, printed.authorizationURL(t))

	got := <-done
	if got.err != nil {
		t.Fatalf("login driven from the printed URL: %v", got.err)
	}
	if got.result.Token == nil || got.result.Token.RefreshToken == "" {
		t.Fatal("the login completed without a refresh token")
	}
}

func TestThePrintedURLLineNamesTheProductItAuthorizes(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true})
	for _, tc := range []struct {
		label string
		want  string
	}{
		{label: "", want: "Open this URL to log in:\n"},
		{label: "apim", want: fmt.Sprintf("Open this URL to authorize the %q product at %s:\n", "apim", issuer.URL)},
	} {
		printed := &recorder{}
		login := browserLogin(issuer, printed, func(string) error { return errors.New("no browser") })
		login.Label = tc.label
		done := make(chan error, 1)
		go func() {
			_, err := login.Run(testContext(t, 30*time.Second))
			done <- err
		}()
		visit(issuer, printed.authorizationURL(t))
		if err := <-done; err != nil {
			t.Fatalf("label %q: login from the printed URL: %v", tc.label, err)
		}
		if got := printed.String(); !strings.HasPrefix(got, tc.want) {
			t.Fatalf("label %q: printed %q, want it to start with %q", tc.label, got, tc.want)
		}
	}
}

func TestStateMismatchDoesNotCompleteTheLogin(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go func() {
			// A genuine code delivered under another request's state: were the
			// state unchecked, this would log the shell in.
			code, callbackURL := interceptCode(t, issuer, authURL)
			visit(issuer, callbackURL+"?"+url.Values{
				"code": {code}, "state": {"not-the-state-this-login-sent"},
			}.Encode())
		}()
		return nil
	})

	result, err := login.Run(testContext(t, 2*time.Second))
	if err == nil {
		t.Fatal("a callback carrying the wrong state completed the login")
	}
	if result.Token != nil {
		t.Fatal("a callback carrying the wrong state produced a token")
	}
	_ = requireProblem(t, err, "auth.credential_unavailable")
}

func TestLoginSurvivesAStateMismatchAndCompletes(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status", AllowAnyLoopbackPort: true})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go func() {
			code, callbackURL := interceptCode(t, issuer, authURL)
			forged := url.Values{"code": {code}, "state": {"not-the-state-this-login-sent"}}
			visit(issuer, callbackURL+"?"+forged.Encode())

			authorization, err := url.Parse(authURL)
			if err != nil {
				return
			}
			honest := url.Values{"code": {code}, "state": {authorization.Query().Get("state")}}
			visit(issuer, callbackURL+"?"+honest.Encode())
		}()
		return nil
	})

	result, err := login.Run(testContext(t, 30*time.Second))
	if err != nil {
		t.Fatalf("the login did not survive a rejected callback: %v", err)
	}
	if result.Subject != "user-1" {
		t.Fatalf("unexpected subject %q", result.Subject)
	}
}

// TestLoginRefusesAnIdentityTokenWithoutTheNonce covers an issuer that does not
// echo the value binding the identity token to this request. The shell sends a
// nonce, so an identity token that omits it cannot be shown to belong to this
// login and is refused rather than trusted.
func TestLoginRefusesAnIdentityTokenWithoutTheNonce(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", AllowAnyLoopbackPort: true, OmitNonce: true,
	})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go visit(issuer, authURL)
		return nil
	})

	_, err := login.Run(testContext(t, 30*time.Second))
	if err == nil {
		t.Fatal("an identity token with no nonce was accepted")
	}
	_ = requireProblem(t, err, "auth.credential_unavailable")
}

func TestLoginRefusesAnIssuerWithoutS256(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", AllowAnyLoopbackPort: true, OmitS256: true,
	})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(string) error {
		t.Error("the login opened a browser against an issuer without S256")
		return nil
	})

	_, err := login.Run(testContext(t, 30*time.Second))
	if err == nil {
		t.Fatal("an issuer that does not advertise S256 was accepted")
	}
	_ = requireProblem(t, err, "auth.discovery_failed")
}

func TestLoginRefusesAnUnreachableIssuer(t *testing.T) {
	login := oauthflow.Login{
		Issuer:   "http://127.0.0.1:1",
		ClientID: "client-123",
		Out:      &recorder{},
		Ports:    []int{0},
		OpenBrowser: func(string) error {
			t.Error("the login opened a browser against an unreachable issuer")
			return nil
		},
	}

	_, err := login.Run(testContext(t, 30*time.Second))
	if err == nil {
		t.Fatal("an unreachable issuer was accepted")
	}
	_ = requireProblemIn(t, err, "auth.discovery_failed", problem.CategoryUnreachable)
}

func TestLoginDoesNotReportAMalformedIssuerAsUnreachable(t *testing.T) {
	login := oauthflow.Login{
		Issuer:   "http://127.0.0.1:1/%zz",
		ClientID: "client-123",
		Out:      &recorder{},
		Ports:    []int{0},
		OpenBrowser: func(string) error {
			t.Error("the login opened a browser against a malformed issuer")
			return nil
		},
	}

	_, err := login.Run(testContext(t, 30*time.Second))
	if err == nil {
		t.Fatal("a malformed issuer was accepted")
	}
	_ = requireProblem(t, err, "auth.discovery_failed")
}

func TestLoginRefusesWhenNoLoopbackPortIsFree(t *testing.T) {
	issuer := fakeissuer.New(t, fakeissuer.Options{Audience: "reference-status"})
	for _, port := range oauthflow.LoopbackPorts() {
		// A port this test cannot take is already busy, which is the condition
		// under test either way.
		listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			t.Cleanup(func() { _ = listener.Close() })
		}
	}
	printed := &recorder{}
	login := oauthflow.Login{
		Issuer:     issuer.URL,
		ClientID:   "client-123",
		HTTPClient: issuer.HTTPClient(),
		Out:        printed,
		OpenBrowser: func(string) error {
			t.Error("the login opened a browser with no callback port bound")
			return nil
		},
	}

	_, err := login.Run(testContext(t, 30*time.Second))
	if err == nil {
		t.Fatal("the login ran with every callback port busy")
	}
	refusal := requireProblem(t, err, "auth.discovery_failed")
	for _, port := range oauthflow.LoopbackPorts() {
		if !strings.Contains(refusal.Recovery, strconv.Itoa(port)) {
			t.Fatalf("the recovery does not name port %d: %s", port, refusal.Recovery)
		}
	}
}

func TestBrowserLoginAsksForTheScopesThatCarryAName(t *testing.T) {
	// An OpenID provider puts profile and email claims in an identity token
	// only when the authorization asked for the profile and email scopes.
	// Measured against ThunderID 2026-09-10: an authorization for "openid
	// system" mints an identity token carrying sub and nothing a person would
	// recognize, while "openid system profile email" adds name, given_name,
	// family_name and email. A login that asks for neither can resolve no
	// display name however carefully it reads the claims, so choreo whoami ends
	// up reporting the subject after all — which is exactly what shipped once,
	// because a fixture that minted those claims unconditionally hid it.
	issuer := fakeissuer.New(t, fakeissuer.Options{
		Audience: "reference-status", AllowAnyLoopbackPort: true,
		Name: "Ada Lovelace", ScopeGatedClaims: true,
	})
	printed := &recorder{}
	login := browserLogin(issuer, printed, func(authURL string) error {
		go visit(issuer, authURL)
		return nil
	})
	result, err := login.Run(context.Background())
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	if result.Name != "Ada Lovelace" {
		t.Fatalf("resolved name = %q, want the name the provider discloses under the profile scope", result.Name)
	}
	if result.Email != "dev@example.test" {
		t.Fatalf("resolved email = %q, want the email the provider discloses under the email scope", result.Email)
	}
}
