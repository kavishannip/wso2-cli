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

// Package acceptance_test runs the built shell and the built example module
// from an isolated state directory, through the same external seam a user does.
//
// One group of tests departs from that: the login chain in login_test.go runs
// the shell in-process, because a login session lives in the OS secure store
// and go-keyring's mock replaces the backend only inside the process that
// installs it — a subprocess would write to the developer's real keychain. The
// module is still built and launched as a real subprocess over the real
// protocol there, so what the departure costs is the shell's own process
// boundary and nothing else. That file states the reason again where it bites.
//
// This increment covers build boundaries and receipt-backed inventory only.
// Product-command invocation arrives with the module contract.
package acceptance_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/wso2-cli/internal/modules/fixture"
	"github.com/wso2/wso2-cli/internal/state"
)

// Versions injected into the test builds. They differ from each other and from
// every default so the assertions cannot pass by coincidence.
const (
	testShellVersion = "0.4.2"
	// The protocol version differs from the shell and SDK defaults of "1", so
	// an ineffective ldflag cannot pass by coincidence.
	testProtocolVersion = "3"
	testModuleVersion   = "9.8.7"
	testSDKVersion      = "2.3.4"
)

// testProtocolVersionNumber is testProtocolVersion as the receipt records it.
const testProtocolVersionNumber = 3

func TestVersionReportsIndependentlyInjectedShellAndModuleVersions(t *testing.T) {
	shell := buildShell(t)
	module := buildReferenceModule(t)
	stateRoot := isolatedStateRoot(t)
	installReferenceModule(t, stateRoot, module)

	stdout, stderr := runShell(t, shell, stateRoot, "version")

	for _, want := range []string{
		"v" + testShellVersion,
		"v" + testProtocolVersion,
		runtime.GOOS + "/" + runtime.GOARCH,
		"example",
		"v" + testModuleVersion,
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("choreo version stdout does not contain %q:\n%s", want, stdout)
		}
	}
	if stderr != "" {
		t.Errorf("choreo version wrote diagnostics:\n%s", stderr)
	}

	// The module reports its own version and the SDK it was built against,
	// neither of which is the shell version.
	descriptor := referenceModuleIdentity(t, module)
	if descriptor.Version != testModuleVersion {
		t.Errorf("module version = %q, want %q", descriptor.Version, testModuleVersion)
	}
	if descriptor.SDKVersion != testSDKVersion {
		t.Errorf("module SDK version = %q, want %q", descriptor.SDKVersion, testSDKVersion)
	}
	if !reflect.DeepEqual(descriptor.ProtocolVersions, []int{testProtocolVersionNumber}) {
		t.Errorf("module protocol versions = %v, want [%d]", descriptor.ProtocolVersions, testProtocolVersionNumber)
	}
	if descriptor.Version == testShellVersion || descriptor.SDKVersion == testShellVersion {
		t.Error("module and shell versions are coupled; they must vary independently")
	}
}

func TestVersionDoesNotLaunchTheInstalledModule(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the launch canary is a POSIX shell script")
	}

	shell := buildShell(t)
	stateRoot := isolatedStateRoot(t)

	// The installed executable is a canary: running it would create a marker
	// file. Version reporting must read the receipt only.
	marker := filepath.Join(t.TempDir(), "module-was-launched")
	// The marker path is quoted so a temporary directory containing a space
	// cannot make this test fail for an unrelated reason.
	canary := "#!/bin/sh\ntouch '" + marker + "'\n"
	if _, err := fixture.Install(state.ModuleStore(stateRoot), fixture.Module{
		Namespace:        "example",
		Version:          testModuleVersion,
		ShellRange:       ">=0.1.0 <1.0.0",
		ProtocolVersions: []int{testProtocolVersionNumber},
		Contents:         []byte(canary),
	}); err != nil {
		t.Fatalf("fixture.Install returned %v", err)
	}

	stdout, stderr := runShell(t, shell, stateRoot, "version")

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("choreo version launched the installed module: marker %s exists (stat error %v)", marker, err)
	}
	if !strings.Contains(stdout, "v"+testModuleVersion) {
		t.Fatalf("choreo version did not report the module from its receipt:\n%s", stdout)
	}
	if stderr != "" {
		t.Errorf("choreo version wrote diagnostics:\n%s", stderr)
	}
}

func TestACopiedAndModifiedExecutableIsRejectedBeforeLaunch(t *testing.T) {
	shell := buildShell(t)
	module := buildReferenceModule(t)
	stateRoot := isolatedStateRoot(t)
	installReferenceModule(t, stateRoot, module)

	modified, err := os.ReadFile(module)
	if err != nil {
		t.Fatalf("cannot read the built module: %v", err)
	}
	if err := fixture.TamperExecutable(state.ModuleStore(stateRoot), "example", testModuleVersion,
		"choreo-module-example", append(modified, 0x00)); err != nil {
		t.Fatalf("TamperExecutable returned %v", err)
	}

	command := exec.Command(shell, "example", "call")
	command.Env = shellEnvironment(stateRoot)
	output, err := command.CombinedOutput()

	var exitError *exec.ExitError
	if err == nil {
		t.Fatalf("the shell accepted a modified executable:\n%s", output)
	}
	if !errors.As(err, &exitError) || exitError.ExitCode() != 69 {
		t.Fatalf("exit status = %v, want the module trust class 69\n%s", err, output)
	}
	if !strings.Contains(string(output), "modules.executable_digest_mismatch") {
		t.Fatalf("output does not report the integrity failure:\n%s", output)
	}
	// Every failure reachable after launch is reported with an "rpc." code, so
	// their absence is evidence the shell rejected the executable before
	// starting it.
	if strings.Contains(string(output), "rpc.") {
		t.Fatalf("the shell launched the modified module:\n%s", output)
	}
}

// inventoryPackages are every package choreo version reaches to answer. They are
// listed rather than derived because the point is to pin the set: a package
// that joins it has to be added here deliberately, in a change a reviewer sees.
var inventoryPackages = []string{
	"./internal/modules", "./internal/version", "./internal/state",
	"./internal/output", "./internal/semver", "./internal/exit",
}

func TestVersionResolvesInventoryWithoutNetworkAccessInItsDependencyGraph(t *testing.T) {
	// "Works offline" is a property of the code, not of the test machine.
	//
	// This once asserted the whole shell binary carried no HTTP client, which
	// held only while no shell command spoke to a network. choreo login does, so
	// the binary-wide claim is now false for a good reason and the real
	// invariant is stated directly instead: nothing choreo version reaches to
	// read local inventory may carry an HTTP client.
	root := repoRoot(t)
	command := exec.Command("go", append([]string{"list", "-deps"}, inventoryPackages...)...)
	command.Dir = root
	command.Env = os.Environ()
	output, err := command.Output()
	if err != nil {
		t.Fatalf("go list -deps failed: %v", err)
	}

	for _, dependency := range strings.Fields(string(output)) {
		if dependency == "net/http" {
			t.Fatal("inventory resolution depends on net/http; choreo version must resolve inventory from local state only")
		}
	}
}

func TestAnUnknownCommandFailsWithTheUsageExitClass(t *testing.T) {
	shell := buildShell(t)
	stateRoot := isolatedStateRoot(t)

	command := exec.Command(shell, "nonexistent")
	command.Env = shellEnvironment(stateRoot)
	output, err := command.CombinedOutput()

	var exitError *exec.ExitError
	if err == nil {
		t.Fatalf("an unknown command succeeded:\n%s", output)
	}
	if !errors.As(err, &exitError) || exitError.ExitCode() != 64 {
		t.Fatalf("unknown command exit status = %v, want 64\n%s", err, output)
	}
	if !strings.Contains(string(output), "shell.unknown_command") {
		t.Fatalf("output does not name the usage problem:\n%s", output)
	}
}

func buildShell(t *testing.T) string {
	t.Helper()
	return buildShellSpeaking(t, testProtocolVersion)
}

// buildShellSpeaking builds the shell with the protocol versions it speaks
// overridden. An empty list leaves the protocol window the shell declares in
// place, which is what the window tests are about.
func buildShellSpeaking(t *testing.T, protocolVersions string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "choreo"+executableSuffix())
	ldflags := []string{"-X github.com/wso2/wso2-cli/internal/version.shellVersion=" + testShellVersion}
	if protocolVersions != "" {
		ldflags = append(ldflags,
			"-X github.com/wso2/wso2-cli/internal/version.protocolVersion="+protocolVersions)
	}
	build(t, repoRoot(t), binary, strings.Join(ldflags, " "), "./cmd/choreo")
	return binary
}

func buildReferenceModule(t *testing.T) string {
	t.Helper()
	return buildReferenceModuleSpeaking(t, testProtocolVersion, testModuleVersion)
}

// buildReferenceModuleSpeaking builds the example module against one protocol
// version and at one module version. Varying the protocol is how a module built
// against an older SDK release is reproduced without checking one out; varying
// the module version is how a product version that does not track the shell's
// is reproduced.
func buildReferenceModuleSpeaking(t *testing.T, protocolVersion, moduleVersion string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "choreo-module-example"+executableSuffix())
	ldflags := strings.Join([]string{
		"-X main.moduleVersion=" + moduleVersion,
		"-X github.com/wso2/wso2-cli/sdk/module.SDKVersion=" + testSDKVersion,
		"-X github.com/wso2/wso2-cli/sdk/protocol.Version=" + protocolVersion,
	}, " ")
	build(t, filepath.Join(repoRoot(t), "modules", "example"), binary, ldflags,
		"./cmd/choreo-module-example")
	return binary
}

// build writes the executable for packagePath, built in directory with
// ldflags, to output.
//
// The same few builds are asked for over a hundred times across the package,
// and go build relinks every time even when every package is cached, which
// alone was minutes of the suite (#235). So each distinct build is linked
// once, and every caller gets its own copy at the path it named: a test still
// owns a fresh executable in its own directory, and nothing it does to that
// file reaches another test.
func build(t *testing.T, directory, output, ldflags, packagePath string) {
	t.Helper()
	cached, err := builds.executable(directory, ldflags, packagePath)
	if err != nil {
		t.Fatalf("building %s failed: %v", packagePath, err)
	}
	if err := copyExecutable(cached, output); err != nil {
		t.Fatalf("copying the build of %s: %v", packagePath, err)
	}
}

// builds is the package's cache of linked executables. TestMain removes its
// directory once every test has run.
var builds buildCache

type buildCache struct {
	mu        sync.Mutex
	directory string
	built     map[string]string
}

func (c *buildCache) executable(directory, ldflags, packagePath string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// The environment the build reads is part of what it produces, so it is
	// part of the key: a test that changed it gets a build of its own.
	key := strings.Join([]string{directory, ldflags, packagePath,
		os.Getenv("GOOS"), os.Getenv("GOARCH"), os.Getenv("GOFLAGS"),
		os.Getenv("CGO_ENABLED"), os.Getenv("GOWORK"), os.Getenv("GOEXPERIMENT")}, "\x00")
	if path, ok := c.built[key]; ok {
		return path, nil
	}
	if c.directory == "" {
		created, err := os.MkdirTemp("", "wso2-acceptance-builds")
		if err != nil {
			return "", err
		}
		c.directory = created
		c.built = map[string]string{}
	}
	slot := filepath.Join(c.directory, strconv.Itoa(len(c.built)))
	if err := os.MkdirAll(slot, 0o755); err != nil {
		return "", err
	}
	output := filepath.Join(slot, filepath.Base(packagePath)+executableSuffix())
	command := exec.Command("go", "build", "-ldflags", ldflags, "-o", output, packagePath)
	command.Dir = directory
	command.Env = os.Environ()
	if combined, err := command.CombinedOutput(); err != nil {
		return "", fmt.Errorf("%w\n%s", err, combined)
	}
	c.built[key] = output
	return output, nil
}

func (c *buildCache) remove() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.directory != "" {
		_ = os.RemoveAll(c.directory)
	}
}

func copyExecutable(source, destination string) error {
	contents, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	// go build creates the directory it writes into, so the copy does too.
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(destination, contents, 0o755); err != nil {
		return err
	}
	return os.Chmod(destination, 0o755)
}

func TestMain(m *testing.M) {
	code := m.Run()
	builds.remove()
	os.Exit(code)
}

// isolatedStateRoot returns a temporary shell state root. No test ever reads or
// writes the developer's real Choreo state.
func isolatedStateRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "state")
}

func installReferenceModule(t *testing.T, stateRoot, modulePath string) {
	t.Helper()
	installModule(t, stateRoot, modulePath, []string{referenceAudience}, []string{referenceReadScope})
}

// installModule installs an executable under the example namespace and
// version with the declared access given, so a test can vary what a receipt
// permits without varying anything else about the installation.
func installModule(t *testing.T, stateRoot, modulePath string, audiences, scopes []string) {
	t.Helper()
	if _, err := fixture.Install(state.ModuleStore(stateRoot), fixture.Module{
		Namespace:        "example",
		Version:          testModuleVersion,
		ShellRange:       ">=0.1.0 <1.0.0",
		ProtocolVersions: []int{testProtocolVersionNumber},
		SourcePath:       modulePath,
		AuthAudiences:    audiences,
		AuthScopes:       scopes,
	}); err != nil {
		t.Fatalf("fixture.Install returned %v", err)
	}
}

func runShell(t *testing.T, shell, stateRoot string, args ...string) (string, string) {
	t.Helper()
	stdout, stderr, err := runShellWith(shell, shellEnvironment(stateRoot), args...)
	if err != nil {
		t.Fatalf("choreo %s failed: %v\nstdout:\n%s\nstderr:\n%s",
			strings.Join(args, " "), err, stdout, stderr)
	}
	return stdout, stderr
}

// runShellWith runs the shell to completion with the given environment and
// returns both streams and the exit error.
//
// The environment is a parameter rather than derived from a state root,
// because what a run is given is itself under test: one test removes the
// credential to prove the shell has no other, and every other run supplies it
// to prove the shell discloses none.
func runShellWith(shell string, environment []string, args ...string) (string, string, error) {
	command := exec.Command(shell, args...)
	command.Env = environment
	var stdout, stderr strings.Builder
	command.Stdout = &stdout
	command.Stderr = &stderr
	err := command.Run()
	return stdout.String(), stderr.String(), err
}

// shellEnvironment builds a minimal environment pointing the shell at the
// isolated state root, so the run cannot depend on developer configuration.
//
// It carries the development credential the isolated context names. Supplying
// it here is the point of the canary: it is present for every run, only the
// shell may read it, and no run may disclose it. Additional variables are for
// deployments whose identity names a different credential source. A module is
// handed the CHOREO_<NAMESPACE>_ variables the shell reads no credential from,
// so a deployment whose identity does not name the canary drops it (see
// withoutVariable) rather than plant a value the module is entitled to.
func shellEnvironment(stateRoot string, additional ...string) []string {
	environment := []string{
		state.RootEnvVar + "=" + stateRoot,
		credentialVariable + "=" + canaryCredential,
	}
	for _, name := range []string{"PATH", "SystemRoot", "TMP", "TEMP", "HOME", "USERPROFILE"} {
		if value, present := os.LookupEnv(name); present {
			environment = append(environment, name+"="+value)
		}
	}
	return append(environment, additional...)
}

type moduleIdentity struct {
	Namespace        string `json:"namespace"`
	Version          string `json:"version"`
	SDKVersion       string `json:"sdkVersion"`
	ProtocolVersions []int  `json:"protocolVersions"`
}

func referenceModuleIdentity(t *testing.T, modulePath string) moduleIdentity {
	t.Helper()
	command := exec.Command(modulePath, "--module-info")
	var identityJSON strings.Builder
	command.Stderr = &identityJSON
	if err := command.Run(); err != nil {
		t.Fatalf("reading the module identity failed: %v", err)
	}
	output := []byte(identityJSON.String())
	var identity moduleIdentity
	if err := json.Unmarshal(output, &identity); err != nil {
		t.Fatalf("the module identity is not valid JSON: %v\n%s", err, output)
	}
	return identity
}

func repoRoot(t *testing.T) string {
	t.Helper()
	directory, err := os.Getwd()
	if err != nil {
		t.Fatalf("cannot determine the working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(directory, "go.work")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			t.Fatal("cannot locate the repository root: no go.work found in any parent directory")
		}
		directory = parent
	}
}

func executableSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}
