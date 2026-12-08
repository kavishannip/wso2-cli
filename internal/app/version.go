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
	"fmt"

	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/internal/skill"
	shellversion "github.com/wso2/wso2-cli/internal/version"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// version reports the shell, protocol, platform, embedded skill, and installed
// module versions from local state.
//
// It reads receipts only. It never launches a module and never opens a network
// connection, so inventory is safe and works offline. A broken installation
// becomes a diagnostic on standard error rather than a failed command, so the
// remaining inventory still reports.
func (s Shell) version(args []string, mode output.Mode) error {
	if len(args) > 0 {
		return problem.New(problem.CategoryUsage, "shell.unexpected_argument",
			fmt.Sprintf("choreo version takes no arguments, got %q", args[0])).
			WithRecovery("Run choreo version.")
	}

	info := shellversion.Current()
	embedded, err := skill.Embedded()
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return s.versionJSON(info, embedded)
	}
	if err := output.Fields(s.Streams.Out, [][2]string{
		{"Choreo CLI", info.Shell},
		{"Protocol", info.Protocol},
		{"Platform", info.Platform},
		{"Skill", fmt.Sprintf("%s from agent-skills@%s", skill.Name, embedded.ShortCommit())},
	}); err != nil {
		return err
	}

	store, err := s.store()
	if err != nil {
		return err
	}
	installed, problems, err := store.Inventory()
	if err != nil {
		return err
	}

	if _, err := fmt.Fprint(s.Streams.Out, "\nInstalled modules\n"); err != nil {
		return err
	}
	if len(installed) == 0 {
		if _, err := fmt.Fprintln(s.Streams.Out, "No products are installed."); err != nil {
			return err
		}
	} else {
		table := output.NewTable("name", "version", "platform")
		for _, entry := range installed {
			table.Append(entry.Namespace, "v"+entry.Version, entry.Platform.String())
		}
		if err := table.Render(s.Streams.Out); err != nil {
			return err
		}
	}

	for _, broken := range problems {
		output.Diagnostic(s.Streams.Err, broken.Problem)
	}
	return nil
}

// versionReport is choreo version as JSON.
type versionReport struct {
	Shell    string          `json:"shell"`
	Protocol string          `json:"protocol"`
	Platform string          `json:"platform"`
	Skill    versionSkill    `json:"skill"`
	Modules  []versionModule `json:"modules"`
}

// versionSkill is the choreo-cli skill this binary ships, which choreo skill
// install writes: the agent-skills commit it was copied from.
type versionSkill struct {
	Name   string `json:"name"`
	Commit string `json:"commit"`
}

type versionModule struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

func (s Shell) versionJSON(info shellversion.Info, embedded skill.Source) error {
	report := versionReport{Shell: info.Shell, Protocol: info.Protocol, Platform: info.Platform,
		Skill: versionSkill{Name: skill.Name, Commit: embedded.Commit}, Modules: []versionModule{}}
	store, err := s.store()
	if err != nil {
		return err
	}
	installed, problems, err := store.Inventory()
	if err != nil {
		return err
	}
	for _, entry := range installed {
		report.Modules = append(report.Modules, versionModule{Name: entry.Namespace,
			Version: entry.Version, Platform: entry.Platform.String()})
	}
	for _, broken := range problems {
		output.Diagnostic(s.Streams.Err, broken.Problem)
	}
	return encodeJSON(s.Streams.Out, report)
}
