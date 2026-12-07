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

//go:build windows

package acceptance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The earlier Choreo CLI's install, as cli.choreo.dev's Windows installer
// leaves it: the binary in bin, and a sign-in and an update check beside it.
// ADR 0030.
func plantOldChoreoCli(t *testing.T, install *installHarness) {
	t.Helper()
	bin := filepath.Join(install.stateRoot, "bin")
	for _, directory := range []string{bin, filepath.Join(install.stateRoot, ".auth")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatalf("creating %s returned %v", directory, err)
		}
	}
	files := map[string]string{
		filepath.Join(bin, "choreo.exe"):                           "earlier choreo",
		filepath.Join(install.stateRoot, ".auth", "token.json"):    "{}",
		filepath.Join(install.stateRoot, "last-update-check.json"): "{}",
	}
	for path, contents := range files {
		if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
			t.Fatalf("writing %s returned %v", path, err)
		}
	}
}

// answerWith points the installer's question at a file holding answer, in
// place of the console; an empty answer names a file that does not exist, so
// there is no one to ask.
func answerWith(t *testing.T, install *installHarness, answer string) {
	t.Helper()
	tty := filepath.Join(t.TempDir(), "tty")
	if answer != "" {
		if err := os.WriteFile(tty, []byte(answer+"\r\n"), 0o644); err != nil {
			t.Fatalf("writing the answer returned %v", err)
		}
	}
	install.environment = append(install.environment, "CHOREO_CLI_TTY="+tty)
}

func assertOldChoreoCliRemoved(t *testing.T, install *installHarness, stdout string) {
	t.Helper()
	for _, gone := range []string{
		filepath.Join(install.stateRoot, ".auth"),
		filepath.Join(install.stateRoot, "last-update-check.json"),
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the earlier Choreo CLI was removed", gone)
		}
	}
	if reported := install.reportedVersion(t); reported != fixtureStableTag {
		t.Errorf("the binary at the earlier CLI's path reports %s, want this release %s", reported, fixtureStableTag)
	}
	if profile := install.readPowerShellProfile(t); !strings.Contains(profile, install.powerShellCompletionLine()) {
		t.Errorf("tab completion was not set up after the earlier CLI was removed:\n%s", profile)
	}
	if !strings.Contains(stdout, "wdp") || !strings.Contains(stdout, "wso2/wdp-cli") {
		t.Errorf("the output does not name wdp and its install command:\n%s", stdout)
	}
}

func assertOldChoreoCliKept(t *testing.T, install *installHarness) {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(install.stateRoot, "bin", "choreo.exe"))
	if err != nil || string(contents) != "earlier choreo" {
		t.Errorf("the earlier CLI's binary was changed: %q, %v", contents, err)
	}
	for _, kept := range []string{".auth", "last-update-check.json"} {
		if _, err := os.Stat(filepath.Join(install.stateRoot, kept)); err != nil {
			t.Errorf("%s is gone, though nothing was to be removed: %v", kept, err)
		}
	}
}

func TestInstallScriptRemovesTheEarlierChoreoCliWhenConfirmed(t *testing.T) {
	install := newInstallHarness(t)
	defer install.restoreUserEnvironment(t)
	plantOldChoreoCli(t, install)
	answerWith(t, install, "y")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.ps1 failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stderr, "Remove the earlier Choreo CLI and continue?") {
		t.Errorf("the installer did not ask before removing the earlier CLI:\n%s", stderr)
	}
	assertOldChoreoCliRemoved(t, install, stdout)
}

func TestInstallScriptLeavesTheEarlierChoreoCliWhenDeclined(t *testing.T) {
	install := newInstallHarness(t)
	defer install.restoreUserEnvironment(t)
	plantOldChoreoCli(t, install)
	answerWith(t, install, "n")

	stdout, stderr, err := install.run()
	if err == nil {
		t.Fatalf("install.ps1 succeeded over a declined removal:\nstdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "left in place, so nothing was installed") {
		t.Errorf("the refusal does not say nothing was installed:\n%s", stderr)
	}
	if !strings.Contains(stdout, "wso2/wdp-cli") {
		t.Errorf("the output does not name wdp's install command:\n%s", stdout)
	}
	assertOldChoreoCliKept(t, install)
}

func TestInstallScriptStopsAtTheEarlierChoreoCliWithNoOneToAsk(t *testing.T) {
	for name, environment := range map[string][]string{
		"no terminal": nil,
		"no input":    {"CHOREO_NO_INPUT=1"},
	} {
		t.Run(name, func(t *testing.T) {
			install := newInstallHarness(t)
			defer install.restoreUserEnvironment(t)
			plantOldChoreoCli(t, install)
			if environment == nil {
				answerWith(t, install, "")
			} else {
				// A console that would say yes, which CHOREO_NO_INPUT must not ask.
				answerWith(t, install, "y")
				install.environment = append(install.environment, environment...)
			}

			stdout, stderr, err := install.run()
			if err == nil {
				t.Fatalf("install.ps1 succeeded with no one to ask:\nstdout:\n%s", stdout)
			}
			if !strings.Contains(stderr, "CHOREO_REPLACE_OLD_CLI=1") {
				t.Errorf("the refusal does not name CHOREO_REPLACE_OLD_CLI=1:\n%s", stderr)
			}
			if strings.Contains(stderr, "continue? [y/N]") {
				t.Errorf("the installer asked with no one to ask:\n%s", stderr)
			}
			assertOldChoreoCliKept(t, install)
		})
	}
}

func TestInstallScriptRemovesTheEarlierChoreoCliWithoutAskingWhenTold(t *testing.T) {
	install := newInstallHarness(t)
	defer install.restoreUserEnvironment(t)
	plantOldChoreoCli(t, install)
	answerWith(t, install, "")
	install.environment = append(install.environment, "CHOREO_REPLACE_OLD_CLI=1", "CHOREO_NO_INPUT=1")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.ps1 failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if strings.Contains(stderr, "continue? [y/N]") {
		t.Errorf("the installer asked though CHOREO_REPLACE_OLD_CLI=1 was set:\n%s", stderr)
	}
	assertOldChoreoCliRemoved(t, install, stdout)
}
