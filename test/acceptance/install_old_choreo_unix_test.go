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

//go:build !windows

package acceptance_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The earlier Choreo CLI's install, as cli.choreo.dev's installer leaves it:
// the binary and its completion script in bin, a sign-in and an update check
// beside them, and five lines in the profile around a line of the user's own.
// ADR 0030.
func plantOldChoreoCli(t *testing.T, install *installHarness) string {
	t.Helper()
	bin := filepath.Join(install.stateRoot, "bin")
	for _, directory := range []string{bin, filepath.Join(install.stateRoot, ".auth")} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatalf("creating %s returned %v", directory, err)
		}
	}
	files := map[string]string{
		filepath.Join(bin, "choreo"):                               "#!/bin/sh\necho earlier choreo\n",
		filepath.Join(bin, "choreo-completion"):                    "# completion\n",
		filepath.Join(install.stateRoot, ".auth", "token.json"):    "{}\n",
		filepath.Join(install.stateRoot, "last-update-check.json"): "{}\n",
	}
	for path, contents := range files {
		if err := os.WriteFile(path, []byte(contents), 0o755); err != nil {
			t.Fatalf("writing %s returned %v", path, err)
		}
	}
	profile := "# existing profile\n" +
		"\n# choreo cli\n" +
		"export CHOREO_DIR=" + install.stateRoot + "\n" +
		"export PATH=" + install.stateRoot + "/bin:$PATH\n" +
		"[ -f $CHOREO_DIR/bin/choreo-completion ] && source $CHOREO_DIR/bin/choreo-completion\n" +
		"# choreo cli end\n" +
		"alias ll='ls -l'\n"
	install.writeProfile = false
	if err := os.WriteFile(install.profilePath, []byte(profile), 0o644); err != nil {
		t.Fatalf("writing the profile returned %v", err)
	}
	return profile
}

// answerWith points the installer's question at a file holding answer, in
// place of the terminal; an empty answer names a file that does not exist, so
// there is no one to ask.
func answerWith(t *testing.T, install *installHarness, answer string) {
	t.Helper()
	tty := filepath.Join(t.TempDir(), "tty")
	if answer != "" {
		if err := os.WriteFile(tty, []byte(answer+"\n"), 0o644); err != nil {
			t.Fatalf("writing the answer returned %v", err)
		}
	}
	install.environment = append(install.environment, "CHOREO_CLI_TTY="+tty)
}

func assertOldChoreoCliRemoved(t *testing.T, install *installHarness, stdout string) {
	t.Helper()
	for _, gone := range []string{
		filepath.Join(install.stateRoot, "bin", "choreo-completion"),
		filepath.Join(install.stateRoot, ".auth"),
		filepath.Join(install.stateRoot, "last-update-check.json"),
	} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the earlier Choreo CLI was removed", gone)
		}
	}
	if got := install.reportedVersion(t); !strings.Contains(got, fixtureStableTag) {
		t.Errorf("the binary at the earlier CLI's path reports %q, want this release %s", got, fixtureStableTag)
	}
	profile := install.readProfile(t)
	for _, line := range []string{"# choreo cli\n", "export CHOREO_DIR=", "choreo-completion", "# choreo cli end"} {
		if strings.Contains(profile, line) {
			t.Errorf("the profile still carries the earlier CLI's %q:\n%s", line, profile)
		}
	}
	if !strings.Contains(profile, "# existing profile\n") || !strings.Contains(profile, "alias ll='ls -l'\n") {
		t.Errorf("the profile lost a line of the user's own:\n%s", profile)
	}
	if blocks := strings.Count(profile, installBlockMarker); blocks != 1 {
		t.Errorf("profile carries %d install blocks, want exactly 1:\n%s", blocks, profile)
	}
	if !strings.Contains(profile, install.bashCompletionLine()) {
		t.Errorf("tab completion was not set up after the earlier CLI was removed:\n%s", profile)
	}
	if !strings.Contains(stdout, "wdp") || !strings.Contains(stdout, "wso2/wdp-cli") {
		t.Errorf("the output does not name wdp and its install command:\n%s", stdout)
	}
}

func assertOldChoreoCliKept(t *testing.T, install *installHarness, profile string) {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(install.stateRoot, "bin", "choreo"))
	if err != nil || string(contents) != "#!/bin/sh\necho earlier choreo\n" {
		t.Errorf("the earlier CLI's binary was changed: %q, %v", contents, err)
	}
	for _, kept := range []string{".auth", "last-update-check.json", filepath.Join("bin", "choreo-completion")} {
		if _, err := os.Stat(filepath.Join(install.stateRoot, kept)); err != nil {
			t.Errorf("%s is gone, though nothing was to be removed: %v", kept, err)
		}
	}
	if got := install.readProfile(t); got != profile {
		t.Errorf("the profile changed:\n%s", got)
	}
	backups, _ := filepath.Glob(install.profilePath + ".choreo-old-cli.*")
	if len(backups) != 0 {
		t.Errorf("a profile backup was written though nothing was removed: %v", backups)
	}
}

func TestInstallScriptRemovesTheEarlierChoreoCliWhenConfirmed(t *testing.T) {
	install := newInstallHarness(t)
	original := plantOldChoreoCli(t, install)
	answerWith(t, install, "y")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.sh failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stderr, "Remove the earlier Choreo CLI and continue?") {
		t.Errorf("the installer did not ask before removing the earlier CLI:\n%s", stderr)
	}
	assertOldChoreoCliRemoved(t, install, stdout)

	// The profile is copied aside before it is edited, so the person can undo it.
	backups, _ := filepath.Glob(install.profilePath + ".choreo-old-cli.*.bak")
	if len(backups) != 1 {
		t.Fatalf("want one profile backup, found %v", backups)
	}
	if saved, _ := os.ReadFile(backups[0]); string(saved) != original {
		t.Errorf("the backup is not the profile as it was:\n%s", saved)
	}
}

func TestInstallScriptLeavesTheEarlierChoreoCliWhenDeclined(t *testing.T) {
	install := newInstallHarness(t)
	profile := plantOldChoreoCli(t, install)
	answerWith(t, install, "n")

	stdout, stderr, err := install.run()
	if err == nil {
		t.Fatalf("install.sh succeeded over a declined removal:\nstdout:\n%s", stdout)
	}
	if !strings.Contains(stderr, "left in place, so nothing was installed") {
		t.Errorf("the refusal does not say nothing was installed:\n%s", stderr)
	}
	if !strings.Contains(stdout, "wso2/wdp-cli") {
		t.Errorf("the output does not name wdp's install command:\n%s", stdout)
	}
	assertOldChoreoCliKept(t, install, profile)
}

func TestInstallScriptStopsAtTheEarlierChoreoCliWithNoOneToAsk(t *testing.T) {
	for name, environment := range map[string][]string{
		"no terminal": nil,
		"no input":    {"CHOREO_NO_INPUT=1"},
	} {
		t.Run(name, func(t *testing.T) {
			install := newInstallHarness(t)
			profile := plantOldChoreoCli(t, install)
			if environment == nil {
				answerWith(t, install, "")
			} else {
				// A terminal that would say yes, which CHOREO_NO_INPUT must not ask.
				answerWith(t, install, "y")
				install.environment = append(install.environment, environment...)
			}

			stdout, stderr, err := install.run()
			if err == nil {
				t.Fatalf("install.sh succeeded with no one to ask:\nstdout:\n%s", stdout)
			}
			if !strings.Contains(stderr, "CHOREO_REPLACE_OLD_CLI=1") {
				t.Errorf("the refusal does not name CHOREO_REPLACE_OLD_CLI=1:\n%s", stderr)
			}
			if strings.Contains(stderr, "continue? [y/N]") {
				t.Errorf("the installer asked with no one to ask:\n%s", stderr)
			}
			if !strings.Contains(stdout, "wso2/wdp-cli") {
				t.Errorf("the output does not name wdp's install command:\n%s", stdout)
			}
			assertOldChoreoCliKept(t, install, profile)
		})
	}
}

func TestInstallScriptRemovesTheEarlierChoreoCliWithoutAskingWhenTold(t *testing.T) {
	install := newInstallHarness(t)
	plantOldChoreoCli(t, install)
	answerWith(t, install, "")
	install.environment = append(install.environment, "CHOREO_REPLACE_OLD_CLI=1", "CHOREO_NO_INPUT=1")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.sh failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if strings.Contains(stderr, "continue? [y/N]") {
		t.Errorf("the installer asked though CHOREO_REPLACE_OLD_CLI=1 was set:\n%s", stderr)
	}
	assertOldChoreoCliRemoved(t, install, stdout)
}

// A folder this CLI has run in carries cli/, which the earlier CLI never
// writes, so a sign-in left beside it is not read as the earlier CLI.
func TestInstallScriptLeavesAStateRootThisCliWrote(t *testing.T) {
	install := newInstallHarness(t)
	plantOldChoreoCli(t, install)
	if err := os.MkdirAll(filepath.Join(install.stateRoot, "cli"), 0o755); err != nil {
		t.Fatal(err)
	}
	answerWith(t, install, "")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.sh failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if strings.Contains(stdout, "earlier Choreo CLI") {
		t.Errorf("the installer took its own state root for the earlier CLI:\n%s", stdout)
	}
	if _, err := os.Stat(filepath.Join(install.stateRoot, ".auth")); err != nil {
		t.Errorf(".auth was removed from a state root that is not the earlier CLI's: %v", err)
	}
}

// A person who commented the earlier installer's lines out keeps them as they
// are: only lines that match exactly go, and the comments around a block only
// with it.
func TestInstallScriptLeavesACommentedOutEarlierBlockAlone(t *testing.T) {
	install := newInstallHarness(t)
	plantOldChoreoCli(t, install)
	profile := "# existing profile\n" +
		"# choreo cli\n" +
		"# export CHOREO_DIR=" + install.stateRoot + "\n" +
		"# export PATH=" + install.stateRoot + "/bin:$PATH\n" +
		"# [ -f $CHOREO_DIR/bin/choreo-completion ] && source $CHOREO_DIR/bin/choreo-completion\n" +
		"# choreo cli end\n"
	if err := os.WriteFile(install.profilePath, []byte(profile), 0o644); err != nil {
		t.Fatalf("writing the profile returned %v", err)
	}
	answerWith(t, install, "y")

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("install.sh failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	got := install.readProfile(t)
	if !strings.HasPrefix(got, profile) {
		t.Errorf("the commented-out block changed:\n%s", got)
	}
	if backups, _ := filepath.Glob(install.profilePath + ".choreo-old-cli.*"); len(backups) != 0 {
		t.Errorf("a backup was written though no line was removed: %v", backups)
	}
}
