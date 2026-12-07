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

package install

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/wso2/wso2-cli/internal/modules"
	"github.com/wso2/wso2-cli/sdk/commandtree"
	"github.com/wso2/wso2-cli/sdk/module"
)

// declarationTimeout bounds how long an executable gets to declare itself.
//
// A module that ignores the request opens the protocol instead and waits on
// standard input, which never arrives here. Without a bound that is an install
// that stops with nothing on screen, so the wait is capped and a module that
// spends it is treated as one that declares nothing.
const declarationTimeout = 10 * time.Second

// declaredTree reports the command tree the freshly installed executable
// declares about itself.
//
// This is the step that makes the shell's parsing trustworthy. The tree decides
// how a user's command line is interpreted, and the catalog it could otherwise
// be copied from is fetched over the network and carries no signature. Asking
// the binary means the tree the shell parses with is the tree of the code that
// runs, which the receipt's digest then pins for every later launch.
//
// Nothing here fails an install. An executable too old to understand the
// request, one that fails, one that never answers, one whose answer will not
// decode, and one that answers for a different namespace all leave the module
// with no declared tree, and the shell parses for it the way it did before
// declarations existed.
// That fallback is the previous behaviour rather than a weaker one: it forwards
// the arguments to the module, which accepts or refuses them itself, so a module
// that cannot declare is not a module whose flags stop being checked.
func declaredTree(ctx context.Context, namespace, versionDir, executableName string) (
	commandtree.Tree, error) {
	answers, err := os.MkdirTemp("", "choreo-declaration-")
	if err != nil {
		return commandtree.Tree{}, storeFailure("creating a directory for the module declaration", err)
	}
	defer func() { _ = os.RemoveAll(answers) }()
	answer := filepath.Join(answers, "declaration.json")

	ctx, cancel := context.WithTimeout(ctx, declarationTimeout)
	defer cancel()
	// Every stream is left nil, which attaches the null device directly. A
	// module remains free to write diagnostics while it declares itself, and
	// none of it is this step's business.
	//
	// Leaving them nil rather than discarding them is what makes the timeout
	// work. A discarding writer is not a file, so os/exec would build a pipe
	// and copy it on a goroutine that Wait blocks on; a module that spawned a
	// child holding that pipe would keep the install waiting long after the
	// module itself was killed. WaitDelay bounds what remains.
	command := exec.CommandContext(ctx, filepath.Join(versionDir, executableName))
	command.Dir = versionDir
	// The environment is built from nothing, and holds less than an ordinary
	// invocation's: not even the variables under the module's own prefix. This
	// runs a binary that was downloaded moments ago and runs no command, so the
	// ambient environment — every CHOREO_ variable, every credential a CI runner
	// exports, every secret meant for a command — is precisely what it must not
	// inherit.
	command.Env = append(modules.DeclarationEnvironment(), module.CommandTreeEnv+"="+answer)
	command.WaitDelay = time.Second
	if err := command.Run(); err != nil {
		return commandtree.Tree{}, nil
	}

	content, err := os.ReadFile(answer)
	if err != nil {
		return commandtree.Tree{}, nil
	}
	var declared module.Declaration
	if err := json.Unmarshal(content, &declared); err != nil {
		return commandtree.Tree{}, nil
	}
	// The catalog is unsigned, so an entry filed under one namespace can point
	// at an archive holding another module. A tree from an executable that
	// answers to a different name is discarded: it would describe commands
	// under a namespace it does not serve, and the shell would parse a user's
	// line against a module that is not there.
	//
	// Discarding rather than refusing the install is deliberate. What must not
	// happen is parsing against a tree from a binary claiming to be something
	// else, and dropping it achieves exactly that. Failing the install would go
	// further than the property needs, and the launch gate the shell already
	// runs — the receipt, its digest, and the capabilities the broker
	// intersects — is unchanged either way.
	if declared.Module.Namespace != namespace {
		return commandtree.Tree{}, nil
	}
	return declared.CommandTree, nil
}
