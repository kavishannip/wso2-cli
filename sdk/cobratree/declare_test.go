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

package cobratree_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/sdk/cobratree"
	"github.com/wso2/wso2-cli/sdk/commandtree"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/result"
)

// TestDeclareIncludesACommandThatOnlyGroupsOthers proves a command with no
// handler still reaches the declaration. Commands() drops it, because a group
// cannot be served; the declaration must keep it, because the shell has to parse
// the path a user types on the way to a command that can, and has to reach the
// group's own help.
func TestDeclareIncludesACommandThatOnlyGroupsOthers(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	apps := &cobra.Command{Use: "apps", Short: "Work with applications."}
	list := &cobra.Command{Use: "list"}
	root.AddCommand(apps)
	apps.AddCommand(list)

	declared := cobratree.New(root).Handle(list, noop).Declare()

	group, ok := findDeclared(declared, "apps")
	if !ok {
		t.Fatalf("the group command is absent from %+v", declared.Commands)
	}
	if group.Runnable {
		t.Error("a command with no handler is declared runnable")
	}
	if group.Short != "Work with applications." {
		t.Errorf("the group's description is %q", group.Short)
	}
	leaf, ok := findDeclared(declared, "apps", "list")
	if !ok {
		t.Fatal("the handled command is absent")
	}
	if !leaf.Runnable {
		t.Error("a command with a handler is not declared runnable")
	}
}

// TestDeclareFlattensInheritedFlagsOntoEveryCommand proves a persistent flag
// declared on a parent is answerable from the child alone. The shell asks one
// question — does this command take this flag — and walking back up the tree to
// answer it is how a parser ends up disagreeing with the module about a flag it
// inherited.
func TestDeclareFlattensInheritedFlagsOntoEveryCommand(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	root.PersistentFlags().String("region", "", "The region to act in.")
	apps := &cobra.Command{Use: "apps"}
	list := &cobra.Command{Use: "list"}
	list.Flags().BoolP("all", "a", false, "Include every application.")
	root.AddCommand(apps)
	apps.AddCommand(list)

	declared := cobratree.New(root).Handle(list, noop).Declare()

	leaf, ok := findDeclared(declared, "apps", "list")
	if !ok {
		t.Fatal("the handled command is absent")
	}
	region, ok := leaf.LookupFlag("region")
	if !ok {
		t.Fatalf("the inherited flag is absent from %+v", leaf.Flags)
	}
	if !region.TakesValue() || region.Type != "string" {
		t.Errorf("the inherited flag is declared as %+v", region)
	}
	all, ok := leaf.LookupFlag("all")
	if !ok {
		t.Fatal("the command's own flag is absent")
	}
	if all.TakesValue() {
		t.Error("a boolean flag is declared as taking a value")
	}
	if all.Shorthand != "a" {
		t.Errorf("the shorthand is %q, want \"a\"", all.Shorthand)
	}
	if all.Usage != "Include every application." {
		t.Errorf("the usage is %q", all.Usage)
	}
}

// TestDeclareCarriesAnAliasBesideTheNameItStandsFor proves a second spelling
// reaches the same command without becoming a second command.
//
// Cobra treats an alias as equal to the name while it walks, so "a list"
// reaches "apps list" when apps is aliased "a" — checked against Cobra's own
// Find, not assumed. Declaring each alias as its own path would multiply with
// every aliased ancestor, and worse, would send the alias to the module, which
// binds its handler to the canonical path and would find nothing there.
func TestDeclareCarriesAnAliasBesideTheNameItStandsFor(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	apps := &cobra.Command{Use: "apps", Aliases: []string{"a"}}
	list := &cobra.Command{Use: "list", Aliases: []string{"ls"}}
	root.AddCommand(apps)
	apps.AddCommand(list)

	declared := cobratree.New(root).Handle(list, noop).Declare()

	group, ok := findDeclared(declared, "apps")
	if !ok {
		t.Fatalf("the group is absent from %+v", declared.Commands)
	}
	if !slices.Contains(group.Aliases, "a") {
		t.Errorf("the group declares aliases %q", group.Aliases)
	}
	leaf, ok := findDeclared(declared, "apps", "list")
	if !ok {
		t.Fatal("the leaf is absent")
	}
	if !slices.Contains(leaf.Aliases, "ls") {
		t.Errorf("the leaf declares aliases %q", leaf.Aliases)
	}
	// No alias becomes a path of its own, at either level.
	for _, path := range [][]string{{"a"}, {"apps", "ls"}, {"a", "list"}, {"a", "ls"}} {
		if _, found := findDeclared(declared, path...); found {
			t.Errorf("the alias %q was declared as a command of its own", path)
		}
	}
}

// TestDeclareGivesTheRootAnEmptyPath proves the namespace's own command is the
// empty path rather than its Use string, matching the path the shell sends and
// the path Commands() emits.
func TestDeclareGivesTheRootAnEmptyPath(t *testing.T) {
	root := &cobra.Command{Use: "reference", Short: "The reference module."}

	declared := cobratree.New(root).Handle(root, noop).Declare()

	if len(declared.Commands) != 1 {
		t.Fatalf("declared %d commands, want 1: %+v", len(declared.Commands), declared.Commands)
	}
	if len(declared.Commands[0].Path) != 0 {
		t.Errorf("the root's path is %q, want empty", declared.Commands[0].Path)
	}
}

// TestDeclareMatchesTheCommandsServed proves the declaration and what Serve
// answers cannot disagree about which paths run. A path that runs but is not
// declared would be refused by the shell before the module saw it; a path
// declared runnable that does not run would be forwarded and then rejected.
func TestDeclareMatchesTheCommandsServed(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	apps := &cobra.Command{Use: "apps"}
	list := &cobra.Command{Use: "list"}
	root.AddCommand(apps)
	apps.AddCommand(list)
	tree := cobratree.New(root).Handle(list, noop)

	declared := tree.Declare()
	served := tree.Commands()

	var runnable [][]string
	for _, command := range declared.Commands {
		if command.Runnable && !command.Hidden {
			runnable = append(runnable, command.Path)
		}
	}
	if len(runnable) != len(served) {
		t.Fatalf("declared %d runnable commands but serves %d", len(runnable), len(served))
	}
	for _, command := range served {
		if !slices.ContainsFunc(runnable, func(path []string) bool {
			return slices.Equal(path, command.Path)
		}) {
			t.Errorf("the served command %q is not declared runnable", command.Path)
		}
	}
}

// TestDeclareDoesNotDependOnTheOrderCommandsWereAdded proves the declaration is
// canonical. It is written into a receipt and published in a catalog, and the
// two are compared, so the same tree has to declare identically twice.
func TestDeclareDoesNotDependOnTheOrderCommandsWereAdded(t *testing.T) {
	build := func(reversed bool) commandtree.Tree {
		root := &cobra.Command{Use: "reference"}
		first := &cobra.Command{Use: "alpha"}
		second := &cobra.Command{Use: "beta"}
		if reversed {
			root.AddCommand(second, first)
		} else {
			root.AddCommand(first, second)
		}
		return cobratree.New(root).Handle(first, noop).Handle(second, noop).Declare()
	}

	forward, backward := build(false), build(true)
	if !slices.EqualFunc(forward.Commands, backward.Commands, sameCommand) {
		t.Errorf("declaration depends on insertion order:\n %+v\n %+v",
			forward.Commands, backward.Commands)
	}
}

// TestDeclareLeavesTheTreeUnsilenced proves declaring is a read. Commands()
// documents that it silences the tree at the moment it is served; Declare must
// not bring that forward, or inspecting a tree would change it.
func TestDeclareLeavesTheTreeUnsilenced(t *testing.T) {
	root := &cobra.Command{Use: "reference"}

	cobratree.New(root).Declare()

	if root.SilenceErrors || root.SilenceUsage {
		t.Error("declaring silenced the command tree")
	}
}

func findDeclared(tree commandtree.Tree, path ...string) (commandtree.Command, bool) {
	for _, command := range tree.Commands {
		if slices.Equal(command.Path, path) {
			return command, true
		}
	}
	return commandtree.Command{}, false
}

func sameCommand(a, b commandtree.Command) bool {
	return slices.Equal(a.Path, b.Path) && a.Runnable == b.Runnable &&
		a.Short == b.Short && slices.Equal(a.Flags, b.Flags)
}

func noop(context.Context, module.Request) (result.Result, error) {
	return result.Result{}, nil
}

// TestDeclareCarriesACommandsExampleAndItsRequiredFlags proves the two things
// help shows beyond names and descriptions reach the declaration: a command's
// Example text verbatim, and a required mark on every flag the tree marked
// with cobra.MarkFlagRequired. Both are read from the Cobra tree itself, so a
// module cannot show one thing and enforce another.
func TestDeclareCarriesACommandsExampleAndItsRequiredFlags(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	create := &cobra.Command{
		Use:     "create",
		Example: "  choreo reference create -f <file> --project <id>\n",
	}
	create.Flags().StringP("file", "f", "", "The file.")
	create.Flags().String("project", "", "The project.")
	create.Flags().String("note", "", "A note.")
	for _, name := range []string{"file", "project"} {
		if err := create.MarkFlagRequired(name); err != nil {
			t.Fatal(err)
		}
	}
	root.AddCommand(create)

	declared := cobratree.New(root).Handle(create, noop).Declare()

	leaf, ok := findDeclared(declared, "create")
	if !ok {
		t.Fatal("the create command is absent")
	}
	if leaf.Example != "  choreo reference create -f <file> --project <id>\n" {
		t.Errorf("Example = %q, want it carried verbatim", leaf.Example)
	}
	if got := leaf.Examples(); len(got) != 1 || got[0] != "choreo reference create -f <file> --project <id>" {
		t.Errorf("Examples() = %q, want the one trimmed line", got)
	}
	var required []string
	for _, flag := range leaf.RequiredFlags() {
		required = append(required, flag.Name)
	}
	if strings.Join(required, ",") != "file,project" {
		t.Errorf("required flags = %v, want file and project", required)
	}
}

// TestDeclareCarriesTheArgumentsAUsageLineNames proves what follows a
// command's name in its Cobra Use reaches the declaration, so the shell's help
// shows a command's positional arguments without launching the module.
func TestDeclareCarriesTheArgumentsAUsageLineNames(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	deploy := &cobra.Command{Use: "deploy  <api> --gateway <gateway> "}
	list := &cobra.Command{Use: "list"}
	root.AddCommand(deploy, list)

	declared := cobratree.New(root).Handle(deploy, noop).Handle(list, noop).Declare()

	leaf, ok := findDeclared(declared, "deploy")
	if !ok {
		t.Fatal("the deploy command is absent")
	}
	if leaf.Arguments != "<api> --gateway <gateway>" {
		t.Errorf("Arguments = %q, want the usage line after the name", leaf.Arguments)
	}
	if bare, _ := findDeclared(declared, "list"); bare.Arguments != "" {
		t.Errorf("a command whose Use is only its name declares Arguments %q", bare.Arguments)
	}
}

// TestDeclareCarriesAFlagsDefaultAndTheResultFieldsACommandDeclares proves
// the two things machine-readable help shows beyond a flag's spelling: the
// value a flag has when it is not written, with pflag's "false", "0", "[]"
// and empty spellings of none left out, and the result members a command
// declared through ResultFields, in order.
func TestDeclareCarriesAFlagsDefaultAndTheResultFieldsACommandDeclares(t *testing.T) {
	root := &cobra.Command{Use: "reference"}
	list := &cobra.Command{Use: "list"}
	list.Flags().String("region", "us-east", "The region.")
	list.Flags().String("project", "", "The project.")
	list.Flags().Bool("all", false, "Every region.")
	list.Flags().Int("limit", 0, "At most this many.")
	list.Flags().StringArray("tag", nil, "A tag.")
	cobratree.ResultFields(list, "count", "rows", "next")
	root.AddCommand(list)
	odd := &cobra.Command{Use: "odd"}
	cobratree.ResultFields(odd, "a,b", `say "so"`)
	root.AddCommand(odd)

	declared := cobratree.New(root).Handle(list, noop).Declare()

	leaf, ok := findDeclared(declared, "list")
	if !ok {
		t.Fatal("the list command is absent")
	}
	defaults := map[string]string{}
	for _, flag := range leaf.Flags {
		defaults[flag.Name] = flag.Default
	}
	for name, want := range map[string]string{"region": "us-east", "project": "", "all": "", "limit": "", "tag": ""} {
		if defaults[name] != want {
			t.Errorf("default of --%s = %q, want %q", name, defaults[name], want)
		}
	}
	if got := strings.Join(leaf.ResultFields, ","); got != "count,rows,next" {
		t.Errorf("ResultFields = %q, want count,rows,next", got)
	}
	plain, _ := findDeclared(declared)
	if plain.ResultFields != nil {
		t.Errorf("a command that declared no result fields reports %v", plain.ResultFields)
	}
	// A name is read back as it was given, so a comma or a quote in one does
	// not split or mangle it.
	if leaf, _ := findDeclared(declared, "odd"); len(leaf.ResultFields) != 2 ||
		leaf.ResultFields[0] != "a,b" || leaf.ResultFields[1] != `say "so"` {
		t.Errorf("ResultFields with a comma and a quote = %q, want them intact", leaf.ResultFields)
	}
}
