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

// Confirming before choreo product remove and choreo product update --all destroy
// anything (#112 §7). These tests drive the shell in-process rather than
// through the built binary, which is the whole reason Shell grew a reader
// (#86): a piped-stdin refusal is proved against the real, unmodified
// process standard input (nil Reader, the ordinary case for a Shell built
// directly), and an answered prompt is proved by injecting a reader that is
// not that descriptor, which is the only way this process can hand a
// confirmation an answer without a real terminal to type it at.
package app_test

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wso2/wso2-cli/internal/app"
	"github.com/wso2/wso2-cli/internal/catalog"
	"github.com/wso2/wso2-cli/internal/exit"
	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/internal/modules/fixture"
)

// newModuleShell is a shell with CHOREO_NO_INPUT neutralized, so a developer's
// own environment cannot decide what a test proves.
func newModuleShell(t *testing.T) (app.Shell, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	t.Setenv("CHOREO_NO_INPUT", "")
	return newShell(t)
}

// failIfReadReader fails the test the moment anything reads from it. It
// proves a code path never reaches the point of asking a question, rather
// than reaching it and getting an answer that happens not to matter.
type failIfReadReader struct{ t *testing.T }

func (r failIfReadReader) Read([]byte) (int, error) {
	r.t.Fatal("the shell read from standard input when it should have refused before asking")
	return 0, io.EOF
}

// installedNamespace reports whether one namespace has anything in the
// shell's managed module store.
func installedNamespace(t *testing.T, shell app.Shell, namespace string) bool {
	t.Helper()
	store := modules.NewStore(storeRoot(shell))
	installed, err := store.Installed(namespace)
	if err != nil {
		t.Fatalf("Store.Installed(%q) returned %v", namespace, err)
	}
	return installed
}

// pinModule writes a version policy pinning a namespace at an exact version,
// the same fact installer.Update reads to decide a module is held rather
// than movable.
func pinModule(t *testing.T, shell app.Shell, namespace, version string) {
	t.Helper()
	store := modules.NewStore(storeRoot(shell))
	policy := modules.Policy{
		SchemaVersion: modules.PolicySchemaVersion,
		Namespace:     namespace,
		PinnedVersion: version,
	}
	data, err := policy.Encode()
	if err != nil {
		t.Fatalf("Policy.Encode returned %v", err)
	}
	if err := os.WriteFile(store.PolicyPath(namespace), data, 0o600); err != nil {
		t.Fatalf("writing the version policy returned %v", err)
	}
}

// TestModuleRemoveRefusesToPromptOnPipedStdin pins the trap this task names
// directly: a confirmation that reads when it should not is worse than no
// confirmation. No reader is injected, so this Shell reads the real test
// process's own standard input, which `go test` connects to /dev/null — not
// a terminal, so mayPrompt (prompt.go) must refuse before anything is read.
//
// Deleting the terminal check in mayPrompt is the mutant this is written
// against: the code would then fall through to confirm(), which scans
// /dev/null, gets EOF immediately, reads that as "no", and the module would
// still survive — but the exit code and problem code would change from this
// test's 64/shell.non_interactive to 0 with a "cancelled" message on Out
// instead of Err, and this test asserts both.
func TestModuleRemoveRefusesToPromptOnPipedStdin(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})

	if code := shell.Run([]string{"module", "remove", "reference"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.non_interactive")
	if !strings.Contains(errOut.String(), "standard input is not a terminal") {
		t.Errorf("the refusal does not name standard input:\n%s", errOut)
	}
	// The terminal is the way out only here, where no control asked for
	// non-interactive operation. See TestModuleRemoveRefusalNamesTheControl
	// ThatFired for the cases where offering it would be unactionable advice.
	if !strings.Contains(errOut.String(), "run this where standard input is a terminal") {
		t.Errorf("the recovery does not offer the terminal, the way out that applies here:\n%s", errOut)
	}
	if !installedNamespace(t, shell, "reference") {
		t.Error("the module was removed despite the refusal")
	}
	if out.String() != "" {
		t.Errorf("a refused removal wrote to standard output:\n%s", out)
	}
}

// TestModuleRemoveRefusalNamesTheControlThatFired covers CHOREO_NO_INPUT and
// --no-input, and that the flag is named in preference to the variable when
// both are set — the flag is on the command line in front of the reader, the
// variable can have been set in a shell profile months ago.
//
// The recovery is asserted as well, in both directions. mayPrompt consults
// these two controls before the terminal check, so telling a caller who set
// one of them to "run this where standard input is a terminal" advises a
// change that would not alter the outcome — and CI, where they are set
// deliberately, is where this refusal is most often read. The negative
// assertion is the load-bearing half: a recovery that lists every way out
// would satisfy wantRecovery alone.
func TestModuleRemoveRefusalNamesTheControlThatFired(t *testing.T) {
	for _, testCase := range []struct {
		name         string
		args         []string
		env          string
		want         string
		wantRecovery string
	}{
		{"the flag", []string{"--no-input"}, "", "--no-input", "drop --no-input"},
		{"the environment variable", nil, "1", "CHOREO_NO_INPUT", "unset CHOREO_NO_INPUT"},
		{"both set, the flag wins", []string{"--no-input"}, "1", "--no-input", "drop --no-input"},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			shell, out, errOut := newModuleShell(t)
			installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
			if testCase.env != "" {
				t.Setenv("CHOREO_NO_INPUT", testCase.env)
			}
			// Injected on purpose: if the wrong control were consulted first,
			// a read here would prove it by failing the test rather than by a
			// silently wrong message.
			shell.Reader = failIfReadReader{t}

			args := append([]string{"module", "remove", "reference"}, testCase.args...)
			if code := shell.Run(args); code != exit.Usage {
				t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
			}
			requireRefusal(t, errOut.String(), "shell.non_interactive")
			if !strings.Contains(errOut.String(), testCase.want) {
				t.Errorf("the refusal does not name %s:\n%s", testCase.want, errOut)
			}
			if !strings.Contains(errOut.String(), testCase.wantRecovery) {
				t.Errorf("the recovery does not offer %q, the one way out that applies:\n%s",
					testCase.wantRecovery, errOut)
			}
			if strings.Contains(errOut.String(), "standard input is a terminal") {
				t.Errorf("the recovery advises a terminal, which %s makes irrelevant:\n%s",
					testCase.want, errOut)
			}
			if !installedNamespace(t, shell, "reference") {
				t.Error("the module was removed despite the refusal")
			}
			if out.String() != "" {
				t.Errorf("a refused removal wrote to standard output:\n%s", out)
			}
		})
	}
}

// TestModuleRemoveYesSkipsThePromptAndRemoves proves --yes never has to ask.
func TestModuleRemoveYesSkipsThePromptAndRemoves(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	// A reader that fails the test if read: --yes must never reach confirm().
	shell.Reader = failIfReadReader{t}

	if code := shell.Run([]string{"module", "remove", "reference", "--yes"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "Removed the reference product") {
		t.Errorf("stdout does not report the removal:\n%s", out)
	}
	if installedNamespace(t, shell, "reference") {
		t.Error("--yes did not remove the module")
	}
}

// TestModuleRemoveDryRunRemovesNothing asserts against the state root itself,
// not just the rendered output: a dry run that quietly still removed
// something would still print a plausible-looking preview.
func TestModuleRemoveDryRunRemovesNothing(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}

	if code := shell.Run([]string{"module", "remove", "reference", "--dry-run"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference") {
		t.Errorf("stdout does not name the module the run would remove:\n%s", out)
	}
	if !installedNamespace(t, shell, "reference") {
		t.Error("--dry-run removed the module")
	}
}

// TestModuleRemoveRefusesYesAndDryRunTogether pins the choice this task left
// open: asked to both skip the prompt and skip acting, the command refuses as
// a usage error rather than picking one silently.
func TestModuleRemoveRefusesYesAndDryRunTogether(t *testing.T) {
	shell, _, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}

	code := shell.Run([]string{"module", "remove", "reference", "--yes", "--dry-run"})
	if code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.conflicting_arguments")
	if !installedNamespace(t, shell, "reference") {
		t.Error("a refused invocation removed the module")
	}
}

// TestModuleRemoveAnsweringNoLeavesTheModuleInstalled reaches the actual
// prompt by injecting a reader (#86, prompt.go): this is what
// Shell.Reader exists for, since the real test process's own stdin can never
// be made to look like a terminal.
func TestModuleRemoveAnsweringNoLeavesTheModuleInstalled(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = strings.NewReader("no\n")

	if code := shell.Run([]string{"module", "remove", "reference"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "cancelled") {
		t.Errorf("stdout does not report the cancellation:\n%s", out)
	}
	if !strings.Contains(errOut.String(), "Remove the reference product?") {
		t.Errorf("stderr does not carry the prompt itself:\n%s", errOut)
	}
	if !installedNamespace(t, shell, "reference") {
		t.Error("answering no removed the module")
	}
}

// TestModuleRemoveOnAModuleThatIsNotInstalledDoesNotPromptFirst is the
// ordering this task asked to be stated and pinned: the store is asked
// whether the namespace is installed before anything about confirmation
// runs, so a typo never gets as far as a prompt asking to confirm deleting
// something that was never there.
func TestModuleRemoveOnAModuleThatIsNotInstalledDoesNotPromptFirst(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	// Nothing is installed. A reader that fails the test the moment it is
	// read proves the not-installed refusal returns before any prompt would
	// have consulted it.
	shell.Reader = failIfReadReader{t}

	if code := shell.Run([]string{"module", "remove", "reference"}); code != exit.NotFound {
		t.Fatalf("exit code = %d, want %d (not found); stderr: %s", code, exit.NotFound, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.module_not_installed")
	if out.String() != "" {
		t.Errorf("a refused removal wrote to standard output:\n%s", out)
	}
}

// emptyCatalog is an index publishing nothing. choreo product list asks the
// catalog even when nothing is installed, so a test that runs it for some
// other reason serves this rather than reaching the published catalog.
const emptyCatalog = `{"schemaVersion":1,"modules":[]}`

// catalogServing starts an origin that answers index.json with the given
// body and points the shell environment at it for the duration of the test.
func catalogServing(t *testing.T, body string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/"+catalog.IndexPath {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	t.Setenv(catalog.OriginEnvVar, server.URL)
}

// TestModuleUpdateAllRefusesToPromptOnPipedStdin is update's half of the same
// trap remove is proved against: choreo product update --all is the form #112
// §7 names as acting immediately today. An unpinned module is installed so
// NothingWouldMove (F6, fix round 1) does not skip the confirmation this test
// is proving: without something that might move, there would be nothing to
// refuse permission for.
func TestModuleUpdateAllRefusesToPromptOnPipedStdin(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	// And the catalog publishes a newer version, so the run would move
	// something: one that would move nothing has nothing to confirm (#217).
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.non_interactive")
	if !strings.Contains(errOut.String(), "standard input is not a terminal") {
		t.Errorf("the refusal does not name standard input:\n%s", errOut)
	}
	if strings.Contains(errOut.String(), "installed module") ||
		!strings.Contains(errOut.String(), "installed product") {
		t.Errorf("the refusal does not describe the product scope:\n%s", errOut)
	}
	if out.String() != "" {
		t.Errorf("a refused update wrote to standard output:\n%s", out)
	}
}

// TestModuleUpdateAllSkipsThePromptWhenEverythingIsCurrent is #217: a run that
// the catalog says would move nothing has nothing to confirm, so it reports
// that and exits 0 on the same piped standard input the test above refuses on.
func TestModuleUpdateAllSkipsThePromptWhenEverythingIsCurrent(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.1.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference is current at v0.1.0.") {
		t.Errorf("stdout does not report the product as current:\n%s", out)
	}
}

// TestModuleUpdateAllReportsTheCatalogReadItSkippedThePromptOn pins that the
// run which skips the prompt is decided by one catalog read: a version
// published after that read must not be installed by a run that never asked.
func TestModuleUpdateAllReportsTheCatalogReadItSkippedThePromptOn(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := "0.1.0"
		if requests.Add(1) > 1 {
			version = "0.2.0"
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schemaVersion":1,"modules":[` +
			`{"namespace":"reference","path":"reference","channels":` +
			`[{"channel":"stable","version":"` + version + `"}]}]}`))
	}))
	t.Cleanup(server.Close)
	t.Setenv(catalog.OriginEnvVar, server.URL)

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("catalog requests = %d, want 1", got)
	}
	if !strings.Contains(out.String(), "reference is current at v0.1.0.") {
		t.Errorf("stdout does not report the product as current:\n%s", out)
	}
}

// TestModuleUpdateAllSkipsThePromptWhenNothingIsInstalled is F6 from the
// first fix round: asking permission to do nothing trains a person to answer
// without reading. With nothing installed, NothingWouldMove is true from
// local state alone, so this reaches success without ever consulting
// mayPrompt — proved by leaving standard input exactly as piped as the test
// above, which would otherwise refuse.
func TestModuleUpdateAllSkipsThePromptWhenNothingIsInstalled(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	shell.Reader = failIfReadReader{t}

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "No products are installed.") {
		t.Errorf("stdout = %q, want the no-products report", out.String())
	}
}

// TestModuleUpdateAllSkipsThePromptWhenEveryInstalledModuleIsPinned is F6's
// other network-free case: every installed module pinned is, like nothing
// installed, knowable without asking the catalog anything, so this also
// reaches success on piped standard input without prompting. Executing the
// (no-op, since everything is pinned) run afterward still needs a catalog
// origin, since Update fetches the index once it has anything selected.
func TestModuleUpdateAllSkipsThePromptWhenEveryInstalledModuleIsPinned(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	pinModule(t, shell, "reference", "0.1.0")
	shell.Reader = failIfReadReader{t}
	catalogServing(t, emptyCatalog)

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference is pinned to v0.1.0 and was not updated.") {
		t.Errorf("stdout does not report the pin:\n%s", out)
	}
}

// TestModuleUpdateAllYesSkipsThePrompt proves --yes reaches the real update
// path rather than being refused, using an empty inventory so the run needs
// no catalog at all — install.Update returns before any request when nothing
// is installed, so this is a network-free proof that the prompt, not the
// update itself, is what --yes bypassed.
func TestModuleUpdateAllYesSkipsThePrompt(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	shell.Reader = failIfReadReader{t}

	if code := shell.Run([]string{"product", "update", "--all", "--yes"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "No products are installed.") {
		t.Errorf("stdout = %q, want the no-products report", out.String())
	}
}

// TestModuleUpdateAllRefusesYesAndDryRunTogether mirrors remove's pinned
// choice: the same conflict is refused the same way on both commands, which
// is what "one shared answer" for a usage conflict is supposed to mean.
func TestModuleUpdateAllRefusesYesAndDryRunTogether(t *testing.T) {
	shell, _, errOut := newModuleShell(t)
	shell.Reader = failIfReadReader{t}

	code := shell.Run([]string{"product", "update", "--all", "--yes", "--dry-run"})
	if code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.conflicting_arguments")
}

// TestModuleUpdateAllAnsweringNoChangesNothing reaches the prompt the same
// way the remove test does: by injecting a reader, since confirm() returns
// before installer.Update ever runs, this needs no catalog origin either.
func TestModuleUpdateAllAnsweringNoChangesNothing(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = strings.NewReader("no\n")
	// An update is pending, because a run that would move nothing no longer
	// asks (#217) and there would be no prompt to answer no to.
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "cancelled") {
		t.Errorf("stdout does not report the cancellation:\n%s", out)
	}
	if strings.Contains(errOut.String(), "installed module") ||
		!strings.Contains(errOut.String(), "installed product") {
		t.Errorf("the prompt does not describe the product scope:\n%s", errOut)
	}
	active, err := modules.NewStore(storeRoot(shell)).ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Errorf("the active version is %s, want the untouched 0.1.0", active.Version)
	}
}

// TestModuleUpdateAllDryRunReportsWithoutChanging exercises --dry-run against
// a real catalog response and a module the index reports no newer version
// for, asserting against the store, not just the message, that nothing moved.
func TestModuleUpdateAllDryRunReportsWithoutChanging(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	// The channel publishes the version already installed, so this is a
	// genuinely current module, not #135's unpublished one: an empty catalog
	// here would say nothing about currency at all.
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.1.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all", "--dry-run"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference is already current at v0.1.0") {
		t.Errorf("stdout does not report the plan:\n%s", out)
	}
	active, err := modules.NewStore(storeRoot(shell)).ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Errorf("the active version is %s, want the untouched 0.1.0", active.Version)
	}
}

// TestModuleUpdateAllReportsAModuleTheCatalogDoesNotPublish is the
// command-level regression guard for #135: an empty catalog is exactly what a
// withdrawn, renamed, or channel-moved module looks like, and this asserts
// both the report and, per D2, that the exit status stays exit.OK. Without
// this, only the unit-level nil-error assertion in module_internal_test.go
// protects that exit-status decision, which a future refactor of the caller
// would not catch.
func TestModuleUpdateAllReportsAModuleTheCatalogDoesNotPublish(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	catalogServing(t, emptyCatalog)

	if code := shell.Run([]string{"product", "update", "--all", "--yes"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "The catalog publishes no version of reference on the stable channel") {
		t.Errorf("stdout does not report the unpublished module:\n%s", out)
	}
}

// TestModuleUpdateAllDryRunReportsAPinnedModuleWithoutChanging exercises
// dryRunUpdateLine's Pinned branch, which mirrors updateOne's own Pinned
// branch: a held module is reported as held, never as a candidate to move.
func TestModuleUpdateAllDryRunReportsAPinnedModuleWithoutChanging(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	pinModule(t, shell, "reference", "0.1.0")
	shell.Reader = failIfReadReader{t}
	// A newer stable version is published, so a mutant that dropped the
	// Pinned check ahead of the Update check would report this as movable
	// instead of held.
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all", "--dry-run"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference is pinned to v0.1.0 and would not be updated.") {
		t.Errorf("stdout does not report the pin:\n%s", out)
	}
	active, err := modules.NewStore(storeRoot(shell)).ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Errorf("the active version is %s, want the untouched 0.1.0", active.Version)
	}
}

// TestModuleUpdateAllDryRunReportsAnAvailableUpdateWithoutChanging exercises
// dryRunUpdateLine's Update branch — the entire point of a dry run, saying
// what WOULD change — and proves it changes nothing itself.
func TestModuleUpdateAllDryRunReportsAnAvailableUpdateWithoutChanging(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "--all", "--dry-run"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference would be updated from v0.1.0 to v0.2.0.") {
		t.Errorf("stdout does not report the available update:\n%s", out)
	}
	active, err := modules.NewStore(storeRoot(shell)).ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Errorf("--dry-run changed the active version to %s", active.Version)
	}
}

// TestModuleUpdateNamedModuleDryRunReportsWithoutChanging covers --dry-run on
// a named target, which reportUpdatePlan accepts regardless of scope even
// though the confirmation gate itself only guards --all.
func TestModuleUpdateNamedModuleDryRunReportsWithoutChanging(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "reference", "--dry-run"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference would be updated from v0.1.0 to v0.2.0.") {
		t.Errorf("stdout does not report the plan:\n%s", out)
	}
	active, err := modules.NewStore(storeRoot(shell)).ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Errorf("--dry-run changed the active version to %s", active.Version)
	}
}

// TestModuleUpdateOfOneNamedModuleNeedsNoConfirmation pins the scope judgment
// call this task left open: #112 §7 names choreo product update --all as the
// form that acts immediately, not a named update, which is already as
// explicit an intent as this shell asks anywhere else (the same intent a
// single choreo product remove <product> already carries). No reader is
// injected and no answer is possible, so this also proves the confirmation
// gate is not consulted for a named target: a real (non-failing) reader
// would be needed if it were.
// TestModuleUpdateUnknownFlagRecoveryNamesTheAcceptedFlags is F4 from the
// first fix round: a user who mistypes one of update's own new flags used to
// get a recovery message that did not mention it, since the recovery text
// predated --yes, --dry-run, and --no-input.
func TestModuleUpdateUnknownFlagRecoveryNamesTheAcceptedFlags(t *testing.T) {
	shell, _, errOut := newModuleShell(t)

	if code := shell.Run([]string{"product", "update", "--all", "--bogus"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.unknown_flag")
	for _, want := range []string{"--yes", "--dry-run", "--no-input"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("the recovery does not name %s:\n%s", want, errOut)
		}
	}
}

// TestProductUpdateRejectsSeveralNamedProducts holds the public command to
// its two deliberate scopes: one named product, or every installed product.
// Accepting several names would create a third, partly bounded scope whose
// confirmation and partial-failure semantics are not part of the command.
func TestProductUpdateRejectsSeveralNamedProducts(t *testing.T) {
	shell, out, errOut := newModuleShell(t)

	if code := shell.Run([]string{"product", "update", "api", "identity", "choreo"}); code != exit.Usage {
		t.Fatalf("exit code = %d, want %d (usage); stderr: %s", code, exit.Usage, errOut)
	}
	requireRefusal(t, errOut.String(), "shell.unexpected_argument")
	if !strings.Contains(errOut.String(), "choreo product update takes one argument, got 3") {
		t.Errorf("the refusal does not report the command path and argument count:\n%s", errOut)
	}
	if !strings.Contains(errOut.String(), "choreo product update <product>") ||
		!strings.Contains(errOut.String(), "choreo product update --all") {
		t.Errorf("the refusal does not name the two accepted forms:\n%s", errOut)
	}
	if out.String() != "" {
		t.Errorf("a refused update wrote to standard output:\n%s", out)
	}
}

// TestProductUpdateHelpCallsItsTargetsProducts enforces ADR 0015 at the
// command interface. Module remains the contributor-facing implementation
// term, but a user installs and updates products.
func TestProductUpdateHelpCallsItsTargetsProducts(t *testing.T) {
	shell, out, errOut := newModuleShell(t)

	if code := shell.Run([]string{"product", "update", "--help"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if strings.Contains(out.String(), "installed module") {
		t.Fatalf("product update help exposes the contributor term module:\n%s", out)
	}
	if !strings.Contains(out.String(), "Update every installed product that is not pinned.") {
		t.Fatalf("product update help does not describe products:\n%s", out)
	}
}

func TestModuleUpdateOfOneNamedModuleNeedsNoConfirmation(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	// The channel publishes the version already installed, so this is a
	// genuinely current module, not #135's unpublished one: an empty catalog
	// here would say nothing about currency at all.
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.1.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "reference"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference is current at v0.1.0") {
		t.Errorf("stdout does not report the outcome:\n%s", out)
	}
}

// unreachableCatalogOrigin reports an origin nothing is listening on. The
// port was bound and released, so it is a refused connection rather than a
// name that might resolve to somebody else's server.
func unreachableCatalogOrigin(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserving a port returned %v", err)
	}
	origin := "http://" + listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatalf("releasing the port returned %v", err)
	}
	return origin
}

// TestModuleListStillReportsInstalledModulesOffline is fix round 2's F4:
// what is installed is purely local — choreo version already answers it with no
// network — so an unreachable catalog must not take the whole report down.
// The installed half is rendered, the update column says "unknown" (nothing
// was asked, which is not the same fact as "not published"), the catalog
// failure is a warning on stderr, and the run exits 0: the answered half is
// the result, and the stderr warning is where the degraded half is reported,
// the same contract a corrupt preferences document already has.
func TestModuleListStillReportsInstalledModulesOffline(t *testing.T) {
	shell, out, errOut := newShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	t.Setenv(catalog.OriginEnvVar, unreachableCatalogOrigin(t))

	if code := shell.Run([]string{"module", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	for _, want := range []string{"reference", "v0.1.0", "unknown"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout does not report %q:\n%s", want, out)
		}
	}
	if !strings.Contains(errOut.String(), "warning:") ||
		!strings.Contains(errOut.String(), "catalog.origin_unreachable") {
		t.Errorf("stderr does not diagnose the unreachable catalog:\n%s", errOut)
	}
	if !strings.Contains(errOut.String(), "update availability and the products it offers are unknown") {
		t.Errorf("the warning does not say what the failure cost:\n%s", errOut)
	}
}

// TestModuleListOfflineNamesTheConfigFixForAConfiguredOrigin is F4 crossed
// with F3(b): when the unreachable origin came from the "catalog-origin"
// preference, the offline listing's warning must carry the choreo config way
// out, not a suggestion to check the network.
func TestModuleListOfflineNamesTheConfigFixForAConfiguredOrigin(t *testing.T) {
	shell, out, errOut := newShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	// Cleared so the preference layer is the one that governs: the acceptance
	// harness sets this variable, and it outranks any configured preference.
	t.Setenv(catalog.OriginEnvVar, "")
	if code := shell.Run([]string{"config", "set", "catalog-origin", unreachableCatalogOrigin(t)}); code != exit.OK {
		t.Fatalf("config set exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	out.Reset()

	if code := shell.Run([]string{"module", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "reference") {
		t.Errorf("stdout lost the installed module:\n%s", out)
	}
	if !strings.Contains(errOut.String(), "choreo config unset catalog-origin") {
		t.Errorf("the warning does not name the config fix for a configured origin:\n%s", errOut)
	}
}

// TestProductListOfflineWithNothingInstalledSaysWhatItCannotList pins F4's
// contract where the local half is empty: nothing installed is still an
// answer, so the run exits 0, and the warning says the products the catalog
// would have listed are unknown rather than leaving an empty report to read as
// "there are none".
func TestProductListOfflineWithNothingInstalledSaysWhatItCannotList(t *testing.T) {
	shell, out, errOut := newShell(t)
	t.Setenv(catalog.OriginEnvVar, unreachableCatalogOrigin(t))

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if got := strings.TrimSpace(out.String()); got != "No products are installed." {
		t.Errorf("stdout = %q", got)
	}
	if !strings.Contains(errOut.String(), "catalog.origin_unreachable") ||
		!strings.Contains(errOut.String(), "the products it offers are unknown") {
		t.Errorf("stderr does not say what the unreachable catalog left unknown:\n%s", errOut)
	}
}

// TestModuleUpdateOfAPinnedModuleNamesTheClearingCommand pins the escape
// hatch at the command seam: an update run that passes a pinned module over
// tells the user how to release it, because a plain choreo product install being
// the way to clear a pin is documented nowhere else the user would be looking
// at that moment (F7).
func TestModuleUpdateOfAPinnedModuleNamesTheClearingCommand(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	pinModule(t, shell, "reference", "0.1.0")
	shell.Reader = failIfReadReader{t}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"product", "update", "reference"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	want := "reference is pinned to v0.1.0 and was not updated. " +
		"Run choreo product install reference to clear the pin."
	if !strings.Contains(out.String(), want) {
		t.Errorf("stdout does not report the pin with its way out:\n%s", out)
	}
}

// TestModuleListCountsAPinnedModuleInAFinishedSentence drives the summary's
// pluralization through the real command: one pinned module reads "1 module
// is pinned", not the unfinished "1 module(s) are pinned" (F7). The both-ways
// agreement lives in module_internal_test.go, where every count is cheap to
// state; this proves the corrected line is what the command prints.
func TestModuleListCountsAPinnedModuleInAFinishedSentence(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	pinModule(t, shell, "reference", "0.1.0")
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.2.0"}]}]}`)

	if code := shell.Run([]string{"module", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if !strings.Contains(out.String(), "1 product is pinned and will not be updated.") {
		t.Errorf("stdout does not count the pinned module in a finished sentence:\n%s", out)
	}
}

func TestTheProductCommandReplacesModuleAndModuleStaysAsAnAlias(t *testing.T) {
	// Unlike identity, module keeps an alias: no product is named "module", so
	// the word shadows nothing, and keeping it reserved stops a namespace
	// claiming it later. ADR 0015.
	shell, out, errOut := newShell(t)
	catalogServing(t, emptyCatalog)
	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("choreo product list exited %d: %s", code, errOut)
	}
	out.Reset()
	if code := shell.Run([]string{"module", "list"}); code != exit.OK {
		t.Fatalf("choreo product list exited %d, so the alias was not kept: %s", code, errOut)
	}
}

func TestTheModuleAliasIsMarkedDeprecated(t *testing.T) {
	// An alias that says nothing teaches nobody the new word, and the old one
	// then outlives the release that replaced it.
	shell, _, errOut := newShell(t)
	catalogServing(t, emptyCatalog)
	if code := shell.Run([]string{"module", "list"}); code != exit.OK {
		t.Fatalf("choreo product list exited %d: %s", code, errOut)
	}
	if !strings.Contains(errOut.String(), "choreo product") {
		t.Fatalf("the deprecated alias does not name the command that replaced it:\n%s", errOut)
	}
}

func TestTheModuleAliasStillUpdatesAProduct(t *testing.T) {
	shell, out, errOut := newModuleShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Reader = failIfReadReader{t}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"stable","version":"0.1.0"}]}]}`)

	if code := shell.Run([]string{"module", "update", "reference"}); code != exit.OK {
		t.Fatalf("choreo module update exited %d: %s", code, errOut)
	}
	if !strings.Contains(out.String(), "reference is current at v0.1.0") {
		t.Fatalf("the deprecated alias did not run product update:\n%s", out)
	}
	if !strings.Contains(errOut.String(), "choreo module is the deprecated spelling of choreo product") {
		t.Fatalf("the deprecated alias did not emit its notice:\n%s", errOut)
	}
}

// rowOf reports the table row naming one product, so an assertion about a
// column is about that product's row and not about any line that happens to
// contain the same words.
func rowOf(t *testing.T, out, product string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == product {
			return fields
		}
	}
	t.Fatalf("no row names %s:\n%s", product, out)
	return nil
}

// TestProductListNamesAProductThatIsNotInstalled is ADR 0015's merge of
// available into list: one table names every product the catalog publishes,
// so a product that is not installed is a row of its own, with no installed
// version, the channel a plain install would follow, and the version that
// install would take.
func TestProductListNamesAProductThatIsNotInstalled(t *testing.T) {
	shell, out, errOut := newShell(t)
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"reference","path":"reference","channels":`+
		`[{"channel":"prerelease","version":"0.2.0-rc.1"},{"channel":"stable","version":"0.1.0"}]}]}`)

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	want := []string{"reference", "—", "stable", "v0.1.0", "to", "install"}
	if row := rowOf(t, out.String(), "reference"); strings.Join(row, " ") != strings.Join(want, " ") {
		t.Errorf("row = %q, want %q", row, want)
	}
	if !strings.Contains(out.String(),
		"1 product is not installed. Run choreo product install reference to install it.") {
		t.Errorf("the summary does not name the install command:\n%s", out)
	}
}

// TestProductListNamesTheChannelAPrereleaseOnlyProductNeeds pins that a
// product published only on prerelease is listed, on that channel, with the
// flag its install needs: a plain install follows stable and would be refused.
func TestProductListNamesTheChannelAPrereleaseOnlyProductNeeds(t *testing.T) {
	shell, out, errOut := newShell(t)
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"beta","path":"beta","channels":[{"channel":"prerelease","version":"0.2.0-rc.1"}]}]}`)

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	want := []string{"beta", "—", "prerelease", "v0.2.0-rc.1", "to", "install"}
	if row := rowOf(t, out.String(), "beta"); strings.Join(row, " ") != strings.Join(want, " ") {
		t.Errorf("row = %q, want %q", row, want)
	}
	if !strings.Contains(out.String(),
		"1 product is not installed. Run choreo product install beta --channel prerelease to install it.") {
		t.Errorf("the summary does not name the channel the install needs:\n%s", out)
	}
}

// TestProductListReportsEveryStateInOneTable drives each state the merged
// table distinguishes through the real command at once, so the rows sort
// together and the summary accounts for every one of them.
func TestProductListReportsEveryStateInOneTable(t *testing.T) {
	shell, out, errOut := newShell(t)
	for _, namespace := range []string{"current", "orphan", "pinned", "updatable"} {
		installFixture(t, shell, fixture.Module{Namespace: namespace, Version: "1.0.0"})
	}
	pinModule(t, shell, "pinned", "1.0.0")
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"updatable","path":"updatable","channels":[{"channel":"stable","version":"1.1.0"}]},`+
		`{"namespace":"pinned","path":"pinned","channels":[{"channel":"stable","version":"1.1.0"}]},`+
		`{"namespace":"current","path":"current","channels":[{"channel":"stable","version":"1.0.0"}]},`+
		`{"namespace":"beta","path":"beta","channels":[{"channel":"prerelease","version":"0.2.0-rc.1"}]},`+
		`{"namespace":"absent","path":"absent","channels":[{"channel":"stable","version":"2.0.0"}]}]}`)

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	rows := map[string]string{
		"absent":    "absent — stable v2.0.0 to install",
		"beta":      "beta — prerelease v0.2.0-rc.1 to install",
		"current":   "current v1.0.0 stable current",
		"orphan":    "orphan v1.0.0 stable not published",
		"pinned":    "pinned v1.0.0 — pinned to v1.0.0",
		"updatable": "updatable v1.0.0 stable v1.1.0 available",
	}
	for product, want := range rows {
		if row := strings.Join(rowOf(t, out.String(), product), " "); row != want {
			t.Errorf("row = %q, want %q", row, want)
		}
	}
	var order []string
	for _, line := range strings.Split(out.String(), "\n") {
		if fields := strings.Fields(line); len(fields) > 0 && rows[fields[0]] != "" {
			order = append(order, fields[0])
		}
	}
	if got := strings.Join(order, " "); got != "absent beta current orphan pinned updatable" {
		t.Errorf("rows are in the order %q, want them sorted by product", got)
	}
	for _, want := range []string{
		"1 product has an update available. Run choreo product update --all to take it.",
		"1 product is current.",
		"1 product is pinned and will not be updated.",
		"1 product is not published on the channel it follows",
		"2 products are not installed. Run choreo product install <product> to install one, " +
			"adding --channel prerelease for beta.",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the summary does not read %q:\n%s", want, out)
		}
	}
}

// TestProductListOffersNothingItCannotInstallOrCallUninstalled pins the two
// catalog entries that are not rows: a namespace on this machine whose
// receipt cannot be read is still there, so calling it not installed would be
// false (choreo version reports why it cannot be read), and a namespace
// published on no channel has nothing an install could take.
func TestProductListOffersNothingItCannotInstallOrCallUninstalled(t *testing.T) {
	shell, out, errOut := newShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "broken", Version: "1.0.0"})
	store := modules.NewStore(storeRoot(shell))
	if err := os.Remove(store.ReceiptPath("broken", "1.0.0")); err != nil {
		t.Fatalf("removing the receipt returned %v", err)
	}
	catalogServing(t, `{"schemaVersion":1,"modules":[`+
		`{"namespace":"broken","path":"broken","channels":[{"channel":"stable","version":"1.0.0"}]},`+
		`{"namespace":"empty","path":"empty","channels":[]}]}`)

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	for _, product := range []string{"broken", "empty"} {
		if strings.Contains(out.String(), product) {
			t.Errorf("the list names %s:\n%s", product, out)
		}
	}
}

// TestProductListSaysWhenTheCatalogPublishesNothingAndNothingIsInstalled
// pins the one table with no rows at all: both halves of the question have
// an answer, and the answer to each is none.
func TestProductListSaysWhenTheCatalogPublishesNothingAndNothingIsInstalled(t *testing.T) {
	shell, out, errOut := newShell(t)
	catalogServing(t, emptyCatalog)

	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	if got := strings.TrimSpace(out.String()); got != "No products are installed, and the catalog publishes none." {
		t.Errorf("stdout = %q", got)
	}
}

// TestProductAvailableRunsTheMergedList pins the deprecated spelling ADR 0015
// left behind: choreo product available answers with the merged table, under
// choreo module as well, and names choreo product list on the diagnostic stream
// so a script parsing stdout is unaffected by the notice.
func TestProductAvailableRunsTheMergedList(t *testing.T) {
	for _, args := range [][]string{{"product", "available"}, {"module", "available"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			shell, out, errOut := newShell(t)
			catalogServing(t, `{"schemaVersion":1,"modules":[`+
				`{"namespace":"reference","path":"reference","channels":[{"channel":"stable","version":"0.1.0"}]}]}`)

			if code := shell.Run(args); code != exit.OK {
				t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
			}
			if row := strings.Join(rowOf(t, out.String(), "reference"), " "); row != "reference — stable v0.1.0 to install" {
				t.Errorf("row = %q, want the merged list's row", row)
			}
			// The notice repeats what was typed, so under choreo module it does
			// not correct a spelling the user never wrote.
			typed := "choreo " + strings.Join(args, " ")
			if !strings.Contains(errOut.String(), typed+" is now choreo product list") {
				t.Errorf("stderr does not name %s and the command that replaced it:\n%s", typed, errOut)
			}
		})
	}
}

// TestProductAvailableIsHiddenFromHelp pins that help teaches one word: the
// deprecated spelling works, but a user reading the product family's help is
// shown only list.
func TestProductAvailableIsHiddenFromHelp(t *testing.T) {
	shell, out, errOut := newShell(t)
	if code := shell.Run([]string{"product", "--help"}); code != exit.OK {
		t.Fatalf("exit code = %d, want %d; stderr: %s", code, exit.OK, errOut)
	}
	commands := map[string]bool{}
	for _, line := range strings.Split(out.String(), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && strings.HasPrefix(line, " ") {
			commands[fields[0]] = true
		}
	}
	if commands["available"] {
		t.Errorf("help still lists available as a command:\n%s", out)
	}
	if !commands["list"] {
		t.Errorf("help does not list list as a command:\n%s", out)
	}
}

func TestProductListReportsProductsNotModules(t *testing.T) {
	// "Users install a product; contributors build a module; each word keeps
	// one job." A table headed MODULE says the contributor's word to the user.
	shell, out, errOut := newShell(t)
	catalogServing(t, emptyCatalog)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	if code := shell.Run([]string{"product", "list"}); code != exit.OK {
		t.Fatalf("choreo product list exited %d: %s", code, errOut)
	}
	if strings.Contains(out.String(), "MODULE") {
		t.Fatalf("choreo product list still reports a module column:\n%s", out)
	}
	if !strings.Contains(out.String(), "PRODUCT") {
		t.Fatalf("choreo product list does not report a product column:\n%s", out)
	}
}
