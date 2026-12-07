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

package fixture_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/internal/modules/fixture"
	"github.com/wso2/wso2-cli/internal/state"
)

func TestInstallCreatesAnIsolatedStoreWithAReceiptAndActivePointer(t *testing.T) {
	storeRoot := filepath.Join(t.TempDir(), "cli", "modules")

	receipt, err := fixture.Install(storeRoot, fixture.Module{
		Namespace:     "reference",
		Version:       "0.1.0",
		ShellRange:    ">=0.1.0 <1.0.0",
		AuthAudiences: []string{"reference-status"},
		AuthScopes:    []string{"reference:status:read"},
	})
	if err != nil {
		t.Fatalf("Install returned %v", err)
	}

	store := modules.NewStore(storeRoot)
	if err := receipt.Validate(); err != nil {
		t.Fatalf("the installed receipt is invalid: %v", err)
	}
	if receipt.ExecutableSHA256 == "" {
		t.Fatal("the installed receipt records no executable digest")
	}

	executable := filepath.Join(store.VersionDir("reference", "0.1.0"), "choreo-module-reference")
	digest, err := modules.FileDigest(executable)
	if err != nil {
		t.Fatalf("cannot digest the installed executable: %v", err)
	}
	if digest != receipt.ExecutableSHA256 {
		t.Fatal("the receipt digest does not match the installed executable")
	}

	active, err := store.ReadActive("reference")
	if err != nil {
		t.Fatalf("ReadActive returned %v", err)
	}
	if active.Version != "0.1.0" {
		t.Fatalf("active version = %q, want 0.1.0", active.Version)
	}
}

func TestInstallRefusesToTouchRealWSO2UserState(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no user home directory available: %v", err)
	}

	for _, root := range []string{
		filepath.Join(home, ".choreo"),
		filepath.Join(home, ".choreo", "cli", "modules"),
	} {
		_, err := fixture.Install(root, fixture.Module{Namespace: "reference", Version: "0.1.0"})
		if err == nil {
			t.Fatalf("Install accepted the real state path %q", root)
		}
		if !strings.Contains(err.Error(), "refusing to install into Choreo state") {
			t.Fatalf("Install(%q) returned %v, want a refusal naming real Choreo state", root, err)
		}
	}
}

func TestInstallRefusesToTouchTheStateRootSelectedByTheEnvironment(t *testing.T) {
	// A developer whose environment points at real state elsewhere is
	// protected too, not only the default ~/.choreo location.
	configured := t.TempDir()
	t.Setenv(state.RootEnvVar, configured)

	_, err := fixture.Install(state.ModuleStore(configured), fixture.Module{Namespace: "reference", Version: "0.1.0"})
	if err == nil {
		t.Fatal("Install accepted the state root the environment selects")
	}
	if !strings.Contains(err.Error(), "refusing to install into Choreo state") {
		t.Fatalf("Install returned %v, want a refusal naming Choreo state", err)
	}
}

func TestInstallRequiresAnAbsoluteStoreRoot(t *testing.T) {
	if _, err := fixture.Install("relative/store", fixture.Module{Namespace: "reference", Version: "0.1.0"}); err == nil {
		t.Fatal("Install accepted a relative store root")
	}
}
