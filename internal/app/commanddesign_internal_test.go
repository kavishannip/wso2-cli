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
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/sdk/cobratree"
	"github.com/wso2/wso2-cli/sdk/commandtree"
	"github.com/wso2/wso2-cli/sdk/module"
)

// The verbs rule 3 of docs/guides/command-design.md accepts as a command's
// action: the guide's own table, its product operations, and the verbs the
// tree already uses for an operation of their own. A new verb is added here
// in the same change as the command, so a reviewer sees it.
var actionVerbs = []string{
	"list", "show", "create", "update", "delete",
	"deploy", "invoke", "publish", "status",
	"apply", "call", "export", "install", "login", "logout", "promote",
	"redeploy", "rename", "run", "stop", "use",
}

var rejectedVerbs = map[string]string{
	"ls": "list", "get-all": "list",
	"get": "show", "describe": "show", "view": "show",
	"add": "create", "new": "create",
	"edit": "update", "set": "update",
	"remove": "delete", "rm": "delete",
}

// descriptionVerbs are the verbs rule 10 accepts as a description's first
// word, written either way: "List the projects." or "Lists the projects.".
var descriptionVerbs = []string{
	"add", "apply", "bring", "call", "change", "check", "create", "delete",
	"deploy", "end", "export", "generate", "install", "invoke", "list", "log",
	"manage", "open", "print", "promote", "publish", "read", "record",
	"redeploy", "remove", "rename", "report", "restart", "run", "see",
	"select", "set", "show", "start", "stop", "take", "update", "use", "work",
}

// A flag that names where a secret is, rather than holding it, ends in one of
// notASecret: --client-secret-variable, --key-file, --token-url.
var (
	secretWords = []string{"apikey", "credential", "key", "passwd", "password", "secret", "token"}
	notASecret  = []string{"file", "id", "url", "variable"}
)

// flagSynonyms are names for one choice; rule 5 lets the command surface use
// one name from each group.
var flagSynonyms = [][]string{
	{"file", "filename", "spec"},
	{"project", "project-id", "proj"},
	{"environment", "env"},
	{"organization", "org", "org-id"},
	{"yes", "force", "assume-yes"},
}

// predatesTheGuide are the findings for commands that shipped before
// docs/guides/command-design.md. The guide keeps existing names stable, so
// these stay until a migration renames them, and anything new fails. An
// entry that stops matching a finding fails too, so the list only shrinks.
var predatesTheGuide = map[string]bool{
	// Cobra generates these, named after the shell they complete.
	"rule 3: wso2 completion bash":       true,
	"rule 3: wso2 completion fish":       true,
	"rule 3: wso2 completion powershell": true,
	"rule 3: wso2 completion zsh":        true,

	// Rejected verbs: get, set, edit, add, remove.
	"rule 3: wso2 config get":             true,
	"rule 3: wso2 config set":             true,
	"rule 3: wso2 context edit":           true,
	"rule 3: wso2 context product add":    true,
	"rule 3: wso2 context product remove": true,
	"rule 3: wso2 product remove":         true,

	// Actions that are nouns or verbs outside the table.
	"rule 3: wso2 config unset":                true,
	"rule 3: wso2 context current":             true,
	"rule 3: wso2 doctor":                      true,
	"rule 3: wso2 help":                        true,
	"rule 3: wso2 org current":                 true,
	"rule 3: wso2 project current":             true,
	"rule 3: wso2 version":                     true,
	"rule 3: wso2 whoami":                      true,
	"rule 3: wso2 example whoami":              true,
	"rule 3: wso2 intg integration build logs": true,
	"rule 3: wso2 intg integration logs":       true,

	// context create --use selects the new context; context apply --use
	// names the one to select.
	"rule 5 type: --use (bool, string)": true,
}

var lowercaseHyphenated = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

type designedCommand struct {
	namespace string
	path      []string
	aliases   []string
	short     string
	// operation is a command that runs: a leaf, or a module command
	// declared runnable that also has children.
	operation bool
	flags     []commandtree.Flag
}

func (c designedCommand) name() string {
	words := []string{"wso2"}
	if c.namespace != "" {
		words = append(words, c.namespace)
	}
	return strings.Join(append(words, c.path...), " ")
}

type designSurface struct {
	commands           []designedCommand
	namespaces         []string
	shellNames         map[string]bool
	reservedNames      map[string]bool
	reservedShorthands map[string]bool
}

func shellSurface() designSurface {
	root := Shell{}.rootCommand()
	surface := designSurface{shellNames: map[string]bool{}}
	surface.addTree("", cobratree.New(root).Declare())
	surface.reservedNames, surface.reservedShorthands = reservedShellFlags(root)
	for _, child := range root.Commands() {
		surface.shellNames[child.Name()] = true
	}
	return surface
}

func (s *designSurface) addModule(namespace string, tree commandtree.Tree) {
	s.namespaces = append(s.namespaces, namespace)
	s.addTree(namespace, tree)
}

func (s *designSurface) addTree(namespace string, tree commandtree.Tree) {
	// Cobra marks only the hidden command itself, so its children are hidden
	// through it.
	hidden := func(path []string) bool {
		for _, command := range tree.Commands {
			if command.Hidden && len(command.Path) <= len(path) && slices.Equal(command.Path, path[:len(command.Path)]) {
				return true
			}
		}
		return false
	}
	visibleChildren := map[string]bool{}
	for _, command := range tree.Commands {
		if len(command.Path) > 0 && !hidden(command.Path) {
			visibleChildren[strings.Join(command.Path[:len(command.Path)-1], " ")] = true
		}
	}
	for _, command := range tree.Commands {
		if hidden(command.Path) {
			continue
		}
		s.commands = append(s.commands, designedCommand{
			namespace: namespace, path: command.Path, aliases: command.Aliases, short: command.Short,
			operation: command.Runnable || !visibleChildren[strings.Join(command.Path, " ")], flags: command.Flags,
		})
	}
}

// TestEveryCommandFollowsTheCommandDesignGuide checks the rules of
// docs/guides/command-design.md that a program can decide, over the shell's
// tree and the tree every module under modules/ declares. Rules 1, 2, 8 and 9
// and ownership stay with review.
func TestEveryCommandFollowsTheCommandDesignGuide(t *testing.T) {
	surface := shellSurface()
	for namespace, tree := range moduleTrees(t) {
		surface.addModule(namespace, tree)
	}
	findings := surface.findings()

	keys := make([]string, 0, len(findings))
	for key := range findings {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !predatesTheGuide[key] {
			t.Errorf("%s (docs/guides/command-design.md)", findings[key])
		}
	}
	for key := range predatesTheGuide {
		if _, found := findings[key]; !found {
			t.Errorf("predatesTheGuide lists %q, which no longer breaks the guide; remove it", key)
		}
	}
}

func TestTheCommandDesignCheckCatchesEachRule(t *testing.T) {
	flag := func(name string, takesValue bool) commandtree.Flag {
		declared := commandtree.Flag{Name: name, Type: "string"}
		if !takesValue {
			declared.Type, declared.NoOptDefault = commandtree.TypeBool, "true"
		}
		return declared
	}
	surface := shellSurface()
	surface.commands = nil
	surface.addModule("login", commandtree.New([]commandtree.Command{
		{Path: []string{"status"}, Short: "Reports the product's state.", Runnable: true},
	}))
	surface.addModule("acme", commandtree.New([]commandtree.Command{
		{Short: "Acme product"},
		{Path: []string{"widget"}, Short: "Work with widgets."},
		{Path: []string{"widget", "get"}, Short: "Shows one widget.", Runnable: true},
		{Path: []string{"widget", "get-token"}, Short: "Shows a widget's token.", Runnable: true},
		{Path: []string{"widget", "fetch"}, Short: "Lists widgets.", Runnable: true},
		{Path: []string{"widget", "show"}, Short: "This command shows one widget.", Runnable: true,
			Aliases: []string{"describe", "fetch"}},
		{Path: []string{"widget", "get-status"}, Short: "Shows a widget's status.", Runnable: true},
		{Path: []string{"widget", "get-status", "history"}, Short: "Lists a widget's past states.", Runnable: true},
		{Path: []string{"widget", "delete"}, Short: "Deletes a widget.", Runnable: true,
			Flags: []commandtree.Flag{flag("force", false)}},
		{Path: []string{"widget", "list"}, Short: "Widget listing command", Runnable: true,
			Flags: []commandtree.Flag{flag("projectId", true), flag("output", true), flag("api-key", true),
				flag("client-secret-variable", true), flag("key-file", true), flag("project", false),
				flag("help", false)}},
		{Path: []string{"widget", "update"}, Short: "Updates a widget.", Runnable: true,
			Flags: []commandtree.Flag{flag("project", true), flag("yes", false), flag("verbosity", false)}},
		{Path: []string{"widget", "create"}, Short: "Creates a widget.", Runnable: true,
			Flags: []commandtree.Flag{{Name: "verbosity", Type: "count", NoOptDefault: "+1"}}},
		{Path: []string{"widget", "archive"}, Short: "Work with archived widgets."},
		{Path: []string{"widget", "archive", "list"}, Short: "Lists archived widgets.", Runnable: true, Hidden: true},
		{Path: []string{"acme-gadget", "list"}, Short: "Lists gadgets.", Runnable: true},
	}))

	findings := surface.findings()
	for _, want := range []string{
		"shape: wso2 login",
		"rule 3: wso2 acme widget get",
		"rule 3: wso2 acme widget get-token",
		"rule 3: wso2 acme widget fetch",
		"rule 3: wso2 acme widget archive",
		"rule 3: wso2 acme widget show alias describe",
		"rule 3: wso2 acme widget show alias fetch",
		"rule 3: wso2 acme widget get-status",
		"rule 3: wso2 acme widget get-status history",
		"rule 5 type: --verbosity (bool, count)",
		"rule 4: wso2 acme acme-gadget list",
		"rule 5 spelling: wso2 acme widget list --projectId",
		"rule 5 reserved: wso2 acme widget list --output",
		"rule 5 type: --project (bool, string)",
		"rule 5 synonyms: --force, --yes",
		"rule 6: wso2 acme widget list --api-key",
		"rule 7: wso2 acme widget delete",
		"rule 10: wso2 acme widget list",
		"rule 10: wso2 acme widget show",
	} {
		if _, found := findings[want]; !found {
			t.Errorf("no finding %q", want)
		}
		delete(findings, want)
	}
	for key, message := range findings {
		t.Errorf("unexpected finding %q: %s", key, message)
	}
}

// findings reports each break of a rule, keyed the way predatesTheGuide lists
// it.
func (s designSurface) findings() map[string]string {
	findings := map[string]string{}
	add := func(key, message string) { findings[key] = message }

	for _, namespace := range s.namespaces {
		if s.shellNames[namespace] {
			add("shape: wso2 "+namespace, fmt.Sprintf("wso2 %s: a product namespace is never a shell command name", namespace))
		}
	}
	for _, command := range s.commands {
		name := command.name()
		if command.operation && len(command.path) > 0 {
			action := command.path[len(command.path)-1]
			if problem := verbProblem(action); problem != "" {
				add("rule 3: "+name, name+": "+problem)
			}
			for _, alias := range command.aliases {
				if problem := verbProblem(alias); problem != "" {
					add("rule 3: "+name+" alias "+alias, name+": alias: "+problem)
				}
			}
			if (action == "delete" || action == "remove") &&
				!slices.ContainsFunc(command.flags, func(f commandtree.Flag) bool { return f.Name == "yes" && !f.TakesValue() }) {
				add("rule 7: "+name, name+": a destructive command declares --yes")
			}
		}
		if command.namespace != "" {
			for _, noun := range command.path {
				if slices.Contains(strings.Split(noun, "-"), command.namespace) {
					add("rule 4: "+name, fmt.Sprintf("%s: %q repeats the namespace", name, noun))
				}
			}
		}
		// A namespace's root describes the product, as its title does, rather
		// than an action.
		if len(command.path) > 0 && !startsWithVerb(command.short) {
			add("rule 10: "+name, fmt.Sprintf("%s: the description %q does not start with a verb; add the verb to descriptionVerbs if it is one", name, command.short))
		}
		for _, flag := range command.flags {
			where := name + " --" + flag.Name
			if !lowercaseHyphenated.MatchString(flag.Name) {
				add("rule 5 spelling: "+where, where+": a flag name is lowercase and hyphenated")
			}
			// cobratree declares --help on every command, so a module's tree
			// always carries it.
			if command.namespace != "" && flag.Name != commandtree.HelpFlagName &&
				(s.reservedNames[flag.Name] || s.reservedShorthands[flag.Shorthand]) {
				add("rule 5 reserved: "+where, where+": the shell reserves this flag; a module never declares it")
			}
			if flag.TakesValue() && holdsASecret(flag.Name) {
				add("rule 6: "+where, where+": a secret never takes a value; name the variable that holds it, as --client-secret-variable does")
			}
		}
	}
	for key, message := range consistentFlags(s.commands) {
		add(key, message)
	}
	return findings
}

func rejectedVerb(word string) (replacement string, rejected bool) {
	if replacement, rejected = rejectedVerbs[word]; rejected {
		return replacement, true
	}
	first, _, _ := strings.Cut(word, "-")
	replacement, rejected = rejectedVerbs[first]
	return replacement, rejected
}

func verbProblem(action string) string {
	if replacement, rejected := rejectedVerb(action); rejected {
		return fmt.Sprintf("the action %q is a verb this CLI does not use; %q is", action, replacement)
	}
	if !slices.Contains(actionVerbs, action) {
		return fmt.Sprintf("the action %q is not in the verb table; add it to actionVerbs if it names a distinct operation", action)
	}
	return ""
}

func holdsASecret(name string) bool {
	words := strings.Split(name, "-")
	return !slices.Contains(notASecret, words[len(words)-1]) &&
		slices.ContainsFunc(words, func(word string) bool { return slices.Contains(secretWords, word) })
}

func startsWithVerb(description string) bool {
	word, _, _ := strings.Cut(strings.TrimSpace(description), " ")
	word = strings.ToLower(strings.TrimRight(word, ",.;:"))
	for _, form := range []string{word, strings.TrimSuffix(word, "s"), strings.TrimSuffix(word, "es")} {
		if form != "" && slices.Contains(descriptionVerbs, form) {
			return true
		}
	}
	return false
}

// consistentFlags reports rule 5 across every command: a flag name keeps one
// type and one shorthand, a shorthand stands for one flag, and only one name
// from each synonym group is used.
func consistentFlags(commands []designedCommand) map[string]string {
	types := map[string]map[string][]string{}
	shorthands := map[string]map[string][]string{}
	namesByShorthand := map[string]map[string][]string{}
	record := func(into map[string]map[string][]string, key, value, where string) {
		if into[key] == nil {
			into[key] = map[string][]string{}
		}
		into[key][value] = append(into[key][value], where)
	}
	for _, command := range commands {
		for _, flag := range command.flags {
			where := command.name()
			record(types, flag.Name, flag.Type, where)
			if flag.Shorthand != "" {
				record(shorthands, flag.Name, flag.Shorthand, where)
				record(namesByShorthand, flag.Shorthand, flag.Name, where)
			}
		}
	}
	findings := map[string]string{}
	disagreement := func(key, subject, what string, seen map[string][]string) {
		if len(seen) < 2 {
			return
		}
		values := make([]string, 0, len(seen))
		for value := range seen {
			values = append(values, value)
		}
		sort.Strings(values)
		parts := make([]string, 0, len(values))
		for _, value := range values {
			sort.Strings(seen[value])
			parts = append(parts, fmt.Sprintf("%q in %s", value, seen[value][0]))
		}
		findings[fmt.Sprintf("%s: %s (%s)", key, subject, strings.Join(values, ", "))] =
			fmt.Sprintf("%s has more than one %s: %s", subject, what, strings.Join(parts, "; "))
	}
	for name, seen := range types {
		disagreement("rule 5 type", "--"+name, "type", seen)
	}
	for name, seen := range shorthands {
		disagreement("rule 5 shorthand", "--"+name, "shorthand", seen)
	}
	for letter, seen := range namesByShorthand {
		disagreement("rule 5 shorthand", "-"+letter, "flag", seen)
	}
	for _, group := range flagSynonyms {
		used := map[string][]string{}
		for _, name := range group {
			for _, where := range types[name] {
				used["--"+name] = append(used["--"+name], where...)
			}
		}
		if len(used) > 1 {
			names := make([]string, 0, len(used))
			for name := range used {
				names = append(names, name)
			}
			sort.Strings(names)
			findings["rule 5 synonyms: "+strings.Join(names, ", ")] =
				fmt.Sprintf("%s name one choice; use one of them everywhere", strings.Join(names, " and "))
		}
	}
	return findings
}

// reservedShellFlags are the flags the shell reads off a product command line,
// by name and by shorthand.
func reservedShellFlags(root *cobra.Command) (names, shorthands map[string]bool) {
	names, shorthands = map[string]bool{}, map[string]bool{}
	for _, name := range []string{outputFlag, contextFlag, noInputFlag, verboseFlag, commandtree.HelpFlagName} {
		names[name] = true
		flag := root.PersistentFlags().Lookup(name)
		if flag == nil {
			flag = root.Flags().Lookup(name)
		}
		if flag != nil && flag.Shorthand != "" && name != commandtree.HelpFlagName {
			shorthands[flag.Shorthand] = true
		}
	}
	return names, shorthands
}

// moduleTrees builds every module under modules/ and reads the tree it
// declares, with the environment and the bound the installer gives it.
func moduleTrees(t *testing.T) map[string]commandtree.Tree {
	t.Helper()
	modulesDir, err := filepath.Abs(filepath.Join("..", "..", "modules"))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(modulesDir)
	if err != nil {
		t.Fatalf("reading %s: %v", modulesDir, err)
	}
	trees := map[string]commandtree.Tree{}
	for _, entry := range entries {
		dir := filepath.Join(modulesDir, entry.Name())
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
			continue
		}
		statSources(t, dir)
		binaries := t.TempDir()
		build := exec.Command("go", "build", "-o", binaries+string(os.PathSeparator), "./cmd/...")
		build.Dir = dir
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("building %s: %v\n%s", entry.Name(), err, output)
		}
		executables, err := os.ReadDir(binaries)
		if err != nil {
			t.Fatal(err)
		}
		for _, executable := range executables {
			declared := declaredModuleTree(t, filepath.Join(binaries, executable.Name()))
			// The SDK lets a module declare no tree; the shell then parses
			// for it as it did before declarations, and there is nothing here
			// to check.
			if declared.CommandTree.Empty() {
				continue
			}
			if _, twice := trees[declared.Module.Namespace]; twice {
				t.Fatalf("two executables under modules/ declare the namespace %q", declared.Module.Namespace)
			}
			trees[declared.Module.Namespace] = declared.CommandTree
		}
	}
	if len(trees) == 0 {
		t.Fatal("no module under modules/ declared a tree")
	}
	return trees
}

// statSources stats every file of a module. The go command keys a cached test
// result on the files the test itself opens or stats, and the module is read
// by a child build it cannot see, so without this an edit to a module's
// commands would replay a cached pass.
func statSources(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		_, err = os.Stat(path)
		return err
	})
	if err != nil {
		t.Fatalf("reading %s: %v", dir, err)
	}
}

func declaredModuleTree(t *testing.T, executable string) module.Declaration {
	t.Helper()
	scratch := t.TempDir()
	declarationFile := filepath.Join(scratch, "declaration.json")
	// Output goes to a file, not a pipe, as the installer's does: a pipe a
	// module's child process still holds would keep Wait past the timeout.
	output, err := os.Create(filepath.Join(scratch, "output.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = output.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	declare := exec.CommandContext(ctx, executable)
	declare.Dir = filepath.Dir(executable)
	declare.Env = append(modules.DeclarationEnvironment(), module.CommandTreeEnv+"="+declarationFile)
	declare.Stdout, declare.Stderr = output, output
	declare.WaitDelay = time.Second
	if err := declare.Run(); err != nil {
		written, _ := os.ReadFile(output.Name())
		t.Fatalf("asking %s to declare its tree: %v\n%s", executable, err, written)
	}
	content, err := os.ReadFile(declarationFile)
	if err != nil {
		t.Fatalf("reading %s's declaration: %v", executable, err)
	}
	var declared module.Declaration
	if err := json.Unmarshal(content, &declared); err != nil {
		t.Fatalf("decoding %s's declaration: %v", executable, err)
	}
	return declared
}
