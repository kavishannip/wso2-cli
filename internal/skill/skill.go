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

// Package skill holds the choreo-cli skill this binary installs into a
// coding agent, and the record of where that copy came from.
//
// The skill is edited only in wso2/agent-skills. make sync-skill copies it from
// a pinned commit into embedded/, and writes embedded/source.json with the
// commit and the copy's hash. A test fails when the files and the hash
// disagree, so the copy is never edited by hand. See ADR 0031.
package skill

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"sync"
)

// Name is the skill's name: its folder in every coding agent's skills
// directory, and the name its SKILL.md declares.
const Name = "choreo-cli"

//go:embed all:embedded/choreo-cli embedded/source.json
var embedded embed.FS

// Source is where the embedded copy came from, as embedded/source.json
// records it.
type Source struct {
	// Repository is the repository the skill was copied from.
	Repository string `json:"repository"`
	// Commit is the full commit the copy was taken at.
	Commit string `json:"commit"`
	// Path is the skill's folder in that repository.
	Path string `json:"path"`
	// Hash is Hash over the copied files.
	Hash string `json:"hash"`
}

// ShortCommit is the commit as a person reads it.
func (s Source) ShortCommit() string {
	if len(s.Commit) > 7 {
		return s.Commit[:7]
	}
	return s.Commit
}

// Files is the skill folder's contents, rooted at the folder itself.
func Files() fs.FS {
	files, err := fs.Sub(embedded, "embedded/"+Name)
	if err != nil {
		// fs.Sub fails only on an invalid path, and this one is a constant.
		panic(err)
	}
	return files
}

// Embedded reports where the embedded copy came from.
func Embedded() (Source, error) {
	data, err := embedded.ReadFile("embedded/source.json")
	if err != nil {
		return Source{}, err
	}
	var source Source
	if err := json.Unmarshal(data, &source); err != nil {
		return Source{}, fmt.Errorf("skill: embedded/source.json: %w", err)
	}
	return source, nil
}

var embeddedHash = sync.OnceValues(func() (string, error) { return Hash(Files()) })

// EmbeddedHash is Hash over the files this binary carries: what every folder
// it writes holds. It equals Source.Hash, which a test checks; the files
// themselves are what a written folder is compared with.
func EmbeddedHash() (string, error) {
	return embeddedHash()
}

// Hash is the SHA-256 of a manifest of the folder's regular files: one
// "<sha256>  <path>" line per file, sorted by slash-separated path, as
// sha256sum writes them. Anything other than a regular file or a directory,
// such as a link, makes the folder unhashable, so it never matches.
func Hash(folder fs.FS) (string, error) {
	var paths []string
	err := fs.WalkDir(folder, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			return nil
		case entry.Type().IsRegular():
			paths = append(paths, name)
			return nil
		default:
			return fmt.Errorf("skill: %s is not a regular file", path.Clean(name))
		}
	})
	if err != nil {
		return "", err
	}
	sort.Strings(paths)
	manifest := sha256.New()
	for _, name := range paths {
		file, err := folder.Open(name)
		if err != nil {
			return "", err
		}
		sum := sha256.New()
		_, err = io.Copy(sum, file)
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(manifest, "%s  %s\n", hex.EncodeToString(sum.Sum(nil)), name)
	}
	return hex.EncodeToString(manifest.Sum(nil)), nil
}
