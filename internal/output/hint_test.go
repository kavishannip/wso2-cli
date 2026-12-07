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

package output

import (
	"bytes"
	"testing"
)

func TestHintMarksCommandsInsideSentences(t *testing.T) {
	t.Setenv("FORCE_COLOR", "")
	cases := map[string]string{
		"Run choreo login.": "Run `choreo login`.",
		"Run choreo login to establish a session for this context.":                              "Run `choreo login` to establish a session for this context.",
		"Run choreo login to authorize every product, or choreo login --only <product> for one.": "Run `choreo login` to authorize every product, or `choreo login --only <product>` for one.",
		"Create the account first with choreo identity connect <login-provider-url> [--account <name>], then run this command again; or pass --login-provider <issuer-url> naming an account that exists. choreo account list shows them.": "Create the account first with `choreo identity connect <login-provider-url> [--account <name>]`, then run this command again; or pass --login-provider <issuer-url> naming an account that exists. `choreo account list` shows them.",
		"Run choreo identity --help to see what this module can do at http://localhost:8501.":              "Run `choreo identity --help` to see what this module can do at http://localhost:8501.",
		"Run choreo context create <name> --account <account> [--organization <name>] [--project <name>].": "Run `choreo context create <name> --account <account> [--organization <name>] [--project <name>]`.",
		"Run choreo logout [--context <name>] [--output table|json].":                                      "Run `choreo logout [--context <name>] [--output table|json]`.",
		"Nothing holds a session until choreo login has established one.":                                  "Nothing holds a session until `choreo login` has established one.",
		"Run choreo login --context demo":                                                                  "Run `choreo login --context demo`",
		"Run choreo apim api deploy MockAPI/1.0.0.":                                                        "Run `choreo apim api deploy MockAPI/1.0.0`.",
		"The Choreo CLI names no command here.":                                                            "The Choreo CLI names no command here.",
		"Did you mean choreo reference status?":                                                            "Did you mean `choreo reference status`?",
		"Valid keys: output, catalog-origin.":                                                              "Valid keys: output, catalog-origin.",
	}
	for text, want := range cases {
		if got := Hint(&bytes.Buffer{}, text); got != want {
			t.Errorf("Hint(%q)\n got  %q\n want %q", text, got, want)
		}
	}
}

func TestHintColorsCommandsWhereColorIsForced(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "1")
	want := "Run " + commandStyle + "choreo login" + resetStyle + "."
	if got := Hint(&bytes.Buffer{}, "Run choreo login."); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	// NO_COLOR outranks FORCE_COLOR.
	t.Setenv("NO_COLOR", "1")
	if got := Hint(&bytes.Buffer{}, "Run choreo login."); got != "Run `choreo login`." {
		t.Errorf("NO_COLOR ignored: %q", got)
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "0")
	if got := Hint(&bytes.Buffer{}, "Run choreo login."); got != "Run `choreo login`." {
		t.Errorf("FORCE_COLOR=0 forced color: %q", got)
	}
}

func TestSubtleDimsOnlyWhereColorShows(t *testing.T) {
	const link = "https://idp.example/authorize?state=x"
	var buffer bytes.Buffer
	t.Setenv("NO_COLOR", "")
	t.Setenv("FORCE_COLOR", "")
	if got := Subtle(&buffer, link); got != link {
		t.Errorf("without color: %q", got)
	}
	t.Setenv("FORCE_COLOR", "1")
	if got := Subtle(&buffer, link); got != "\x1b[90m"+link+"\x1b[0m" {
		t.Errorf("with color: %q", got)
	}
	t.Setenv("NO_COLOR", "1")
	if got := Subtle(&buffer, link); got != link {
		t.Errorf("under NO_COLOR: %q", got)
	}
}
