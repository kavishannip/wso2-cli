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

package contexts_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/wso2/wso2-cli/internal/contexts"
	"github.com/wso2/wso2-cli/internal/contexts/fixture"
	"github.com/wso2/wso2-cli/sdk/problem"
)

func TestSaveWritesADocumentTheShellReadsBack(t *testing.T) {
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}

	loaded, err := contexts.Load(root)
	if err != nil {
		t.Fatalf("Load after Save returned %v", err)
	}
	if loaded.DefaultContext != "acme-dev" || len(loaded.Contexts) != 1 {
		t.Fatalf("the round trip lost content: %+v", loaded)
	}
	if len(loaded.Contexts) != 1 || loaded.Contexts[0].CredentialRef != "acme-cloud-login" {
		t.Fatalf("the round trip lost the login: %+v", loaded.Contexts)
	}
}

func TestSaveRefusesADocumentTheShellWouldNotRead(t *testing.T) {
	// The property the whole writer exists for: the shell cannot write a
	// document it would then refuse to load.
	root := t.TempDir()
	invalid := contexts.Document{
		SchemaVersion:  contexts.SchemaVersion,
		DefaultContext: "acme-dev",
		Contexts:       []contexts.Context{{Name: "acme-dev", Type: "onprem", Login: contexts.Login{Kind: "password"}}},
	}

	err := contexts.Save(root, invalid)
	if err == nil {
		t.Fatal("Save accepted a document referencing an undeclared identity")
	}
	assertProblemCode(t, err, "contexts.document_malformed")
	if _, err := os.Stat(contexts.Path(root)); !os.IsNotExist(err) {
		t.Errorf("a refused Save left a file behind: %v", err)
	}
}

func TestSaveWritesTheDocumentPrivately(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not enforced here")
	}
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}

	info, err := os.Stat(contexts.Path(root))
	if err != nil {
		t.Fatalf("Stat returned %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestSaveDoesNotPreserveFieldsTheSchemaDoesNotKnow(t *testing.T) {
	// The reader tolerates an unknown member on purpose, so that a newer shell
	// can add a non-secret context fact within one schema version without the
	// older one failing closed on it. It is the round trip that drops it: the
	// Go types have nowhere to put a member they do not declare, so a document
	// this package rewrites is reduced to what this schema knows. A caller must
	// not treat Update as a way to preserve a field it cannot name.
	root := t.TempDir()
	seeded := addMember(`"unknownMember": "kept?"`)(validV2())
	seed(t, root, seeded)

	if err := contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		return d, nil
	}); err != nil {
		t.Fatalf("Update returned %v", err)
	}

	data, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}
	if strings.Contains(string(data), "unknownMember") {
		t.Errorf("a round trip preserved an unknown member:\n%s", data)
	}
}

func TestUpdateAppliesTheChange(t *testing.T) {
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}

	err := contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		d.Contexts = append(d.Contexts, namedLike(d.Contexts[0], "acme-prod"))
		return d, nil
	})
	if err != nil {
		t.Fatalf("Update returned %v", err)
	}

	loaded, err := contexts.Load(root)
	if err != nil {
		t.Fatalf("Load after Update returned %v", err)
	}
	if len(loaded.Contexts) != 2 {
		t.Fatalf("Update did not write the change: %+v", loaded.Contexts)
	}
}

func TestUpdateDoesNotWriteWhenTheChangeFails(t *testing.T) {
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}
	before, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}

	sentinel := errors.New("sentinel")
	if err := contexts.Update(root, func(contexts.Document) (contexts.Document, error) {
		return contexts.Document{}, sentinel
	}); !errors.Is(err, sentinel) {
		t.Errorf("err = %v, want the change's own error", err)
	}

	after, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("a failed change rewrote the document")
	}
}

func TestUpdateRefusesAChangeTheShellWouldNotRead(t *testing.T) {
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}
	before, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}

	err = contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		d.Contexts = append(d.Contexts, contexts.Context{Name: "acme-prod", Type: "onprem",
			Login: contexts.Login{Kind: "password"}})
		return d, nil
	})
	assertProblemCode(t, err, "contexts.document_malformed")

	after, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error("a refused change rewrote the document")
	}
}

func TestUpdateOnAnAbsentDocumentStartsFromAnEmptyOne(t *testing.T) {
	// A fresh machine has no document. The first write must not be a special
	// case in every caller.
	root := t.TempDir()
	err := contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		if len(d.Contexts) != 0 {
			t.Errorf("a fresh root produced %d contexts", len(d.Contexts))
		}
		return documentV2(), nil
	})
	if err != nil {
		t.Fatalf("Update returned %v", err)
	}
	if _, err := contexts.Load(root); err != nil {
		t.Fatalf("Load after Update returned %v", err)
	}
}

func TestUpdateRefusesACompatibilityReadDocument(t *testing.T) {
	// The shell never rewrites a version 1 document into version 2 behind its
	// author's back. Encode already refuses one; Update has to surface that
	// refusal rather than write something else.
	root, before := installV1(t)

	err := contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		return d, nil
	})
	assertProblemCode(t, err, "contexts.document_frozen")
	assertUnchanged(t, root, before, "Update rewrote a version 1 document")
}

func TestSaveRefusesToOverwriteACompatibilityReadDocument(t *testing.T) {
	// Save encodes what it was handed and never looked at what was already
	// there, so a clean v2 document had nothing left to refuse and destroyed a
	// hand-authored version 1 document that the shell reads but will not write.
	root, before := installV1(t)

	err := contexts.Save(root, documentV2())
	assertProblemCode(t, err, "contexts.document_frozen")
	assertUnchanged(t, root, before, "Save overwrote a version 1 document")
}

func TestUpdateRefusesToOverwriteAVersionOneDocumentWhenTheChangeDiscardsIt(t *testing.T) {
	// The refusal must not depend on the outgoing document still carrying the
	// synthetic identity a compatibility read leaves behind. A change function
	// that replaces rather than amends — the shape a create command writes —
	// returns a clean v2 document with nothing left for Encode to object to.
	root, before := installV1(t)

	err := contexts.Update(root, func(contexts.Document) (contexts.Document, error) {
		return documentV2(), nil
	})
	assertProblemCode(t, err, "contexts.document_frozen")
	assertUnchanged(t, root, before, "Update overwrote a version 1 document")
}

func TestSaveRefusesToOverwriteADocumentFromANewerShell(t *testing.T) {
	// A different argument from the version 1 one, and the stronger of the two.
	// A version this shell cannot even read is a document some newer CLI on
	// this machine wrote and still manages. Decode refuses to read it; a writer
	// that destroyed it would be doing something no reader is allowed to do.
	root := t.TempDir()
	// One version above whatever this shell writes, derived rather than
	// spelled, so a later schema bump does not silently turn this test into a
	// test of the current version.
	seeded := fmt.Sprintf(`{"schemaVersion":%d,"defaultContext":"acme-dev"}`, contexts.SchemaVersion+1) + "\n"
	seed(t, root, seeded)

	err := contexts.Save(root, documentV2())
	assertProblemCode(t, err, "contexts.document_frozen")
	assertUnchanged(t, root, []byte(seeded), "Save destroyed a document a newer shell wrote")
}

func TestTheFrozenRefusalNamesTheVersionAndTheFile(t *testing.T) {
	// The user has to be able to find the file. The refusal Encode makes for
	// the same family of condition never names one.
	root := t.TempDir()
	seed(t, root, fmt.Sprintf(`{"schemaVersion":%d}`, contexts.SchemaVersion+1)+"\n")

	err := contexts.Save(root, documentV2())
	var typed problem.Problem
	if !errors.As(err, &typed) {
		t.Fatalf("expected a typed problem, got %v", err)
	}
	if !strings.Contains(typed.Message, contexts.Path(root)) {
		t.Errorf("the message does not name the file: %q", typed.Message)
	}
	// The whole phrase, not the bare digit: a digit alone is found in the
	// temporary path the message also names often enough to pass on one
	// machine and fail on another, which is how this check once went blind.
	if want := fmt.Sprintf("schema version %d", contexts.SchemaVersion+1); !strings.Contains(typed.Message, want) {
		t.Errorf("the message does not name the version (%q): %q", want, typed.Message)
	}
}

func TestSaveRefusesADocumentItCannotReadForAReasonOtherThanAbsence(t *testing.T) {
	// An absent file is a first write. A file that is there and unreadable is
	// not: the shell cannot tell what it would be destroying, which is the one
	// case where guessing is worst.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not refuse a read here")
	}
	root, before := installV1(t)
	if err := os.Chmod(contexts.Path(root), 0o000); err != nil {
		t.Fatalf("Chmod returned %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(contexts.Path(root), 0o600) })

	err := contexts.Save(root, documentV2())
	if err == nil {
		t.Fatal("Save replaced a document it could not read")
	}
	if err := os.Chmod(contexts.Path(root), 0o600); err != nil {
		t.Fatalf("Chmod returned %v", err)
	}
	assertUnchanged(t, root, before, "Save destroyed a document it could not read")
}

func TestSaveReplacesADocumentTooBrokenToParse(t *testing.T) {
	// The version guard decodes one integer and refuses only a version this
	// shell will not write. A file that is not JSON at all has no version to
	// honour, and refusing it would strand a user with a corrupt document and
	// no command that can replace it.
	root := t.TempDir()
	seed(t, root, "{ this is not json")

	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save over a corrupt document returned %v", err)
	}
	if _, err := contexts.Load(root); err != nil {
		t.Fatalf("Load after Save returned %v", err)
	}
}

func TestAnUnwritableDocumentReportsWhyItCouldNotBeWritten(t *testing.T) {
	// A leaf package has no diagnostic log, so a cause dropped here is dropped
	// for good and the user cannot tell a permission they can fix from a full
	// disk.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not refuse a write here")
	}
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}
	directory := filepath.Dir(contexts.Path(root))
	if err := os.Chmod(directory, 0o500); err != nil {
		t.Fatalf("Chmod returned %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(directory, 0o700) })

	err := contexts.Save(root, documentV2())
	assertProblemCode(t, err, "contexts.document_unwritable")
	var typed problem.Problem
	if !errors.As(err, &typed) {
		t.Fatalf("expected a typed problem, got %v", err)
	}
	if !strings.Contains(typed.Message, "permission denied") {
		t.Errorf("the message does not say why: %q", typed.Message)
	}
	// The shell's own layering is not the user's problem, and the message
	// already names the document.
	if strings.Contains(typed.Message, "atomicfile") {
		t.Errorf("the message leaks an internal package name: %q", typed.Message)
	}
}

// installV1 writes a schema version 1 document into an isolated state root and
// reports the root together with the bytes on disk, so a caller can prove a
// refusal left them alone.
func installV1(t *testing.T) (root string, written []byte) {
	t.Helper()
	root = filepath.Join(t.TempDir(), "state")
	if err := fixture.Install(root, fixture.LegacyDocument{
		SchemaVersion:  contexts.SchemaVersionLegacy,
		DefaultContext: "reference-local",
		Contexts: []fixture.LegacyContext{{
			Name:           "reference-local",
			OrganizationID: "reference-org",
			Endpoint:       "https://service.example.test",
			Auth: fixture.LegacyAuth{
				Method:             contexts.MethodDevelopmentCredential,
				CredentialVariable: "CHOREO_REFERENCE_DEV_CREDENTIAL",
			},
		}},
	}); err != nil {
		t.Fatalf("fixture.Install returned %v", err)
	}
	written, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}
	return root, written
}

func assertUnchanged(t *testing.T, root string, before []byte, complaint string) {
	t.Helper()
	after, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatalf("ReadFile returned %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Error(complaint)
	}
}

func TestConcurrentUpdatesDoNotDiscardEachOther(t *testing.T) {
	// The lock spans the read as well as the write. Two invocations that each
	// read, then each write, would have one silently drop the other's context
	// however atomic each individual write was.
	root := t.TempDir()
	if err := contexts.Save(root, documentV2()); err != nil {
		t.Fatalf("Save returned %v", err)
	}

	names := []string{"acme-one", "acme-two", "acme-three", "acme-four"}
	var group sync.WaitGroup
	errs := make(chan error, len(names))
	for _, name := range names {
		group.Add(1)
		go func() {
			defer group.Done()
			errs <- contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
				d.Contexts = append(d.Contexts, namedLike(d.Contexts[0], name))
				return d, nil
			})
		}()
	}
	group.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Update returned %v", err)
		}
	}

	loaded, err := contexts.Load(root)
	if err != nil {
		t.Fatalf("Load returned %v", err)
	}
	if len(loaded.Contexts) != len(names)+1 {
		t.Errorf("the document holds %d contexts, want %d; an update was discarded",
			len(loaded.Contexts), len(names)+1)
	}
}

func TestTheDocumentLockDoesNotShareANamespaceWithACredentialReference(t *testing.T) {
	// cli/locks is the session store's per-credential-reference namespace, and
	// a reference is a bare word. A document lock placed there under any fixed
	// name could collide with a real identity whose reference happened to be
	// that word.
	root := t.TempDir()
	lock := contexts.LockPath(root)
	if lock != contexts.Path(root)+".lock" {
		t.Errorf("LockPath = %q, want the document's own path plus .lock", lock)
	}
	if strings.Contains(lock, filepath.Join("cli", "locks")) {
		t.Errorf("the document lock sits in the session store's namespace: %q", lock)
	}
}

// seed writes document bytes straight to the context document's path, without
// going through the writer under test.
func seed(t *testing.T, root, document string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(contexts.Path(root)), 0o700); err != nil {
		t.Fatalf("MkdirAll returned %v", err)
	}
	if err := os.WriteFile(contexts.Path(root), []byte(document), 0o600); err != nil {
		t.Fatalf("WriteFile returned %v", err)
	}
}

func TestADocumentWrittenBeforeTheRenameIsUpgradedRatherThanFrozen(t *testing.T) {
	// The frozen refusal exists for a version this shell cannot understand.
	// The schema before the rename it understands completely — one member name
	// differs — so freezing it would make every document written by an earlier
	// shell read-only, and the first command after an upgrade would refuse
	// rather than work.
	root := t.TempDir()
	seed(t, root, validV2())
	err := contexts.Update(root, func(d contexts.Document) (contexts.Document, error) {
		d.DefaultContext = "acme-dev"
		return d, nil
	})
	if err != nil {
		t.Fatalf("a pre-rename document was refused rather than upgraded: %v", err)
	}
	written, err := os.ReadFile(contexts.Path(root))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(asJSON(t, written), `"schemaVersion": 4`) ||
		strings.Contains(asJSON(t, written), `"identities"`) || strings.Contains(asJSON(t, written), `"accounts"`) {
		t.Fatalf("the upgraded document was not written as schema version 4:\n%s", written)
	}
}

// namedLike is a copy of a context under another name, holding sessions of its
// own: no two contexts may share a credential reference.
func namedLike(context contexts.Context, name string) contexts.Context {
	context.Name = name
	context.CredentialRef = name
	return context
}
