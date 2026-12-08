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

package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/internal/atomicfile"
	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/internal/skill"
	shellversion "github.com/wso2/wso2-cli/internal/version"
	"github.com/wso2/wso2-cli/sdk/cobratree"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// choreo skill installs the choreo-cli skill, embedded in this binary, into
// the coding agents on this machine (ADR 0031). It copies the folder, never
// links it, and only at user scope:
//
//   - always into ~/.agents/skills, which Codex, Cursor, Gemini CLI and
//     Copilot read;
//   - into Claude Code's own skills folder when Claude Code's folder exists,
//     unless a choreo-cli plugin is already installed there.
//
// Every folder it writes is recorded in skills.json in the state root, and
// update and delete touch only those.

const (
	skillRecordFile = "skills.json"
	skillNext       = "Restart your coding agent, then ask it to deploy a Choreo Cloud sample."
	skillUsage      = "Run choreo skill install [--agent <agent>] [--yes]."
)

// The statuses a target reports.
const (
	skillInstalled = "installed"
	skillUpdated   = "updated"
	skillUnchanged = "unchanged"
	skillSkipped   = "skipped"
	skillDeleted   = "deleted"
)

// The two folders a skill is written to, as the agent field names them.
const (
	targetClaudeCode = "claude-code"
	targetShared     = "shared"
)

// codingAgent is one coding agent choreo skill recognizes by its home folder.
type codingAgent struct {
	id, name string
	// home is the agent's folder, which tells it is installed.
	home func(userHome string) string
	// target is the skills folder it reads the skill from.
	target string
}

func claudeConfigDir(userHome string) string {
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(userHome, ".claude")
}

func dotFolder(name string) func(string) string {
	return func(userHome string) string { return filepath.Join(userHome, name) }
}

var codingAgents = []codingAgent{
	{id: "claude-code", name: "Claude Code", home: claudeConfigDir, target: targetClaudeCode},
	{id: "codex", name: "Codex", home: dotFolder(".codex"), target: targetShared},
	{id: "cursor", name: "Cursor", home: dotFolder(".cursor"), target: targetShared},
	{id: "gemini-cli", name: "Gemini CLI", home: dotFolder(".gemini"), target: targetShared},
	{id: "copilot", name: "Copilot", home: dotFolder(".copilot"), target: targetShared},
}

func codingAgentIDs() []string {
	ids := make([]string, 0, len(codingAgents))
	for _, agent := range codingAgents {
		ids = append(ids, agent.id)
	}
	return ids
}

// skillTarget is one folder the skill is or would be written to.
type skillTarget struct {
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Status string `json:"status"`
}

// skillReport is what every choreo skill command returns.
type skillReport struct {
	Skill   string        `json:"skill"`
	Version string        `json:"version"`
	Source  string        `json:"source"`
	Agents  []string      `json:"agents"`
	Targets []skillTarget `json:"targets"`
}

// skillRecord is skills.json: every folder this CLI wrote a skill into.
type skillRecord struct {
	Installs []skillInstall `json:"installs"`
}

// skillInstall is one folder written, with what was written into it.
type skillInstall struct {
	Skill  string `json:"skill"`
	Agent  string `json:"agent"`
	Path   string `json:"path"`
	Hash   string `json:"hash"`
	Commit string `json:"commit"`
	// Version is the CLI version that wrote it, which the skill ships with.
	Version string `json:"version"`
}

func (s Shell) skillCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "skill",
		Short: "Install, update, and delete the choreo-cli skill for your coding agents.",
		Args:  noArguments(skillUsage),
		RunE: func(command *cobra.Command, args []string) error {
			return command.Help()
		},
	}
	command.AddCommand(s.skillInstallCommand(), s.skillUpdateCommand(), s.skillDeleteCommand())
	return command
}

func (s Shell) skillInstallCommand() *cobra.Command {
	var agents []string
	var yes bool
	command := &cobra.Command{
		Use:   "install",
		Short: "Install the choreo-cli skill into the coding agents on this machine.",
		Long: "Install the choreo-cli skill, the version this CLI ships with, into the coding agents on this " +
			"machine. It is copied into ~/.agents/skills (Codex, Cursor, Gemini CLI, Copilot) and, when " +
			"Claude Code is installed, into Claude Code's skills folder. A choreo-cli folder this CLI did not " +
			"write, or one changed since, is replaced only after asking, or with --yes.",
		Args: noArguments(skillUsage),
		RunE: func(command *cobra.Command, args []string) error {
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			return s.skillInstall(mode, agents, yes)
		},
	}
	command.Flags().StringSliceVar(&agents, "agent", nil,
		"Install for this coding agent only: "+strings.Join(codingAgentIDs(), ", ")+". Repeatable.")
	command.Flags().BoolVar(&yes, "yes", false, "Replace a choreo-cli folder this CLI did not write, without asking.")
	cobratree.ResultFields(command, "skill", "version", "source", "agents", "targets", "next")
	return command
}

func (s Shell) skillUpdateCommand() *cobra.Command {
	var yes bool
	command := &cobra.Command{
		Use:   "update",
		Short: "Update the installed choreo-cli skill to the version this CLI ships with.",
		Args:  noArguments("Run choreo skill update [--yes]."),
		RunE: func(command *cobra.Command, args []string) error {
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			return s.skillUpdate(mode, yes)
		},
	}
	command.Flags().BoolVar(&yes, "yes", false, "Replace a skill folder changed since it was installed, without asking.")
	cobratree.ResultFields(command, "skill", "version", "source", "agents", "targets", "next")
	return command
}

func (s Shell) skillDeleteCommand() *cobra.Command {
	var yes bool
	command := &cobra.Command{
		Use:   "delete",
		Short: "Delete the choreo-cli skill folders this CLI installed.",
		Args:  noArguments("Run choreo skill delete [--yes]."),
		RunE: func(command *cobra.Command, args []string) error {
			mode, err := s.shellOutputMode(command)
			if err != nil {
				return err
			}
			return s.skillDelete(mode, yes)
		},
	}
	command.Flags().BoolVar(&yes, "yes", false, "Delete without asking.")
	cobratree.ResultFields(command, "skill", "version", "source", "agents", "targets")
	return command
}

// skillPlan is the folders one command acts on.
type skillPlan struct {
	userHome string
	source   skill.Source
	// hash is the hash of the embedded files, which every folder written holds.
	hash    string
	version string
	agents  []string
	record  skillRecord
	// claudePlugin is a choreo-cli plugin Claude Code already has, which
	// makes a copy in its skills folder load the skill twice.
	claudePlugin string
}

func (s Shell) skillPlan() (skillPlan, error) {
	userHome, err := os.UserHomeDir()
	if err != nil {
		return skillPlan{}, problem.New(problem.CategoryUsage, "shell.home_unresolved",
			"the home folder the coding agents read their skills from cannot be found: "+err.Error()).
			WithRecovery("Set HOME to your home folder.")
	}
	source, err := skill.Embedded()
	if err != nil {
		return skillPlan{}, err
	}
	hash, err := skill.EmbeddedHash()
	if err != nil {
		return skillPlan{}, err
	}
	plan := skillPlan{userHome: userHome, source: source, hash: hash, version: shellversion.Current().Shell}
	for _, agent := range codingAgents {
		if isDir(agent.home(userHome)) {
			plan.agents = append(plan.agents, agent.id)
		}
	}
	plan.claudePlugin = installedClaudePlugin(claudeConfigDir(userHome))
	root, err := s.stateRoot()
	if err != nil {
		return skillPlan{}, err
	}
	plan.record, err = readSkillRecord(root)
	return plan, err
}

func (p skillPlan) folder(target string) string {
	if target == targetClaudeCode {
		return filepath.Join(claudeConfigDir(p.userHome), "skills", skill.Name)
	}
	return filepath.Join(p.userHome, ".agents", "skills", skill.Name)
}

func (p skillPlan) recorded(path string) (skillInstall, bool) {
	for _, install := range p.record.Installs {
		if install.Skill == skill.Name && install.Path == path {
			return install, true
		}
	}
	return skillInstall{}, false
}

// installedClaudePlugin names a choreo-cli plugin in Claude Code's installed
// plugins, from whichever marketplace, or nothing.
func installedClaudePlugin(claudeDir string) string {
	data, err := os.ReadFile(filepath.Join(claudeDir, "plugins", "installed_plugins.json"))
	if err != nil {
		return ""
	}
	var installed struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(data, &installed) != nil {
		return ""
	}
	names := make([]string, 0, len(installed.Plugins))
	for name := range installed.Plugins {
		if strings.HasPrefix(name, skill.Name+"@") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (s Shell) skillInstall(mode output.Mode, agents []string, yes bool) error {
	plan, err := s.skillPlan()
	if err != nil {
		return err
	}
	targets := []string{targetShared, targetClaudeCode}
	if len(agents) > 0 {
		targets = nil
		for _, id := range agents {
			index := slices.IndexFunc(codingAgents, func(agent codingAgent) bool { return agent.id == id })
			if index < 0 {
				return problem.New(problem.CategoryUsage, "shell.invalid_argument",
					fmt.Sprintf("%q is not a coding agent choreo skill knows", id)).
					WithRecovery("Name one of " + strings.Join(codingAgentIDs(), ", ") + " with --agent.")
			}
			agent := codingAgents[index]
			if !slices.Contains(plan.agents, agent.id) {
				return problem.New(problem.CategoryNotFound, "shell.agent_not_found",
					fmt.Sprintf("%s is not installed: %s does not exist", agent.name, agent.home(plan.userHome))).
					WithRecovery("Install " + agent.name + " first, or run choreo skill install without --agent.")
			}
			if !slices.Contains(targets, agent.target) {
				targets = append(targets, agent.target)
			}
		}
	} else if !slices.Contains(plan.agents, "claude-code") {
		targets = []string{targetShared}
	}
	return s.writeSkill(mode, plan, targets, yes, "install")
}

func (s Shell) skillUpdate(mode output.Mode, yes bool) error {
	plan, err := s.skillPlan()
	if err != nil {
		return err
	}
	var targets []string
	for _, install := range plan.record.Installs {
		if install.Skill == skill.Name && !slices.Contains(targets, install.Agent) {
			targets = append(targets, install.Agent)
		}
	}
	if len(targets) == 0 {
		return skillNotInstalled()
	}
	return s.writeSkill(mode, plan, targets, yes, "update")
}

func skillNotInstalled() problem.Problem {
	return problem.New(problem.CategoryNotFound, "shell.skill_not_installed",
		"the choreo-cli skill was not installed by this CLI").
		WithRecovery("Run choreo skill install.")
}

// writeSkill copies the embedded skill into each target folder. A folder this
// CLI did not write, or one changed since, is replaced only once confirmed;
// every question is asked before anything is written.
func (s Shell) writeSkill(mode output.Mode, plan skillPlan, targets []string, yes bool, verb string) error {
	report := plan.report()
	var foreign []string
	type pending struct {
		target, path, status string
	}
	var work []pending
	for _, target := range targets {
		path := plan.folder(target)
		if target == targetClaudeCode && plan.claudePlugin != "" {
			report.Targets = append(report.Targets, skillTarget{Agent: target, Path: path, Status: skillSkipped})
			if _, err := fmt.Fprintf(s.Streams.Err,
				"Skipped %s: Claude Code already has the %s plugin, and a second copy would load the skill twice.\n",
				path, plan.claudePlugin); err != nil {
				return err
			}
			continue
		}
		status, owned, err := plan.folderState(path)
		if err != nil {
			return err
		}
		if !owned {
			foreign = append(foreign, path)
		}
		work = append(work, pending{target: target, path: path, status: status})
	}
	if len(foreign) > 0 {
		question := fmt.Sprintf("Replace %s? choreo did not install it, or it has changed since.",
			strings.Join(foreign, " and "))
		if err := s.confirmDestructive(yes, "replacing "+strings.Join(foreign, " and "), question); err != nil {
			return err
		}
	}

	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	for _, item := range work {
		if item.status != skillUnchanged {
			if err := writeSkillFolder(item.path); err != nil {
				return problem.New(problem.CategoryUsage, "shell.skill_unwritable",
					fmt.Sprintf("the skill could not be written to %s: %v", item.path, err)).
					WithRecovery("Check that you can write to " + filepath.Dir(item.path) + ", then run choreo skill " + verb + " again.")
			}
		}
		plan.remember(item.target, item.path)
		report.Targets = append(report.Targets, skillTarget{Agent: item.target, Path: item.path, Status: item.status})
	}
	if err := writeSkillRecord(root, plan.record); err != nil {
		return err
	}

	next := skillNext
	if !slices.ContainsFunc(report.Targets, func(target skillTarget) bool {
		return target.Status == skillInstalled || target.Status == skillUpdated
	}) {
		next = ""
	}
	if len(plan.agents) == 0 && verb == "install" {
		if _, err := fmt.Fprintf(s.Streams.Err,
			"No coding agent was found. The skill is in %s, which %s read once installed.\n",
			filepath.Dir(plan.folder(targetShared)), agentNames(targetShared)); err != nil {
			return err
		}
	}
	return s.renderSkillReport(mode, report, next)
}

// folderState reports what writing the skill to path would do, and whether
// the folder there is this CLI's own to overwrite.
func (p skillPlan) folderState(path string) (status string, owned bool, err error) {
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return skillInstalled, true, nil
	} else if err != nil {
		return "", false, err
	}
	current, hashErr := skill.Hash(os.DirFS(path))
	install, recorded := p.recorded(path)
	if !recorded || hashErr != nil || current != install.Hash {
		return skillInstalled, false, nil
	}
	if current == p.hash {
		return skillUnchanged, true, nil
	}
	return skillUpdated, true, nil
}

func (p *skillPlan) remember(target, path string) {
	install := skillInstall{Skill: skill.Name, Agent: target, Path: path, Hash: p.hash,
		Commit: p.source.Commit, Version: p.version}
	for i := range p.record.Installs {
		if p.record.Installs[i].Skill == skill.Name && p.record.Installs[i].Path == path {
			p.record.Installs[i] = install
			return
		}
	}
	p.record.Installs = append(p.record.Installs, install)
}

func (p skillPlan) report() skillReport {
	agents := p.agents
	if agents == nil {
		agents = []string{}
	}
	return skillReport{Skill: skill.Name, Version: p.version,
		Source: "agent-skills@" + p.source.ShortCommit(), Agents: agents, Targets: []skillTarget{}}
}

func (s Shell) skillDelete(mode output.Mode, yes bool) error {
	plan, err := s.skillPlan()
	if err != nil {
		return err
	}
	var installs, kept []skillInstall
	for _, install := range plan.record.Installs {
		if install.Skill == skill.Name {
			installs = append(installs, install)
		} else {
			kept = append(kept, install)
		}
	}
	if len(installs) == 0 {
		return skillNotInstalled()
	}
	paths := make([]string, 0, len(installs))
	changed := false
	for _, install := range installs {
		paths = append(paths, install.Path)
		if current, err := skill.Hash(os.DirFS(install.Path)); err == nil && current != install.Hash {
			changed = true
		}
	}
	question := fmt.Sprintf("Delete %s?", strings.Join(paths, " and "))
	if changed {
		question = fmt.Sprintf("Delete %s? Files in it changed since choreo installed it.", strings.Join(paths, " and "))
	}
	if err := s.confirmDestructive(yes, "deleting the choreo-cli skill", question); err != nil {
		return err
	}
	report := plan.report()
	for _, install := range installs {
		if err := os.RemoveAll(install.Path); err != nil {
			return problem.New(problem.CategoryUsage, "shell.skill_unwritable",
				fmt.Sprintf("%s could not be deleted: %v", install.Path, err)).
				WithRecovery("Check that you can write to " + filepath.Dir(install.Path) + ", then run choreo skill delete again.")
		}
		removeEmptyParents(install.Path, plan.userHome)
		report.Targets = append(report.Targets, skillTarget{Agent: install.Agent, Path: install.Path, Status: skillDeleted})
	}
	root, err := s.stateRoot()
	if err != nil {
		return err
	}
	if err := writeSkillRecord(root, skillRecord{Installs: kept}); err != nil {
		return err
	}
	return s.renderSkillReport(mode, report, "")
}

// removeEmptyParents removes the skills folder that held a deleted skill, and
// the .agents folder above it, when install left them and nothing else is in
// them, so a delete leaves nothing behind. os.Remove refuses a folder that is
// not empty, and the home folder and an agent's own folder are never reached.
func removeEmptyParents(path, userHome string) {
	skills := filepath.Dir(path)
	if filepath.Base(skills) != "skills" || os.Remove(skills) != nil {
		return
	}
	if agents := filepath.Dir(skills); agents == filepath.Join(userHome, ".agents") {
		_ = os.Remove(agents)
	}
}

func agentNames(target string) string {
	var names []string
	for _, agent := range codingAgents {
		if agent.target == target {
			names = append(names, agent.name)
		}
	}
	return strings.Join(names, ", ")
}

func (s Shell) renderSkillReport(mode output.Mode, report skillReport, next string) error {
	if mode == output.ModeJSON {
		return encodeJSONWithNext(s.Streams.Out, report, next)
	}
	found := "none"
	if len(report.Agents) > 0 {
		var names []string
		for _, id := range report.Agents {
			index := slices.IndexFunc(codingAgents, func(agent codingAgent) bool { return agent.id == id })
			names = append(names, codingAgents[index].name)
		}
		found = strings.Join(names, ", ")
	}
	if err := output.Fields(s.Streams.Out, [][2]string{
		{"Skill", report.Skill},
		{"Version", report.Version + " (" + report.Source + ")"},
		{"Coding agents", found},
	}); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(s.Streams.Out); err != nil {
		return err
	}
	table := output.NewTable("agent", "path", "status")
	for _, target := range report.Targets {
		agent := "Claude Code"
		if target.Agent == targetShared {
			agent = agentNames(targetShared)
		}
		table.Append(agent, target.Path, target.Status)
	}
	if err := table.Render(s.Streams.Out); err != nil {
		return err
	}
	return output.NextStep(s.Streams.Out, next)
}

// writeSkillFolder replaces the folder at path with the embedded skill. The
// copy is assembled beside it and renamed into place, so an agent never reads
// half a skill; the folder it replaces is moved aside first and deleted last.
func writeSkillFolder(path string) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(parent, "."+skill.Name+"-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staged) }()
	files := skill.Files()
	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		destination := filepath.Join(staged, filepath.FromSlash(name))
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		data, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o644)
	})
	if err != nil {
		return err
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}
	previous := ""
	if _, err := os.Lstat(path); err == nil {
		previous = staged + ".previous"
		if err := os.Rename(path, previous); err != nil {
			return err
		}
	}
	if err := os.Rename(staged, path); err != nil {
		if previous != "" {
			_ = os.Rename(previous, path)
		}
		return err
	}
	if previous != "" {
		return os.RemoveAll(previous)
	}
	return nil
}

func readSkillRecord(root string) (skillRecord, error) {
	var record skillRecord
	path := filepath.Join(root, skillRecordFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return record, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &record)
	}
	if err != nil {
		return record, problem.New(problem.CategoryUsage, "shell.skill_record_unreadable",
			fmt.Sprintf("%s cannot be read: %v", path, err)).
			WithRecovery("Move " + path + " aside, then run choreo skill install.")
	}
	return record, nil
}

// writeSkillRecord writes skills.json, or deletes it when it records nothing,
// which is how the installers tell that no skill is installed.
func writeSkillRecord(root string, record skillRecord) error {
	path := filepath.Join(root, skillRecordFile)
	if len(record.Installs) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(path, append(data, '\n'), 0o600)
}

// skillStatus is the installed skill as choreo version and choreo doctor
// report it: whether it is installed, and the folders that hold another
// version than this CLI ships.
func (s Shell) skillStatus(root string) (installed bool, stale []skillInstall, err error) {
	record, err := readSkillRecord(root)
	if err != nil {
		return false, nil, err
	}
	hash, err := skill.EmbeddedHash()
	if err != nil {
		return false, nil, err
	}
	for _, install := range record.Installs {
		if install.Skill != skill.Name {
			continue
		}
		installed = true
		if install.Hash != hash {
			stale = append(stale, install)
		}
	}
	return installed, stale, nil
}
