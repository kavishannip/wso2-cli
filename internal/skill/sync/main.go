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

// Command sync copies the choreo-cli skill from a pinned wso2/agent-skills
// commit into internal/skill/embedded, and records the commit and the copy's
// hash in internal/skill/embedded/source.json. make sync-skill runs it.
//
//	go run ./internal/skill/sync -commit <commit> [-repository <url or path>]
//
// It runs git to fetch exactly that commit, so what is copied is what the
// commit holds, not a working tree. The evals folder is left out: it tests
// the skill and is no part of what a coding agent reads.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/wso2/wso2-cli/internal/skill"
)

const (
	defaultRepository = "https://github.com/wso2/agent-skills.git"
	skillPath         = "plugins/" + skill.Name + "/skills/" + skill.Name
	embeddedDir       = "internal/skill/embedded"
)

// leftOut are the folders under the skill that are not copied.
var leftOut = map[string]bool{"evals": true}

var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

func main() {
	commit := flag.String("commit", "", "The full agent-skills commit to copy the skill from.")
	repository := flag.String("repository", defaultRepository, "The agent-skills repository: a URL or a local clone.")
	flag.Parse()
	if err := sync(*repository, *commit); err != nil {
		fmt.Fprintln(os.Stderr, "sync-skill:", err)
		os.Exit(1)
	}
}

func sync(repository, commit string) error {
	if !fullCommit.MatchString(commit) {
		return fmt.Errorf("-commit must be a full 40-character commit, got %q", commit)
	}
	if _, err := os.Stat(embeddedDir); err != nil {
		return fmt.Errorf("run this from the repository root: %w", err)
	}
	checkout, err := os.MkdirTemp("", "choreo-skill-sync-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(checkout) }()
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"fetch", "--quiet", "--depth", "1", repository, commit},
		{"-c", "advice.detachedHead=false", "checkout", "--quiet", "FETCH_HEAD"},
	} {
		run := exec.Command("git", args...)
		run.Dir = checkout
		run.Stderr = os.Stderr
		if err := run.Run(); err != nil {
			return fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
	}

	target := filepath.Join(embeddedDir, skill.Name)
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	source := os.DirFS(filepath.Join(checkout, filepath.FromSlash(skillPath)))
	err = fs.WalkDir(source, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && leftOut[name] {
			return fs.SkipDir
		}
		destination := filepath.Join(target, filepath.FromSlash(name))
		if entry.IsDir() {
			return os.MkdirAll(destination, 0o755)
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s/%s is not a regular file", skillPath, name)
		}
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, data, 0o644)
	})
	if err != nil {
		return err
	}

	hash, err := skill.Hash(os.DirFS(target))
	if err != nil {
		return err
	}
	record, err := json.MarshalIndent(skill.Source{
		Repository: strings.TrimSuffix(repositoryName(repository), ".git"),
		Commit:     commit, Path: skillPath, Hash: hash,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(embeddedDir, "source.json"), append(record, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("Copied %s at %s into %s (hash %s).\n", skillPath, commit[:7], target, hash[:12])
	return nil
}

// repositoryName records a GitHub URL as it is, and a local clone as the
// repository it stands for, so source.json never names a path on one machine.
func repositoryName(repository string) string {
	if strings.Contains(repository, "://") || strings.HasPrefix(repository, "git@") {
		return repository
	}
	return strings.TrimSuffix(defaultRepository, ".git")
}
