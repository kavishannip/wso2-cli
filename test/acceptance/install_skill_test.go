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

// Both installers are driven the same way, so these run on either platform.

package acceptance_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/skill"
)

// TestInstallScriptNamesTheSkillCommandWhenNoSkillIsInstalled proves the
// installer never installs the skill itself: it names choreo skill install.
func TestInstallScriptNamesTheSkillCommandWhenNoSkillIsInstalled(t *testing.T) {
	install := newInstallHarness(t)
	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("the installer failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "    choreo skill install") {
		t.Fatalf("the installer does not name choreo skill install:\n%s", stdout)
	}
	if _, err := os.Stat(filepath.Join(install.home, ".agents")); !os.IsNotExist(err) {
		t.Fatalf("the installer wrote a skill on its own: %v", err)
	}
}

// TestInstallScriptUpdatesAnInstalledSkill proves an upgrade brings a skill
// choreo skill install wrote to the version the new binary ships.
func TestInstallScriptUpdatesAnInstalledSkill(t *testing.T) {
	install := newInstallHarness(t)
	if stdout, stderr, err := install.run(); err != nil {
		t.Fatalf("the installer failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	skillCommand := exec.Command(install.installedBinary(), "skill", "install")
	skillCommand.Env = shellEnvironment(install.stateRoot, "HOME="+install.home, "USERPROFILE="+install.home)
	if output, err := skillCommand.CombinedOutput(); err != nil {
		t.Fatalf("choreo skill install failed: %v\n%s", err, output)
	}

	// An older CLI's copy: other files, recorded with their own hash.
	folder := filepath.Join(install.home, ".agents", "skills", skill.Name)
	if err := os.WriteFile(filepath.Join(folder, "SKILL.md"), []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	older, err := skill.Hash(os.DirFS(folder))
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := skill.EmbeddedHash()
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(install.stateRoot, "skills.json")
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath, []byte(strings.ReplaceAll(string(record), embedded, older)), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := install.run()
	if err != nil {
		t.Fatalf("the installer failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "Updated the choreo-cli skill for your coding agents.") {
		t.Fatalf("the upgrade did not report the skill updated:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
	data, err := os.ReadFile(filepath.Join(folder, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "name: "+skill.Name) {
		t.Fatal("the upgrade left the older skill in place")
	}

	stdout, _, err = install.run()
	if err != nil || !strings.Contains(stdout, "already this version") {
		t.Fatalf("a second upgrade does not say the skill is current: %v\n%s", err, stdout)
	}
}
