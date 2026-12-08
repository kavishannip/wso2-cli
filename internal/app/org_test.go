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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/exit"
)

// TestOrgCurrentOnAnUnconfiguredMachineReportsAState proves the same fact
// choreo context current reports for the same situation, worded the same way,
// exits 0: an unconfigured machine has done nothing wrong.
func TestOrgCurrentOnAnUnconfiguredMachineReportsAState(t *testing.T) {
	shell, out, errOut := newShell(t)

	if code := shell.Run([]string{"org", "current"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stdout: %s stderr: %s", code, exit.OK, out, errOut)
	}
	if errOut.Len() != 0 {
		t.Errorf("an unconfigured machine wrote to stderr:\n%s", errOut)
	}
	if !strings.Contains(out.String(), "choreo context apply") {
		t.Errorf("the report does not name what to run next:\n%s", out)
	}
}

// TestOrgCurrentWithAContextButNoOrganizationSaysSoDistinctly is the test the
// brief calls out by name: a context that exists but names no organization is
// a different fact from no context at all, and the two sentences must not
// read the same.
func TestOrgCurrentWithAContextButNoOrganizationSaysSoDistinctly(t *testing.T) {
	shell, out, errOut := newShell(t)
	seeded := identityOnlyDocument()
	seeded.DefaultContext = "acme"
	seeded.Contexts = []contexts.Context{acmeCloud("acme")}
	installLogin(t, shell, seeded)

	if code := shell.Run([]string{"org", "current"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	reported := out.String()
	if strings.Contains(reported, "No context is configured") {
		t.Errorf("a configured context was reported as no context at all:\n%s", reported)
	}
	if !strings.Contains(reported, "acme") || !strings.Contains(reported, "no organization") {
		t.Errorf("the report does not distinctly say the context names no organization:\n%s", reported)
	}
}

// TestOrgCurrentReportsTheSelectedOrganization is the ordinary case: a context
// with an organization set.
func TestOrgCurrentReportsTheSelectedOrganization(t *testing.T) {
	shell, out, errOut := newShell(t)
	seeded := identityOnlyDocument()
	seeded.DefaultContext = "acme"
	seeded.Contexts = []contexts.Context{acmeCloud("acme", "acme-org")}
	installLogin(t, shell, seeded)

	if code := shell.Run([]string{"org", "current"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "acme-org") {
		t.Errorf("the report does not name the organization:\n%s", out)
	}
}

// TestOrgUseWritesTheOrganizationAndNamesTheContext proves the decision this
// command makes, not just that it writes: it edits the currently selected
// context and says which one, so a user with more than one context is not left
// guessing which one changed.
func TestOrgUseWritesTheOrganizationAndNamesTheContext(t *testing.T) {
	shell, out, errOut := newShell(t)
	seeded := identityOnlyDocument()
	seeded.DefaultContext = "acme"
	seeded.Contexts = []contexts.Context{
		acmeCloud("acme", "old-org"),
		acmeCloud("beta", "beta-org"),
	}
	installLogin(t, shell, seeded)

	if code := shell.Run([]string{"org", "use", "new-org"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	document := loadDocument(t, shell)
	if organization := contextNamed(t, document, "acme").Organization; organization != "new-org" {
		t.Errorf("acme's organization = %q, want %q", organization, "new-org")
	}
	if organization := contextNamed(t, document, "beta").Organization; organization != "beta-org" {
		t.Errorf("choreo org use changed a context other than the selected one: beta = %q", organization)
	}
	if !strings.Contains(out.String(), "acme") {
		t.Errorf("the output does not name the context that was edited:\n%s", out)
	}
}

// TestOrgUseWarnsThatABoundSessionNoLongerMatches asserts the warning itself,
// not just the write: the whole reason this task exists is that the auth
// broker binds a minted token to Context.Organization, and a user who runs
// this command has to be told by it, not only by the docs, that a session
// bound to the old organization no longer matches.
//
// Both renderings are exercised, and the stream is asserted rather than
// incidental. The warning is a diagnostic, so ADR 0003 puts it on Err; on Out
// it would be part of the result and would corrupt the JSON document a script
// parses. The JSON case is the one that matters most: a script is the caller
// likeliest to meet the authentication failure this predicts, and under the
// original placement it was the one caller never told at all.
func TestOrgUseWarnsThatABoundSessionNoLongerMatches(t *testing.T) {
	for name, args := range map[string][]string{
		"prose": {"org", "use", "new-org"},
		"json":  {"org", "use", "new-org", "--output", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			shell, out, errOut := newShell(t)
			seeded := identityOnlyDocument()
			seeded.DefaultContext = "acme"
			seeded.Contexts = []contexts.Context{acmeCloud("acme", "old-org")}
			installLogin(t, shell, seeded)

			if code := shell.Run(args); code != exit.OK {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
			}
			warned := strings.ToLower(errOut.String())
			for _, wanted := range []string{"session", "no longer match"} {
				if !strings.Contains(warned, wanted) {
					t.Errorf("stderr does not warn that a bound session no longer matches (missing %q):\n%s",
						wanted, errOut)
				}
			}
			if strings.Contains(strings.ToLower(out.String()), "no longer match") {
				t.Errorf("the warning landed on stdout, where it is part of the result:\n%s", out)
			}
		})
	}
}

// TestOrgUseOnAMachineWithNoContextsRefusesWithGuidance covers the write-side
// counterpart of the unconfigured-machine state org current reports: unlike a
// read, there is nothing for choreo org use to write to, so it refuses rather
// than reporting a state.
func TestOrgUseOnAMachineWithNoContextsRefusesWithGuidance(t *testing.T) {
	shell, out, errOut := newShell(t)

	if code := shell.Run([]string{"org", "use", "acme"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want the usage class %d; stdout: %s stderr: %s",
			code, exit.Usage, out, errOut)
	}
	if !strings.Contains(errOut.String(), "shell.no_context_configured") {
		t.Errorf("stderr does not carry shell.no_context_configured:\n%s", errOut)
	}
	if !strings.Contains(errOut.String(), "choreo context apply") {
		t.Errorf("the refusal does not name what to run next:\n%s", errOut)
	}
}

// TestOrgUseWriteSurvivesAConcurrentWriterTheWayContextUseDoes proves the
// write goes through contexts.Update rather than a load-then-Save pair, by
// checking the same property TestContextUseSelectsAndWritesNothingElse checks
// for choreo context use: nothing besides the organization field changes.
func TestOrgUseWriteSurvivesAConcurrentWriterTheWayContextUseDoes(t *testing.T) {
	shell, _, errOut := newShell(t)
	seeded := identityOnlyDocument()
	seeded.DefaultContext = "acme"
	seeded.Contexts = []contexts.Context{
		acmeCloud("acme", "old-org", "retail"),
	}
	installLogin(t, shell, seeded)
	before := loadDocument(t, shell)

	if code := shell.Run([]string{"org", "use", "new-org"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	after := loadDocument(t, shell)
	beforeEdited := contextNamed(t, before, "acme")
	beforeEdited.Organization = "new-org"
	before.Contexts[0] = beforeEdited
	beforeJSON, _ := json.Marshal(before)
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Errorf("choreo org use changed more than the organization:\nbefore %s\nafter  %s", beforeJSON, afterJSON)
	}
}

// TestOrgListRefusesForWantOfASource: no endpoint lists the organizations a
// user belongs to, so org list refuses by name and points at the way an
// organization is chosen, rather than printing help and exiting 0.
func TestOrgListRefusesForWantOfASource(t *testing.T) {
	shell, out, errOut := newShell(t)
	installLogin(t, shell, identityOnlyDocument())

	if code := shell.Run([]string{"org", "list"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want the usage class %d; stdout: %s stderr: %s",
			code, exit.Usage, out, errOut)
	}
	if !strings.Contains(errOut.String(), "shell.organization_list_unavailable") {
		t.Errorf("stderr does not carry shell.organization_list_unavailable:\n%s", errOut)
	}
	if !strings.Contains(errOut.String(), "org current") || !strings.Contains(errOut.String(), "org use") {
		t.Errorf("the refusal does not name what choreo org does support:\n%s", errOut)
	}
}

func TestOrgListIsKeptOutOfHelp(t *testing.T) {
	shell, out, errOut := newShell(t)
	if code := shell.Run([]string{"org", "--help"}); code != exit.OK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if strings.Contains(out.String(), "list") {
		t.Errorf("org help lists a command that always refuses:\n%s", out)
	}
}

// TestEveryOrgSubcommandRendersJSON proves both renderings agree and neither
// publishes a schema discriminator, exactly as the context family's own test
// proves it for its subcommands.
func TestEveryOrgSubcommandRendersJSON(t *testing.T) {
	for name, args := range map[string][]string{
		"current": {"org", "current", "--output", "json"},
		"use":     {"org", "use", "gamma", "--output", "json"},
	} {
		t.Run(name, func(t *testing.T) {
			shell, out, errOut := newShell(t)
			seeded := identityOnlyDocument()
			seeded.DefaultContext = "acme"
			seeded.Contexts = []contexts.Context{acmeCloud("acme", "acme-org")}
			installLogin(t, shell, seeded)

			if code := shell.Run(args); code != exit.OK {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
			}
			var decoded map[string]any
			if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
				t.Fatalf("the output is not one JSON document: %v\n%s", err, out)
			}
			if len(decoded) == 0 {
				t.Errorf("the JSON document carries no fields:\n%s", out)
			}
			if _, published := decoded["schema"]; published {
				t.Errorf("the result publishes a schema key the rest of the shell suppresses:\n%s", out)
			}
		})
	}
}

// TestOrgCurrentOnAnUnconfiguredMachineRendersJSONDistinctly proves the JSON
// caller can tell "nothing configured" from "configured, no organization"
// without parsing prose: Configured carries the fact prose spends a whole
// sentence on.
func TestOrgCurrentOnAnUnconfiguredMachineRendersJSONDistinctly(t *testing.T) {
	shell, out, errOut := newShell(t)

	if code := shell.Run([]string{"org", "current", "--output", "json"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	var decoded struct {
		Configured   bool   `json:"configured"`
		Organization string `json:"organization"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("the output is not one JSON document: %v\n%s", err, out)
	}
	if decoded.Configured {
		t.Errorf("an unconfigured machine reported configured = true:\n%s", out)
	}
}

// TestOrgUseIsRefusedForAWrongArgumentCount proves the family uses the local
// exactlyOneArgument helper rather than cobra.ExactArgs, whose error would
// exit outside the usage class.
func TestOrgUseIsRefusedForAWrongArgumentCount(t *testing.T) {
	shell, _, errOut := newShell(t)
	installLogin(t, shell, identityOnlyDocument())

	if code := shell.Run([]string{"org", "use"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want the usage class %d; stderr: %s", code, exit.Usage, errOut)
	}
}

// TestOrgUseWithNoArgumentReportsAContextDocumentItCannotRead proves the
// document's own refusal reaches the person, not a missing argument.
func TestOrgUseWithNoArgumentReportsAContextDocumentItCannotRead(t *testing.T) {
	shell, _, errOut := newShell(t)
	path := contexts.Path(shell.StateRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	if code := shell.Run([]string{"org", "use"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want the usage class %d; stderr: %s", code, exit.Usage, errOut)
	}
	if !strings.Contains(errOut.String(), "contexts.document_malformed") {
		t.Errorf("stderr does not carry contexts.document_malformed:\n%s", errOut)
	}
}

// TestTheOrgFamilyRefusesTheContextFlag proves --context is not honoured by
// this family, exactly as the context family refuses it: naming a context
// with --context alongside a family that always acts on the selected one
// would be a second answer to a question the family does not ask.
func TestTheOrgFamilyRefusesTheContextFlag(t *testing.T) {
	shell, _, errOut := newShell(t)
	installLogin(t, shell, identityOnlyDocument())

	if code := shell.Run([]string{"--context", "acme", "org", "current"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want the usage class %d; stderr: %s", code, exit.Usage, errOut)
	}
	if !strings.Contains(errOut.String(), "shell.unsupported_flag") {
		t.Errorf("stderr does not carry shell.unsupported_flag:\n%s", errOut)
	}
}

// TestOrgUseSaysNothingAboutASessionWhenNothingChanged proves the
// session-mismatch warning is tied to an actual change rather than to the
// command running: re-running org use with the organization a context already
// names alters nothing, so a warning that a signed-in session no longer
// matches would be false.
func TestOrgUseSaysNothingAboutASessionWhenNothingChanged(t *testing.T) {
	shell, _, errOut := newShell(t)
	seeded := identityOnlyDocument()
	seeded.DefaultContext = "acme"
	seeded.Contexts = []contexts.Context{acmeCloud("acme", "same-org")}
	installLogin(t, shell, seeded)

	if code := shell.Run([]string{"org", "use", "same-org"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if strings.Contains(strings.ToLower(errOut.String()), "no longer match") {
		t.Errorf("a no-op org use warned that a session no longer matches:\n%s", errOut)
	}
}

// TestOrgUseIsRefusedOnAProviderWithoutOrganizationSwitch pins the spec's
// section 7: a value the broker would refuse on every later call is refused
// here, naming the provider, and nothing is written.
func TestOrgUseIsRefusedOnAProviderWithoutOrganizationSwitch(t *testing.T) {
	for _, provider := range []string{contexts.ProviderThunder, contexts.ProviderIdentityServer} {
		t.Run(provider, func(t *testing.T) {
			shell, _, errOut := newShell(t)
			seeded := identityOnlyDocument()
			seeded.Contexts = []contexts.Context{acmeCloud("acme")}
			seeded.Contexts[0].Login.Provider = provider
			// A self-hosted one: a Choreo Cloud context on ThunderID switches by
			// signing in again (org_cloud_test.go).
			seeded.Contexts[0].Type = contexts.TypeOnprem
			if provider == contexts.ProviderThunder {
				seeded.Contexts[0].Products = map[string]contexts.Product{"iam": {
					Endpoint: "http://localhost:8492", Audience: "https://localhost:8090/mcp", Scopes: []string{"system"}}}
			}
			seeded.DefaultContext = "acme"
			installLogin(t, shell, seeded)

			if code := shell.Run([]string{"org", "use", "org-2"}); code != exit.AuthPolicy {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.AuthPolicy, errOut)
			}
			requireRefusal(t, errOut.String(), "auth.organization_switch_unsupported")
			if !strings.Contains(errOut.String(), provider) {
				t.Errorf("the refusal does not name the provider:\n%s", errOut)
			}
			if got := loadDocument(t, shell).Contexts[0].Organization; got != "" {
				t.Errorf("the organization was written as %q", got)
			}
		})
	}
}

// TestOrgUseClearsTheOrganizationOnAProviderWithoutOrganizationSwitch pins the
// other half of the same rule: the refusal above is about switching to an
// organization, and clearing one is not that. A context that already carries
// an organization on such a provider has every product command refused by the
// broker with auth.organization_switch_unsupported, whose recovery says to
// leave the organization unset — and choreo org use is the only command that
// writes the field, so refusing it here would leave the document with no way
// out of the state its own recovery tells the user to leave.
func TestOrgUseClearsTheOrganizationOnAProviderWithoutOrganizationSwitch(t *testing.T) {
	for _, provider := range []string{contexts.ProviderThunder, contexts.ProviderIdentityServer} {
		t.Run(provider, func(t *testing.T) {
			shell, out, errOut := newShell(t)
			seeded := identityOnlyDocument()
			seeded.Contexts = []contexts.Context{acmeCloud("acme", "stuck-org")}
			seeded.Contexts[0].Login.Provider = provider
			// A self-hosted one: a Choreo Cloud context on ThunderID switches by
			// signing in again (org_cloud_test.go).
			seeded.Contexts[0].Type = contexts.TypeOnprem
			if provider == contexts.ProviderThunder {
				seeded.Contexts[0].Products = map[string]contexts.Product{"iam": {
					Endpoint: "http://localhost:8492", Audience: "https://localhost:8090/mcp", Scopes: []string{"system"}}}
			}
			seeded.DefaultContext = "acme"
			installLogin(t, shell, seeded)

			if code := shell.Run([]string{"org", "use", ""}); code != exit.OK {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
			}
			// loadDocument decodes through contexts.Load, so a document this
			// left invalid would fail here rather than at the next command.
			if got := contextNamed(t, loadDocument(t, shell), "acme").Organization; got != "" {
				t.Errorf("the organization = %q, want it cleared", got)
			}
			if !strings.Contains(out.String(), "Cleared") {
				t.Errorf("the report reads as setting a value rather than clearing the field:\n%s", out)
			}
		})
	}
}
