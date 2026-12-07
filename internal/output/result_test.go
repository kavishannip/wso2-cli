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

package output_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/output"
	"github.com/wso2/wso2-cli/sdk/result"
)

// statusResult is the reference status shape both renderers must agree on.
func statusResult() result.Result {
	return result.New("reference.status/v1").
		With("organization", "Organization", "acme").
		With("service", "Service", "reference").
		With("status", "Status", "operational").
		With("checkedAt", "Checked at", "2026-07-27T09:30:00Z")
}

func render(t *testing.T, mode output.Mode, produced result.Result) string {
	t.Helper()
	var out bytes.Buffer
	if err := output.Result(&out, mode, produced); err != nil {
		t.Fatalf("rendering %s output: %v", mode, err)
	}
	return out.String()
}

func TestTableOutputLabelsEveryFieldAndReportsItsValue(t *testing.T) {
	rendered := render(t, output.ModeTable, statusResult())

	lines := strings.Split(strings.TrimRight(rendered, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("the table has %d lines, want a header and one row:\n%s", len(lines), rendered)
	}
	for _, want := range []string{"ORGANIZATION", "SERVICE", "STATUS", "CHECKED AT"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the header does not contain %q:\n%s", want, rendered)
		}
	}
	for _, want := range []string{"acme", "reference", "operational", "2026-07-27T09:30:00Z"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("the row does not contain %q:\n%s", want, rendered)
		}
	}
}

func TestJSONOutputKeepsTheModulesFieldOrder(t *testing.T) {
	// A Go map would sort the keys and lose the order the module chose, so
	// the document is assembled field by field.
	rendered := render(t, output.ModeJSON, statusResult())

	decoder := json.NewDecoder(strings.NewReader(rendered))
	if _, err := decoder.Token(); err != nil {
		t.Fatalf("the document does not open an object: %v\n%s", err, rendered)
	}
	var keys []string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			t.Fatalf("reading a key: %v", err)
		}
		keys = append(keys, key.(string))
		if _, err := decoder.Token(); err != nil {
			t.Fatalf("reading a value: %v", err)
		}
	}

	want := []string{"organization", "service", "status", "checkedAt"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("JSON keys are %v, want %v", keys, want)
	}
}

func TestJSONOutputIsAValidDocumentEndingInOneNewline(t *testing.T) {
	rendered := render(t, output.ModeJSON, statusResult())

	var decoded map[string]string
	if err := json.Unmarshal([]byte(rendered), &decoded); err != nil {
		t.Fatalf("the document is not valid JSON: %v\n%s", err, rendered)
	}
	if decoded["status"] != "operational" {
		t.Errorf("status is %q, want %q", decoded["status"], "operational")
	}
	if !strings.HasSuffix(rendered, "}\n") || strings.HasSuffix(rendered, "}\n\n") {
		t.Errorf("the document does not end in exactly one newline:\n%q", rendered)
	}
}

func TestJSONOutputEscapesValuesRatherThanBreakingTheDocument(t *testing.T) {
	// Field names and values come from a module, so a value containing a quote
	// or a newline must not be able to produce an unparseable document.
	hostile := result.New("reference.status/v1").
		With("status", "Status", "\"operational\"\nand more").
		With("note\"key", "Note", "tab\there")

	rendered := render(t, output.ModeJSON, hostile)

	var decoded map[string]string
	if err := json.Unmarshal([]byte(rendered), &decoded); err != nil {
		t.Fatalf("a module value broke the document: %v\n%s", err, rendered)
	}
	if decoded["status"] != "\"operational\"\nand more" {
		t.Errorf("status round-tripped as %q, want the module's value", decoded["status"])
	}
	if decoded["note\"key"] != "tab\there" {
		t.Errorf("the escaped key round-tripped as %q", decoded["note\"key"])
	}
}

func TestBothRenderingsReportTheSameValues(t *testing.T) {
	produced := statusResult()
	table := render(t, output.ModeTable, produced)

	var decoded map[string]string
	if err := json.Unmarshal([]byte(render(t, output.ModeJSON, produced)), &decoded); err != nil {
		t.Fatalf("the JSON document is invalid: %v", err)
	}
	for _, field := range produced.Fields {
		if decoded[field.Name] != field.Value {
			t.Errorf("JSON reports %s as %q, want %q", field.Name, decoded[field.Name], field.Value)
		}
		if !strings.Contains(table, field.Value) {
			t.Errorf("the table does not report the %s value %q:\n%s", field.Name, field.Value, table)
		}
	}
}

func TestAFieldWithoutALabelIsStillNamedInTheTable(t *testing.T) {
	rendered := render(t, output.ModeTable, result.New("probe/v1").With("checkedAt", "", "now"))

	if !strings.Contains(rendered, "CHECKEDAT") {
		t.Errorf("an unlabelled field is not named in the table:\n%s", rendered)
	}
}

func TestParseModeAcceptsOnlyTheRenderingsTheShellSupports(t *testing.T) {
	for _, mode := range output.Modes() {
		if parsed, ok := output.ParseMode(string(mode)); !ok || parsed != mode {
			t.Errorf("ParseMode(%q) = %q, %v; want the mode itself", mode, parsed, ok)
		}
	}
	for _, unsupported := range []string{"yaml", "", "TABLE", "json ", "text"} {
		if _, ok := output.ParseMode(unsupported); ok {
			t.Errorf("ParseMode accepted the unsupported mode %q", unsupported)
		}
	}
}

// TestANextFieldRendersAsATrailingLine pins the one field the table does not
// hold as a column. A module says what a user most likely runs next in a field
// named next; a full command there would stretch every column, so it is a line
// after the table in table mode, and in JSON it is the list of commands the
// sentence named, which is what a script runs.
func TestANextFieldRendersAsATrailingLine(t *testing.T) {
	produced := result.New("x.y/v1").
		With("count", "Count", "1").
		With("next", "Next", "Run choreo apim api deploy MockAPI/1.0.0.")
	var out bytes.Buffer
	if err := output.Result(&out, output.ModeTable, produced); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Contains(strings.SplitN(text, "\n", 2)[0], "NEXT") {
		t.Errorf("next was rendered as a column:\n%s", text)
	}
	if !strings.HasSuffix(text, "\nNext  Run `choreo apim api deploy MockAPI/1.0.0`.\n") {
		t.Errorf("next line missing:\n%s", text)
	}
	out.Reset()
	if err := output.Result(&out, output.ModeJSON, produced); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"next": ["choreo apim api deploy MockAPI/1.0.0"]`) {
		t.Errorf("json did not carry next as the list of commands to run:\n%s", out.String())
	}

	out.Reset()
	if err := output.Report(&out, output.ModeTable, produced); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Next  Run `choreo apim api deploy MockAPI/1.0.0`.") &&
		strings.Count(out.String(), "Next") == 1 && strings.HasPrefix(out.String(), "Count") {
		return
	}
	t.Errorf("report did not end with the next line:\n%s", out.String())
}

func TestAMultiLineFieldRendersAsABlockAfterTheTable(t *testing.T) {
	// An API's answer, a certificate, a document: a value that spans lines
	// cannot be a column, and a table that tried would break every column
	// after it. It is rendered under its label after the table, before next.
	produced := result.New("apim.invocation/v1").
		With("status", "Status", "200").
		With("body", "Body", "{\n  \"greeting\": \"hello\"\n}").
		With("next", "Next", "Run choreo apim api list.")
	var out bytes.Buffer
	if err := output.Result(&out, output.ModeTable, produced); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if strings.Contains(strings.SplitN(text, "\n", 2)[0], "BODY") {
		t.Errorf("the multi-line field was rendered as a column:\n%s", text)
	}
	want := "\nBody\n{\n  \"greeting\": \"hello\"\n}\n\nNext  Run `choreo apim api list`.\n"
	if !strings.HasSuffix(text, want) {
		t.Errorf("the block is not rendered after the table:\n%s", text)
	}
	out.Reset()
	if err := output.Result(&out, output.ModeJSON, produced); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"body": "{\n  \"greeting\": \"hello\"\n}"`) {
		t.Errorf("json lost the body:\n%s", out.String())
	}
}

// listingResult is a result of the shape a product listing takes: a summary
// field, one row per item under declared columns, and a next line.
func listingResult() result.Result {
	return result.New("iam.resourceServers/v1").
		With("count", "Resource servers", "2").
		WithColumn("name", "Name").
		WithColumn("identifier", "Identifier").
		WithRow("System", "https://localhost:8090/mcp").
		WithRow("Hello API", "http://localhost:8801/hello").
		With("next", "Next", "Record one on an account.")
}

func TestTableOutputRendersARowPerItemRatherThanAColumnPerItem(t *testing.T) {
	// The whole reason rows exist. Before them a listing could only be one
	// field per item, which the renderer turned into one column per item: five
	// resource servers became a six-column row no terminal could show.
	var rendered bytes.Buffer
	if err := output.Result(&rendered, output.ModeTable, listingResult()); err != nil {
		t.Fatalf("rendering: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(rendered.String()), "\n")
	if len(lines) < 4 {
		t.Fatalf("the listing did not render as a table:\n%s", rendered.String())
	}
	if !strings.Contains(rendered.String(), "NAME") || !strings.Contains(rendered.String(), "IDENTIFIER") {
		t.Fatalf("the declared columns are not the table's headers:\n%s", rendered.String())
	}
	// Each item is its own line, which is what a reader scans.
	for _, item := range []string{"System", "Hello API"} {
		found := false
		for _, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), item) {
				found = true
			}
		}
		if !found {
			t.Errorf("%q does not start a line of its own:\n%s", item, rendered.String())
		}
	}
	// The summary field and the next line still surround the table: a listing
	// says how many there are and what to do about them.
	if !strings.Contains(rendered.String(), "Resource servers") ||
		!strings.Contains(rendered.String(), "Record one on an account.") {
		t.Fatalf("the summary field or the next line was dropped:\n%s", rendered.String())
	}
}

func TestARowThatDoesNotMatchTheDeclaredColumnsIsRefused(t *testing.T) {
	// A table whose rows disagree about their columns is not a table, and the
	// disagreement would surface as a misaligned cell rather than an error.
	invalid := result.New("x/v1").
		WithColumn("a", "A").
		WithColumn("b", "B").
		WithRow("only-one-value")
	if err := invalid.Validate(); err == nil {
		t.Fatal("a row shorter than the declared columns was accepted")
	}
}

func TestJSONOutputCarriesEveryRowKeyedByColumn(t *testing.T) {
	// Table mode and JSON mode must not disagree about what the answer is. A
	// JSON rendering that dropped the rows would leave a script reading only
	// the summary and concluding the listing was empty.
	var rendered bytes.Buffer
	if err := output.Result(&rendered, output.ModeJSON, listingResult()); err != nil {
		t.Fatalf("rendering: %v", err)
	}
	var decoded struct {
		Count string              `json:"count"`
		Rows  []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(rendered.Bytes(), &decoded); err != nil {
		t.Fatalf("the rendering is not valid JSON: %v\n%s", err, rendered.String())
	}
	if len(decoded.Rows) != 2 {
		t.Fatalf("JSON carried %d rows, want 2:\n%s", len(decoded.Rows), rendered.String())
	}
	// Keyed by the column's machine name, not its label: the label is for a
	// person reading a table and may change without a schema change.
	if decoded.Rows[0]["name"] != "System" ||
		decoded.Rows[0]["identifier"] != "https://localhost:8090/mcp" {
		t.Fatalf("the first row is not keyed by column name: %+v", decoded.Rows[0])
	}
}

// TestANextListCarriesAtMostThreeCommandsAndNeverNull pins the shape of the
// JSON next member: every command the sentence names, in order, renamed after
// the shell, cut at three, and an empty list rather than null when the step
// names no command at all.
func TestANextListCarriesAtMostThreeCommandsAndNeverNull(t *testing.T) {
	produced := result.New("x.y/v1").
		With("id", "ID", "a1").
		With("next", "Next", "Run choreo apim api deploy a1 --gateway-id <gateway-id>, then choreo apim gateway api list, "+
			"choreo apim api invoke a1, or choreo apim api delete a1 --yes.")
	var out bytes.Buffer
	if err := output.Result(output.Named(&out, "ws"), output.ModeJSON, produced); err != nil {
		t.Fatal(err)
	}
	want := `"next": ["ws apim api deploy a1 --gateway-id <gateway-id>","ws apim gateway api list","ws apim api invoke a1"]`
	if !strings.Contains(out.String(), want) {
		t.Errorf("json next = \n%s\nwant it to contain %s", out.String(), want)
	}

	out.Reset()
	prose := result.New("x.y/v1").With("count", "Count", "0").With("next", "Next", "This organization holds no projects yet.")
	if err := output.Result(&out, output.ModeJSON, prose); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"next": []`) {
		t.Errorf("a next step naming no command did not render as an empty list:\n%s", out.String())
	}
}
