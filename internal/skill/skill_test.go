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

package skill

import (
	"io/fs"
	"strings"
	"testing"
)

// TestTheEmbeddedSkillIsTheSyncedCopy fails when a file under embedded/ was
// edited, added or removed by hand. The skill is edited in wso2/agent-skills
// and copied here by make sync-skill, which records the hash this checks.
func TestTheEmbeddedSkillIsTheSyncedCopy(t *testing.T) {
	source, err := Embedded()
	if err != nil {
		t.Fatal(err)
	}
	if source.Commit == "" || source.Repository == "" || source.Path == "" {
		t.Fatalf("embedded/source.json is incomplete: %+v", source)
	}
	hash, err := Hash(Files())
	if err != nil {
		t.Fatal(err)
	}
	if hash != source.Hash {
		t.Fatalf("the files under internal/skill/embedded/%s hash to %s, but source.json records %s.\n"+
			"Edit the skill in wso2/agent-skills and run make sync-skill SKILL_COMMIT=<commit>.",
			Name, hash, source.Hash)
	}
}

func TestTheEmbeddedSkillDeclaresItsName(t *testing.T) {
	data, err := fs.ReadFile(Files(), "SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if want := "\nname: " + Name + "\n"; !strings.Contains(string(data), want) {
		t.Fatalf("SKILL.md does not declare %q", want)
	}
}
