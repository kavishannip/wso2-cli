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

	"github.com/wso2/wso2-cli/internal/exit"
	"github.com/wso2/wso2-cli/internal/skill"
)

// skillHome gives a test its own home folder, with the agents named present.
func skillHome(t *testing.T, agentFolders ...string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	for _, folder := range agentFolders {
		if err := os.MkdirAll(filepath.Join(home, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

type skillResult struct {
	Skill   string   `json:"skill"`
	Version string   `json:"version"`
	Source  string   `json:"source"`
	Agents  []string `json:"agents"`
	Targets []struct {
		Agent, Path, Status string
	} `json:"targets"`
}

var lastSkillStreams [2]string

func runSkillIn(t *testing.T, stateRoot string, want exit.Code, args ...string) skillResult {
	t.Helper()
	shell, out, errOut := newShell(t)
	shell.StateRoot = stateRoot
	code := shell.Run(append(append([]string{"skill"}, args...), "--output", "json"))
	lastSkillStreams = [2]string{out.String(), errOut.String()}
	if code != want {
		t.Fatalf("choreo skill %v: exit %d, want %d\nstdout: %s\nstderr: %s", args, code, want, out, errOut)
	}
	var result skillResult
	if code == exit.OK {
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatalf("output is not JSON: %v\n%s", err, out)
		}
	}
	return result
}

func targetStatuses(result skillResult) map[string]string {
	statuses := map[string]string{}
	for _, target := range result.Targets {
		statuses[target.Agent] = target.Status
	}
	return statuses
}

func readSkillFile(t *testing.T, folder string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(folder, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSkillInstallWithNoAgentWritesTheSharedFolder(t *testing.T) {
	home := skillHome(t)
	root := t.TempDir()
	result := runSkillIn(t, root, exit.OK, "install")

	if result.Skill != skill.Name || len(result.Agents) != 0 {
		t.Fatalf("result = %+v", result)
	}
	if got := targetStatuses(result); len(got) != 1 || got["shared"] != "installed" {
		t.Fatalf("targets = %v, want shared installed only", got)
	}
	shared := filepath.Join(home, ".agents", "skills", skill.Name)
	if !strings.Contains(readSkillFile(t, shared), "name: "+skill.Name) {
		t.Fatal("the shared folder does not hold the skill")
	}
	if !strings.Contains(lastSkillStreams[1], "No coding agent was found") {
		t.Fatalf("stderr does not say no agent was found: %s", lastSkillStreams[1])
	}
	if _, err := os.Stat(filepath.Join(root, "skills.json")); err != nil {
		t.Fatalf("skills.json was not written: %v", err)
	}
}

func TestSkillInstallWritesClaudeCodesFolderWhenItIsInstalled(t *testing.T) {
	home := skillHome(t, ".claude", ".codex")
	root := t.TempDir()
	result := runSkillIn(t, root, exit.OK, "install")

	if got := targetStatuses(result); got["shared"] != "installed" || got["claude-code"] != "installed" {
		t.Fatalf("targets = %v", got)
	}
	if strings.Join(result.Agents, ",") != "claude-code,codex" {
		t.Fatalf("agents = %v", result.Agents)
	}
	readSkillFile(t, filepath.Join(home, ".claude", "skills", skill.Name))

	again := runSkillIn(t, root, exit.OK, "install")
	if got := targetStatuses(again); got["shared"] != "unchanged" || got["claude-code"] != "unchanged" {
		t.Fatalf("a second install reported %v, want both unchanged", got)
	}
}

func TestSkillInstallFollowsClaudeConfigDir(t *testing.T) {
	home := skillHome(t)
	config := filepath.Join(home, "elsewhere")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	result := runSkillIn(t, t.TempDir(), exit.OK, "install", "--agent", "claude-code")

	if got := targetStatuses(result); len(got) != 1 || got["claude-code"] != "installed" {
		t.Fatalf("targets = %v, want claude-code only", got)
	}
	readSkillFile(t, filepath.Join(config, "skills", skill.Name))
}

func TestSkillInstallSkipsClaudeCodeWhenItHasTheChoreoPlugin(t *testing.T) {
	home := skillHome(t, ".claude/plugins")
	plugins := `{"version":2,"plugins":{"choreo-cli@choreolabs-agent-skills":[{"scope":"user"}]}}`
	if err := os.WriteFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json"),
		[]byte(plugins), 0o644); err != nil {
		t.Fatal(err)
	}
	result := runSkillIn(t, t.TempDir(), exit.OK, "install")

	if got := targetStatuses(result); got["claude-code"] != "skipped" || got["shared"] != "installed" {
		t.Fatalf("targets = %v", got)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", skill.Name)); !os.IsNotExist(err) {
		t.Fatalf("Claude Code's folder was written beside its plugin: %v", err)
	}
	if !strings.Contains(lastSkillStreams[1], "choreo-cli@choreolabs-agent-skills") {
		t.Fatalf("stderr does not name the plugin: %s", lastSkillStreams[1])
	}
}

func TestSkillInstallAsksBeforeReplacingAFolderItDidNotWrite(t *testing.T) {
	home := skillHome(t)
	shared := filepath.Join(home, ".agents", "skills", skill.Name)
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("someone else's"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()

	runSkillIn(t, root, exit.Usage, "install", "--no-input")
	if !strings.Contains(lastSkillStreams[1], "shell.non_interactive") ||
		!strings.Contains(lastSkillStreams[1], "--yes") {
		t.Fatalf("the refusal does not name --yes: %s", lastSkillStreams[1])
	}
	if readSkillFile(t, shared) != "someone else's" {
		t.Fatal("a refused install changed the folder")
	}

	result := runSkillIn(t, root, exit.OK, "install", "--yes")
	if got := targetStatuses(result); got["shared"] != "installed" {
		t.Fatalf("targets = %v", got)
	}
	if !strings.Contains(readSkillFile(t, shared), "name: "+skill.Name) {
		t.Fatal("--yes did not replace the folder")
	}
}

func TestSkillInstallAsksBeforeReplacingAFolderChangedSinceItWroteIt(t *testing.T) {
	home := skillHome(t)
	root := t.TempDir()
	runSkillIn(t, root, exit.OK, "install")
	shared := filepath.Join(home, ".agents", "skills", skill.Name)
	if err := os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	runSkillIn(t, root, exit.Usage, "install", "--no-input")
	runSkillIn(t, root, exit.Usage, "update", "--no-input")
	if readSkillFile(t, shared) != "edited" {
		t.Fatal("a refused install changed the edited folder")
	}
}

func TestSkillUpdateRewritesAnOlderCopy(t *testing.T) {
	home := skillHome(t)
	root := t.TempDir()
	runSkillIn(t, root, exit.OK, "install")

	// An older CLI's copy: other files, recorded with their own hash.
	shared := filepath.Join(home, ".agents", "skills", skill.Name)
	if err := os.WriteFile(filepath.Join(shared, "SKILL.md"), []byte("older"), 0o644); err != nil {
		t.Fatal(err)
	}
	older, err := skill.Hash(os.DirFS(shared))
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(root, "skills.json")
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	embedded, err := skill.EmbeddedHash()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath,
		[]byte(strings.ReplaceAll(string(record), embedded, older)), 0o600); err != nil {
		t.Fatal(err)
	}

	result := runSkillIn(t, root, exit.OK, "update")
	if got := targetStatuses(result); got["shared"] != "updated" {
		t.Fatalf("targets = %v, want shared updated", got)
	}
	if !strings.Contains(readSkillFile(t, shared), "name: "+skill.Name) {
		t.Fatal("update did not rewrite the folder")
	}
}

func TestSkillUpdateAndDeleteNeedAnInstall(t *testing.T) {
	skillHome(t)
	root := t.TempDir()
	for _, command := range []string{"update", "delete"} {
		runSkillIn(t, root, exit.NotFound, command, "--yes")
		if !strings.Contains(lastSkillStreams[1], "choreo skill install") {
			t.Fatalf("%s's refusal does not name choreo skill install: %s", command, lastSkillStreams[1])
		}
	}
}

func TestSkillDeleteRemovesOnlyWhatItInstalled(t *testing.T) {
	home := skillHome(t, ".claude")
	other := filepath.Join(home, ".agents", "skills", "another-skill")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	runSkillIn(t, root, exit.OK, "install")

	runSkillIn(t, root, exit.Usage, "delete", "--no-input")
	result := runSkillIn(t, root, exit.OK, "delete", "--yes")
	if got := targetStatuses(result); got["shared"] != "deleted" || got["claude-code"] != "deleted" {
		t.Fatalf("targets = %v", got)
	}
	for _, folder := range []string{
		filepath.Join(home, ".agents", "skills", skill.Name),
		filepath.Join(home, ".claude", "skills", skill.Name),
		filepath.Join(root, "skills.json"),
	} {
		if _, err := os.Stat(folder); !os.IsNotExist(err) {
			t.Fatalf("%s is left behind: %v", folder, err)
		}
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("delete touched another skill: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".agents", "skills"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("~/.agents/skills holds %d entries, want only another-skill", len(entries))
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills")); !os.IsNotExist(err) {
		t.Fatalf("the empty skills folder install made in ~/.claude is left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude")); err != nil {
		t.Fatalf("delete removed Claude Code's own folder: %v", err)
	}
}

func TestSkillDeleteLeavesNothingInAnEmptyHome(t *testing.T) {
	home := skillHome(t)
	root := t.TempDir()
	runSkillIn(t, root, exit.OK, "install")
	runSkillIn(t, root, exit.OK, "delete", "--yes")
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("the home folder holds %v after delete, want nothing", entries)
	}
}

func TestSkillInstallAgentFlag(t *testing.T) {
	skillHome(t, ".codex")
	runSkillIn(t, t.TempDir(), exit.NotFound, "install", "--agent", "claude-code")
	if !strings.Contains(lastSkillStreams[1], "shell.agent_not_found") {
		t.Fatalf("stderr: %s", lastSkillStreams[1])
	}
	runSkillIn(t, t.TempDir(), exit.Usage, "install", "--agent", "vim")

	result := runSkillIn(t, t.TempDir(), exit.OK, "install", "--agent", "codex")
	if got := targetStatuses(result); len(got) != 1 || got["shared"] != "installed" {
		t.Fatalf("targets = %v", got)
	}
}

func TestSkillInstallTableEndsWithRestartingTheAgent(t *testing.T) {
	skillHome(t, ".claude")
	shell, out, errOut := newShell(t)
	if code := shell.Run([]string{"skill", "install"}); code != exit.OK {
		t.Fatalf("exit %d; stderr: %s", code, errOut)
	}
	for _, want := range []string{"Coding agents", "Claude Code", "installed",
		"Next  Restart your coding agent, then ask it to deploy a Choreo Cloud sample."} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("table lacks %q:\n%s", want, out)
		}
	}
	if code := shell.Run([]string{"skill", "install"}); code != exit.OK {
		t.Fatalf("exit %d; stderr: %s", code, errOut)
	}
	if strings.Count(out.String(), "Next  ") != 1 {
		t.Fatalf("an install that changed nothing still says to restart:\n%s", out)
	}
}

func TestVersionNamesTheEmbeddedSkill(t *testing.T) {
	shell, out, errOut := newShell(t)
	if code := shell.Run([]string{"version", "--output", "json"}); code != exit.OK {
		t.Fatalf("exit %d; stderr: %s", code, errOut)
	}
	var report struct {
		Skill struct{ Name, Commit string } `json:"skill"`
	}
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	source, err := skill.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if report.Skill.Name != skill.Name || report.Skill.Commit != source.Commit {
		t.Fatalf("version reports skill %+v, want %s at %s", report.Skill, skill.Name, source.Commit)
	}
}

func TestDoctorReportsAnOlderSkill(t *testing.T) {
	skillHome(t)
	root := t.TempDir()
	doctorSkill := func() (status, recovery string, found bool) {
		t.Helper()
		shell, out, _ := newShell(t)
		shell.StateRoot = root
		shell.Run([]string{"doctor", "--output", "json"})
		var report struct {
			Checks []struct{ Check, Status, Recovery string } `json:"checks"`
		}
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatalf("doctor output is not JSON: %v\n%s", err, out)
		}
		for _, check := range report.Checks {
			if check.Check == "skill" {
				return check.Status, check.Recovery, true
			}
		}
		return "", "", false
	}
	if _, _, found := doctorSkill(); found {
		t.Fatal("doctor reports a skill that was never installed")
	}
	runSkillIn(t, root, exit.OK, "install")
	if status, _, _ := doctorSkill(); status != "pass" {
		t.Fatalf("a current skill reports %q, want pass", status)
	}
	embedded, err := skill.EmbeddedHash()
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(root, "skills.json")
	record, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath,
		[]byte(strings.ReplaceAll(string(record), embedded, "older")), 0o600); err != nil {
		t.Fatal(err)
	}
	if status, recovery, _ := doctorSkill(); status != "differs" || recovery != "Run choreo skill update." {
		t.Fatalf("an older skill reports %q, %q", status, recovery)
	}
}
