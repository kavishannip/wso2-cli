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

package output

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/sdk/result"
)

func TestRenameNamesCommandsAfterTheInvokedShell(t *testing.T) {
	cases := map[string]string{
		"Run choreo login.":                                        "Run ws login.",
		"Run choreo help to see the shell commands.":               "Run ws help to see the shell commands.",
		"Run choreo context list, or choreo context apply -f <f>.": "Run ws context list, or ws context apply -f <f>.",
		"Run choreo product install reference to install it.":      "Run ws product install reference to install it.",
		`"product list" is not a command; try "choreo help".`:      `"product list" is not a command; try "ws help".`,
		"Did you mean choreo reference status?":                    "Did you mean ws reference status?",
		"Nothing named choreo is installed.":                       "Nothing named choreo is installed.",
		"Build wso2-cli from ~/dev/wso2/wso2-cli first.":           "Build wso2-cli from ~/dev/wso2/wso2-cli first.",
		"Set CHOREO_HOME before running the Choreo CLI.":           "Set CHOREO_HOME before running the Choreo CLI.",
		"choreo version takes no arguments":                        "ws version takes no arguments",
		"Valid keys: output, catalog-origin.":                      "Valid keys: output, catalog-origin.",
	}
	for text, want := range cases {
		if got := Rename(text, "ws"); got != want {
			t.Errorf("Rename(%q)\n got  %q\n want %q", text, got, want)
		}
	}
}

func TestRenameLeavesTextAloneForTheSourceName(t *testing.T) {
	const text = "Run choreo login."
	for _, name := range []string{"", SourceName} {
		if got := Rename(text, name); got != text {
			t.Errorf("Rename(%q, %q) = %q, want it unchanged", text, name, got)
		}
	}
}

func TestNamedWriterCarriesTheNameAndPassesWritesThrough(t *testing.T) {
	var buffer bytes.Buffer
	w := Named(&buffer, "ws")
	if got := NameOf(w); got != "ws" {
		t.Errorf("NameOf(Named(w, ws)) = %q, want ws", got)
	}
	if got := NameOf(&buffer); got != SourceName {
		t.Errorf("NameOf(plain writer) = %q, want %q", got, SourceName)
	}
	if _, err := w.Write([]byte("choreo login")); err != nil {
		t.Fatal(err)
	}
	// The writer never rewrites bytes: only the renderers rename, and only prose.
	if buffer.String() != "choreo login" {
		t.Errorf("wrote %q, want the bytes unchanged", buffer.String())
	}
	if Named(&buffer, SourceName) != any(&buffer) {
		t.Error("Named with the default name should return the writer itself")
	}
}

// setCommandName stands in for the -X flag a release build sets.
func setCommandName(t *testing.T, name string) {
	t.Helper()
	previous := commandName
	commandName = name
	t.Cleanup(func() { commandName = previous })
}

func TestNamedWithoutANameUsesTheBuiltCommandName(t *testing.T) {
	setCommandName(t, "ws")
	var buffer bytes.Buffer
	if got := NameOf(Named(&buffer, "")); got != "ws" {
		t.Errorf("NameOf(Named(w, \"\")) = %q, want the built name ws", got)
	}
	// A binary run as choreo in a ws build is a user's own rename, and wins.
	if Named(&buffer, SourceName) != any(&buffer) {
		t.Error("Named with the source name should return the writer itself")
	}
}

func TestInvokedName(t *testing.T) {
	setCommandName(t, "ws")
	cases := map[string]string{
		"/usr/local/bin/ws":        "ws",
		"/home/me/.choreo/bin/foo": "foo",
		"choreo":                   "choreo",
		`C:\bin\ws.exe`:            "ws",
		"":                         "ws",
		"/tmp/go-build1/app.test":  "ws",
	}
	for argv0, want := range cases {
		if filepath.Separator != '\\' && strings.Contains(argv0, `\`) {
			continue
		}
		if got := InvokedName(argv0); got != want {
			t.Errorf("InvokedName(%q) = %q, want %q", argv0, got, want)
		}
	}
}

func TestCommandNameDefaultsToTheSourceName(t *testing.T) {
	setCommandName(t, "")
	if got := CommandName(); got != SourceName {
		t.Errorf("CommandName() = %q, want %q", got, SourceName)
	}
}

func TestNamedWriterKeepsTheFileDescriptor(t *testing.T) {
	w, ok := Named(os.Stdout, "ws").(interface{ Fd() uintptr })
	if !ok {
		t.Fatal("Named(os.Stdout) hides the file descriptor, so terminal detection would fail")
	}
	if w.Fd() != os.Stdout.Fd() {
		t.Errorf("Fd() = %d, want %d", w.Fd(), os.Stdout.Fd())
	}
}

func TestHintMarksCommandsUnderTheInvokedName(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	w := Named(&bytes.Buffer{}, "ws")
	if got, want := Hint(w, "Run choreo login --context demo."), "Run `ws login --context demo`."; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestProblemAndNextStepUseTheInvokedName(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	var buffer bytes.Buffer
	w := Named(&buffer, "ws")
	if err := NextStep(w, "Run choreo whoami."); err != nil {
		t.Fatal(err)
	}
	if got, want := buffer.String(), "\nNext  Run `ws whoami`.\n"; got != want {
		t.Errorf("NextStep wrote %q, want %q", got, want)
	}
}

func TestJSONRenamesOnlyTheNextField(t *testing.T) {
	produced := result.New("reference.status/v1").
		With("service", "Service", "choreo gateway").
		With(NextField, "Next", "Run choreo whoami.")
	var buffer bytes.Buffer
	if err := Result(Named(&buffer, "ws"), ModeJSON, produced); err != nil {
		t.Fatal(err)
	}
	var document struct {
		Service string   `json:"service"`
		Next    []string `json:"next"`
	}
	if err := json.Unmarshal(buffer.Bytes(), &document); err != nil {
		t.Fatalf("invalid JSON %q: %v", buffer.String(), err)
	}
	if len(document.Next) != 1 || document.Next[0] != "ws whoami" {
		t.Errorf("next = %q, want the one command under the invoked name", document.Next)
	}
	if document.Service != "choreo gateway" {
		t.Errorf("service = %q, want the data value unchanged", document.Service)
	}
}

func TestModuleDiagnosticsUseTheInvokedName(t *testing.T) {
	var buffer bytes.Buffer
	ModuleDiagnostics(Named(&buffer, "ws"), "api", []string{"run choreo login first"}, false)
	if got, want := buffer.String(), "api: run ws login first\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRenameLinesRenamesEveryLine(t *testing.T) {
	text := "Usage:\n  choreo context list [flags]\n\nRun choreo help for more.\n"
	want := "Usage:\n  ws context list [flags]\n\nRun ws help for more.\n"
	if got := RenameLines(text, "ws"); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRenameJSONRenamesOnlyProseMembers(t *testing.T) {
	document := "{\n  \"name\": \"choreo gateway\",\n  \"recovery\": \"Run choreo login.\",\n  \"next\": \"Run choreo whoami.\"\n}"
	want := "{\n  \"name\": \"choreo gateway\",\n  \"recovery\": \"Run ws login.\",\n  \"next\": \"Run ws whoami.\"\n}"
	if got := string(RenameJSON([]byte(document), "ws")); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestResultRenamesARecoveryFieldInEveryMode(t *testing.T) {
	produced := result.New("reference.status/v1").
		With("access", "Access", "refused").
		With("recovery", "Recovery", "Run choreo login.")
	for _, mode := range []Mode{ModeTable, ModeJSON} {
		var buffer bytes.Buffer
		if err := Result(Named(&buffer, "ws"), mode, produced); err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(buffer.Bytes(), []byte("Run ws login.")) {
			t.Errorf("%s output does not rename the recovery field:\n%s", mode, buffer.String())
		}
	}
}

func TestUnnamedReturnsTheWrappedStream(t *testing.T) {
	var plain bytes.Buffer
	if Unnamed(Named(&plain, "ws")) != io.Writer(&plain) {
		t.Error("a named buffer did not unwrap to itself")
	}
	if Unnamed(Named(os.Stderr, "ws")) != io.Writer(os.Stderr) {
		t.Error("a named file did not unwrap to the file")
	}
	if Unnamed(&plain) != io.Writer(&plain) {
		t.Error("an unnamed stream changed")
	}
}
