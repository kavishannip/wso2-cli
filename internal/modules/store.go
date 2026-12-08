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

package modules

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/wso2/wso2-cli/internal/semver"
	"github.com/wso2/wso2-cli/sdk/problem"
)

// ActiveSchemaVersion is the only active-version pointer schema this shell
// reads.
const ActiveSchemaVersion = 1

// ActiveFileName is the active-version pointer's fixed name inside a
// namespace directory.
const ActiveFileName = "active.json"

// VersionsDirName is the fixed directory holding one immutable directory per
// installed module version.
const VersionsDirName = "versions"

// Active is the pointer that selects one installed version of a module.
//
// The pointer is a state file rather than a symlink so behaviour is identical
// on Windows, and it records the receipt digest so an activated version cannot
// be silently substituted.
type Active struct {
	SchemaVersion int    `json:"schemaVersion"`
	Namespace     string `json:"namespace"`
	Version       string `json:"version"`
	ReceiptSHA256 string `json:"receiptSha256"`
}

// Store is the shell-owned managed module store: the only place the shell
// resolves module executables from. It never consults PATH or the working
// directory.
type Store struct {
	root string
}

// NewStore opens the managed module store rooted at the given directory. The
// directory is the store itself, not the surrounding state root; use
// state.ModuleStore to derive it.
func NewStore(root string) Store {
	return Store{root: root}
}

// Root reports the store's root directory.
func (s Store) Root() string {
	return s.root
}

// The path builders below take an already-validated namespace: ReadActive,
// Resolve, and Namespaces are the only ways a namespace enters the store, and
// each validates before building a path.

// NamespaceDir reports the directory owning one namespace's installations.
func (s Store) NamespaceDir(namespace string) string {
	return filepath.Join(s.root, namespace)
}

// VersionDir reports the immutable directory holding one installed version.
func (s Store) VersionDir(namespace, version string) string {
	return filepath.Join(s.NamespaceDir(namespace), VersionsDirName, version)
}

// ReceiptPath reports the receipt path for one installed version.
func (s Store) ReceiptPath(namespace, version string) string {
	return filepath.Join(s.VersionDir(namespace, version), ReceiptFileName)
}

// ActivePath reports the active-version pointer path for one namespace.
func (s Store) ActivePath(namespace string) string {
	return filepath.Join(s.NamespaceDir(namespace), ActiveFileName)
}

// Namespaces lists the namespaces present in the store, sorted. A missing
// store is not an error: a shell with no installed module is a valid state.
func (s Store) Namespaces() ([]string, error) {
	entries, err := os.ReadDir(s.root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("modules: cannot read the managed module store: %w", err)
	}

	var namespaces []string
	for _, entry := range entries {
		if !entry.IsDir() || !namespacePattern.MatchString(entry.Name()) {
			continue
		}
		namespaces = append(namespaces, entry.Name())
	}
	sort.Strings(namespaces)
	return namespaces, nil
}

// ReadActive loads and validates the active-version pointer for a namespace.
func (s Store) ReadActive(namespace string) (Active, error) {
	if !namespacePattern.MatchString(namespace) {
		return Active{}, problem.New(problem.CategoryUsage, "modules.invalid_namespace",
			fmt.Sprintf("%q is not a valid product namespace", namespace)).
			WithRecovery("Run choreo version to see the installed products.")
	}

	data, err := os.ReadFile(s.ActivePath(namespace))
	switch {
	case os.IsNotExist(err):
		return Active{}, problem.New(problem.CategoryModuleTrust, "modules.no_active_version",
			fmt.Sprintf("no version of the %q module is active", namespace)).
			WithRecovery("Install the product so the shell can activate one version.")
	case err != nil:
		return Active{}, problem.New(problem.CategoryModuleTrust, "modules.active_unreadable",
			fmt.Sprintf("the active-version pointer for the %q module cannot be read", namespace)).
			WithRecovery(reinstallRecovery)
	}

	var active Active
	if err := decodeOneDocument(data, &active); err != nil {
		return Active{}, activeMalformed(namespace, err.Error())
	}
	if active.SchemaVersion != ActiveSchemaVersion {
		return Active{}, problem.New(problem.CategoryModuleTrust, "modules.active_schema_unsupported",
			fmt.Sprintf("active-version pointer schema version %d is not supported by this shell", active.SchemaVersion)).
			WithRecovery("Reinstall the module with a shell that owns this pointer schema.")
	}
	if active.Namespace != namespace {
		return Active{}, activeMalformed(namespace, fmt.Sprintf("names another namespace %q", active.Namespace))
	}
	if !isVersionDirName(active.Version) {
		return Active{}, activeMalformed(namespace, fmt.Sprintf("names an invalid version %q", active.Version))
	}
	if err := validateDigest(active.ReceiptSHA256); err != nil {
		return Active{}, activeMalformed(namespace, "does not record a SHA-256 receipt digest")
	}
	return active, nil
}

// Encode renders the active-version pointer as the canonical on-disk document.
func (a Active) Encode() ([]byte, error) {
	return encodeDocument(a)
}

// isVersionDirName reports whether a version string is safe to use as one path
// element of the managed store. It rejects separators and relative elements so
// an active pointer cannot select a directory outside the namespace.
func isVersionDirName(version string) bool {
	if version == "" || version == "." || version == ".." {
		return false
	}
	if version != filepath.Base(version) || filepath.IsAbs(version) {
		return false
	}
	if _, err := semver.Parse(version); err != nil {
		return false
	}
	return true
}

func activeMalformed(namespace, detail string) problem.Problem {
	return problem.New(problem.CategoryModuleTrust, "modules.active_malformed",
		fmt.Sprintf("the active-version pointer for the %q module %s", namespace, detail)).
		WithRecovery(reinstallRecovery)
}

// Installed reports whether one namespace has anything in the store, without
// changing or removing anything.
//
// It exists so a caller can establish that a module is there before doing
// anything irreversible to it — asking before acting, rather than acting and
// finding out from the result. Remove performs the same stat internally, but
// by the time it answers, a namespace that was there is already gone.
func (s Store) Installed(namespace string) (bool, error) {
	if !ValidNamespace(namespace) {
		return false, problem.New(problem.CategoryUsage, "modules.invalid_namespace",
			fmt.Sprintf("%q is not a valid product namespace", namespace)).
			WithRecovery("Run choreo product list to see the installed products.")
	}
	switch _, err := os.Stat(s.NamespaceDir(namespace)); {
	case os.IsNotExist(err):
		return false, nil
	case err != nil:
		return false, namespaceUnreadable(namespace, err)
	}
	return true, nil
}

// namespaceUnreadable reports a namespace directory that could not be
// inspected, which is not the same fact as one that is not there: treating a
// permission failure as "not installed" would send a caller off to reinstall
// something the shell simply could not look at.
func namespaceUnreadable(namespace string, err error) problem.Problem {
	return problem.New(problem.CategoryModuleProcess, "modules.namespace_unreadable",
		fmt.Sprintf("the %s module's store entry could not be read: %v", namespace, err)).
		WithRecovery("Check the permissions on the module store and try again.")
}

// Remove takes one module off the machine. Everything the module has here —
// its versions, its receipts, its active-version pointer, and its policy —
// lives inside the namespace directory, so removing that directory is the whole
// operation, and nothing outside the store is touched: a module's identity, its
// credentials, and the user's configuration are not the module's to take with
// it.
//
// It reports whether the namespace was installed. A namespace with nothing in
// the store is not an error here, because whether that is a typo or a no-op is
// a question about what the user asked for rather than about the store, and the
// command is the only place that knows.
func (s Store) Remove(namespace string) (bool, error) {
	if !ValidNamespace(namespace) {
		return false, problem.New(problem.CategoryUsage, "modules.invalid_namespace",
			fmt.Sprintf("%q is not a valid product namespace", namespace)).
			WithRecovery("Run choreo product list to see the installed products.")
	}

	directory := s.NamespaceDir(namespace)
	// A namespace directory that cannot be inspected is not the same as one
	// that is not there. Treating both as "not installed" would report a
	// permission failure as a typo, and would then try to remove a directory
	// the shell has already been told it cannot read.
	switch _, err := os.Stat(directory); {
	case os.IsNotExist(err):
		return false, nil
	case err != nil:
		return false, removeFailed(namespace, err)
	}
	if err := os.RemoveAll(directory); err != nil {
		return false, removeFailed(namespace, err)
	}
	return true, nil
}

// removeFailed reports a removal the filesystem refused. The class follows the
// store's existing precedent for a store operation that could not be carried
// out, rather than inventing one for removal alone.
func removeFailed(namespace string, err error) problem.Problem {
	return problem.New(problem.CategoryModuleProcess, "modules.remove_failed",
		fmt.Sprintf("the %s module could not be removed: %v", namespace, err)).
		WithRecovery("Check the permissions on the module store and try again.")
}
