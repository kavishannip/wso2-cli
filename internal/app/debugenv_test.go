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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/exit"
	"github.com/wso2/wso2-cli/internal/modules/fixture"
)

const debugStarted = "the shell started"

func TestWSO2DebugTurnsDiagnosticsOn(t *testing.T) {
	for _, value := range []string{"1", "true", "yes"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("CHOREO_DEBUG", value)
			shell, _, errOut := newShell(t)
			if code := shell.Run([]string{"version"}); code != exit.OK {
				t.Fatalf("version failed: exit %d, stderr %s", code, errOut)
			}
			if !strings.Contains(errOut.String(), debugStarted) {
				t.Fatalf("CHOREO_DEBUG=%s wrote no diagnostics:\n%s", value, errOut)
			}
		})
	}
}

func TestWSO2DebugOffSpellingsWriteNothing(t *testing.T) {
	for _, value := range []string{"", "0", "false", "FALSE"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("CHOREO_DEBUG", value)
			shell, _, errOut := newShell(t)
			if code := shell.Run([]string{"version"}); code != exit.OK {
				t.Fatalf("version failed: exit %d, stderr %s", code, errOut)
			}
			if errOut.Len() != 0 {
				t.Fatalf("CHOREO_DEBUG=%q wrote diagnostics:\n%s", value, errOut)
			}
		})
	}
}

// An explicit flag is what the person running the command can see, so it wins
// over a variable exported long ago, wherever on the line it is written.
func TestAnExplicitVerboseFalseBeatsWSO2Debug(t *testing.T) {
	for name, args := range map[string][]string{
		"before the command": {"--verbose=false", "version"},
		"after the command":  {"version", "--verbose=false"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CHOREO_DEBUG", "1")
			shell, _, errOut := newShell(t)
			if code := shell.Run(args); code != exit.OK {
				t.Fatalf("version failed: exit %d, stderr %s", code, errOut)
			}
			if strings.Contains(errOut.String(), debugStarted) {
				t.Fatalf("%v still wrote diagnostics under CHOREO_DEBUG=1:\n%s", args, errOut)
			}
		})
	}
}

func TestWSO2DebugReachesTheProductNamespacePath(t *testing.T) {
	t.Setenv("CHOREO_DEBUG", "1")
	shell, _, errOut := newShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
	shell.Run([]string{"reference", "status"})
	for _, expected := range []string{debugStarted, "resolved a product namespace"} {
		if !strings.Contains(errOut.String(), expected) {
			t.Fatalf("CHOREO_DEBUG=1 choreo reference status is missing %q in:\n%s", expected, errOut)
		}
	}
}

func TestAnExplicitVerboseFalseBeatsWSO2DebugOnTheProductNamespacePath(t *testing.T) {
	for name, args := range map[string][]string{
		"before the namespace":                        {"--verbose=false", "reference", "status"},
		"after the namespace":                         {"reference", "status", "--verbose=false"},
		"after the namespace, a shell flag before it": {"--output", "json", "reference", "status", "--verbose=false"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("CHOREO_DEBUG", "1")
			shell, _, errOut := newShell(t)
			installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0"})
			shell.Run(args)
			if strings.Contains(errOut.String(), debugStarted) {
				t.Fatalf("%v still wrote diagnostics under CHOREO_DEBUG=1:\n%s", args, errOut)
			}
		})
	}
}

// moduleEnvironment runs a fixture module that records the environment the
// shell launched it with, and returns that record.
func moduleEnvironment(t *testing.T, args ...string) string {
	t.Helper()
	recorded := filepath.Join(t.TempDir(), "environment")
	shell, _, _ := newShell(t)
	installFixture(t, shell, fixture.Module{
		Namespace: "reference",
		Version:   "0.1.0",
		Contents:  []byte("#!/bin/sh\nenv > '" + recorded + "'\nexit 0\n"),
	})
	shell.Run(append([]string{"reference", "status"}, args...))
	environment, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatalf("the module recorded no environment: %v", err)
	}
	return string(environment)
}

func TestAModuleIsToldDiagnosticsAreOn(t *testing.T) {
	t.Run("--verbose", func(t *testing.T) {
		t.Setenv("CHOREO_DEBUG", "")
		if environment := moduleEnvironment(t, "--verbose"); !strings.Contains(environment, "CHOREO_DEBUG=1\n") {
			t.Fatalf("--verbose did not reach the module as CHOREO_DEBUG=1:\n%s", environment)
		}
	})
	t.Run("CHOREO_DEBUG", func(t *testing.T) {
		t.Setenv("CHOREO_DEBUG", "yes")
		if environment := moduleEnvironment(t); !strings.Contains(environment, "CHOREO_DEBUG=1\n") {
			t.Fatalf("CHOREO_DEBUG did not reach the module as CHOREO_DEBUG=1:\n%s", environment)
		}
	})
}

func TestAModuleIsNotToldWhenDiagnosticsAreOff(t *testing.T) {
	t.Setenv("CHOREO_DEBUG", "1")
	if environment := moduleEnvironment(t, "--verbose=false"); strings.Contains(environment, "CHOREO_DEBUG") {
		t.Fatalf("a module was told about diagnostics the user switched off:\n%s", environment)
	}
}

// A module's diagnostics are its share of what --verbose shows, so the limit
// that keeps a chatty module from flooding an ordinary run is raised under it.
func TestAModuleKeepsMoreDiagnosticsUnderVerbose(t *testing.T) {
	t.Setenv("CHOREO_DEBUG", "")
	chatty := "#!/bin/sh\ni=0\nwhile [ $i -lt 400 ]; do echo \"line $i of a module diagnostic\" >&2; i=$((i+1)); done\nexit 0\n"
	for _, verbose := range []bool{false, true} {
		shell, _, errOut := newShell(t)
		installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0", Contents: []byte(chatty)})
		args := []string{"reference", "status"}
		if verbose {
			args = append(args, "--verbose")
		}
		shell.Run(args)
		truncated := strings.Contains(errOut.String(), "further diagnostics were discarded")
		if truncated == verbose {
			t.Fatalf("verbose=%v: truncated=%v; stderr ends:\n%s", verbose, truncated,
				errOut.String()[max(0, errOut.Len()-400):])
		}
	}
}

// The last --verbose on the line wins, as pflag decides for a flag written
// twice before the command.
func TestAVerboseFalseAfterTheNamespaceBeatsOneBeforeIt(t *testing.T) {
	t.Setenv("CHOREO_DEBUG", "")
	recorded := filepath.Join(t.TempDir(), "environment")
	shell, _, errOut := newShell(t)
	installFixture(t, shell, fixture.Module{Namespace: "reference", Version: "0.1.0",
		Contents: []byte("#!/bin/sh\nenv > '" + recorded + "'\nexit 0\n")})
	shell.Run([]string{"--verbose", "reference", "status", "--verbose=false"})
	if strings.Contains(errOut.String(), debugStarted) {
		t.Fatalf("diagnostics were written:\n%s", errOut)
	}
	environment, _ := os.ReadFile(recorded)
	if strings.Contains(string(environment), "CHOREO_DEBUG") {
		t.Fatalf("the module was told diagnostics are on:\n%s", environment)
	}
}
