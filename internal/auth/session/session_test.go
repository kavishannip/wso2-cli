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

package session_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	keyring "github.com/zalando/go-keyring"

	"github.com/wso2/wso2-cli/internal/auth/session"
	"github.com/wso2/wso2-cli/sdk/problem"
)

func TestSaveAndLoadRoundTrip(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	saved := session.Session{
		Issuer:       "https://issuer.example.test",
		RefreshToken: "rt-1",
		AccessToken:  "at-1",
		ExpiresAt:    time.Now().Add(time.Hour).UTC(),
	}
	if err := store.Save("acme-cloud-login", saved); err != nil {
		t.Fatalf("save: %v", err)
	}
	loaded, err := store.Load("acme-cloud-login")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.RefreshToken != "rt-1" || loaded.Issuer != saved.Issuer {
		t.Fatalf("round trip lost data: %+v", loaded)
	}
	if loaded.AccessToken != "at-1" || !loaded.ExpiresAt.Equal(saved.ExpiresAt) {
		t.Fatalf("round trip lost access token or expiry: %+v", loaded)
	}
}

func TestSaveReplacesPreviousEntry(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	first := session.Session{Issuer: "https://issuer.example.test", RefreshToken: "rt-1"}
	second := session.Session{Issuer: "https://issuer.example.test", RefreshToken: "rt-2"}
	if err := store.Save("acme-cloud-login", first); err != nil {
		t.Fatalf("save first: %v", err)
	}
	if err := store.Save("acme-cloud-login", second); err != nil {
		t.Fatalf("save second: %v", err)
	}
	loaded, err := store.Load("acme-cloud-login")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.RefreshToken != "rt-2" {
		t.Fatalf("save did not replace the previous entry: %+v", loaded)
	}
}

func TestMissingEntryIsLoginRequired(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	_, err := store.Load("never-logged-in")
	assertProblemCode(t, err, "auth.login_required")
}

func TestUndecodableEntryIsLoginRequired(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := keyring.Set(session.Service, store.EntryName("acme-cloud-login"), "not json"); err != nil {
		t.Fatalf("seed foreign entry: %v", err)
	}
	_, err := store.Load("acme-cloud-login")
	assertProblemCode(t, err, "auth.login_required")
}

func TestEntryWithoutRefreshTokenIsLoginRequired(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := keyring.Set(session.Service, store.EntryName("acme-cloud-login"), `{"issuer":"https://issuer.example.test"}`); err != nil {
		t.Fatalf("seed stale entry: %v", err)
	}
	_, err := store.Load("acme-cloud-login")
	assertProblemCode(t, err, "auth.login_required")
}

func TestKeyringUnavailableIsTyped(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	store := session.Store{StateRoot: t.TempDir()}
	_, err := store.Load("acme-cloud-login")
	assertProblemCode(t, err, "auth.keyring_unavailable")
}

func TestKeyringUnavailableOnSaveIsTyped(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	store := session.Store{StateRoot: t.TempDir()}
	err := store.Save("acme-cloud-login", session.Session{RefreshToken: "rt-1"})
	assertProblemCode(t, err, "auth.keyring_unavailable")
}

func TestProbeReportsReachableWhenTheKeyIsSimplyAbsent(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Probe(); err != nil {
		t.Fatalf("Probe: %v, want nil: a not-found answer is a reachable store", err)
	}
}

func TestProbeReportsReachableEvenIfSomethingIsStoredUnderItsKey(t *testing.T) {
	keyring.MockInit()
	if err := keyring.Set(session.Service, session.ProbeCredentialRef, "unrelated"); err != nil {
		t.Fatalf("seed the probe key: %v", err)
	}
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Probe(); err != nil {
		t.Fatalf("Probe: %v, want nil: any answer from the backend means it is reachable", err)
	}
}

func TestProbeIsTypedWhenTheKeyringIsUnavailable(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	store := session.Store{StateRoot: t.TempDir()}
	assertProblemCode(t, store.Probe(), "auth.keyring_unavailable")
}

func TestWithLockSerializesWriters(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	var inside, maxInside int32
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			_ = store.WithLock("acme-cloud-login", func() error {
				now := atomic.AddInt32(&inside, 1)
				if now > atomic.LoadInt32(&maxInside) {
					atomic.StoreInt32(&maxInside, now)
				}
				time.Sleep(5 * time.Millisecond)
				atomic.AddInt32(&inside, -1)
				return nil
			})
		}()
	}
	group.Wait()
	if atomic.LoadInt32(&maxInside) != 1 {
		t.Fatalf("lock admitted %d concurrent writers", maxInside)
	}
}

func TestWithLockReleasesOnError(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	sentinel := errors.New("writer failed")
	if err := store.WithLock("acme-cloud-login", func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("writer error not propagated: %v", err)
	}
	// The lock must be free again: a second writer succeeds immediately.
	ran := false
	if err := store.WithLock("acme-cloud-login", func() error { ran = true; return nil }); err != nil {
		t.Fatalf("lock was not released after error: %v", err)
	}
	if !ran {
		t.Fatal("second writer never ran")
	}
}

// writersPerRound is the burst size one round throws at a single reference.
const writersPerRound = 32

// TestWithLockNeverOverlapsWithAbandonedLockFile pins the property the lock
// exists for: no two writers on one credential reference run fn at the same
// time, including when a lock file left behind by a crashed process is already
// sitting at the path.
//
// Each round also asserts that every writer eventually ran. Exclusion on its
// own is a weak oracle — a lock that admits one writer and refuses the other
// thirty-one satisfies it — and that is exactly what a contended acquisition
// that stops retrying looks like.
func TestWithLockNeverOverlapsWithAbandonedLockFile(t *testing.T) {
	keyring.MockInit()
	// Each round is an independent burst of writers arriving together on a
	// reference whose lock file was left behind by a crashed process. Rounds
	// run in parallel, on their own state roots, because admitting a second
	// writer is a race rather than a certainty: one overlap in any round is a
	// failure of the property.
	for round := range 60 {
		t.Run(fmt.Sprintf("round-%02d", round), func(t *testing.T) {
			t.Parallel()
			runAbandonedLockRound(t)
		})
	}
}

func runAbandonedLockRound(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	store := session.Store{StateRoot: root}

	// Age the abandoned file well past any staleness threshold, so every
	// writer in the burst sees the same abandoned lock.
	abandoned := filepath.Join(root, "cli", "locks", "acme-cloud-login.lock")
	if err := os.MkdirAll(filepath.Dir(abandoned), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(abandoned, nil, 0o600); err != nil {
		t.Fatalf("seed abandoned lock: %v", err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(abandoned, old, old); err != nil {
		t.Fatalf("age abandoned lock: %v", err)
	}

	var mu sync.Mutex
	inside, maxInside, entered := 0, 0, 0
	var group sync.WaitGroup
	start := make(chan struct{})
	for range writersPerRound {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			_ = store.WithLock("acme-cloud-login", func() error {
				mu.Lock()
				inside++
				entered++
				if inside > maxInside {
					maxInside = inside
				}
				mu.Unlock()

				time.Sleep(2 * time.Millisecond)

				mu.Lock()
				inside--
				mu.Unlock()
				return nil
			})
		}()
	}
	close(start)
	group.Wait()

	mu.Lock()
	peak, ran := maxInside, entered
	mu.Unlock()
	if peak != 1 {
		t.Fatalf("lock admitted %d concurrent writers on one reference", peak)
	}
	// Exclusion alone is satisfied by a lock that admits one writer and refuses
	// the rest, which is what a contended acquisition that never retries does.
	// Every writer must also get its turn before the deadline.
	if ran != writersPerRound {
		t.Fatalf("only %d of %d writers ran: the lock refused contention instead of waiting for it",
			ran, writersPerRound)
	}
}

// TestWithLockSurvivesKilledHolder covers the crash case end to end: a process
// killed while holding the lock must leave nothing that blocks the next
// acquisition.
func TestWithLockSurvivesKilledHolder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper relies on POSIX process signalling")
	}
	keyring.MockInit()
	root := t.TempDir()

	held := filepath.Join(root, "held")
	helper := exec.Command(os.Args[0], "-test.run=TestHelperHoldsSessionLock", "-test.timeout=60s")
	helper.Env = append(os.Environ(), lockHelperEnv+"="+root)
	if err := helper.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	defer func() {
		_ = helper.Process.Kill()
		_, _ = helper.Process.Wait()
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(held); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("helper never took the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := helper.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_, _ = helper.Process.Wait()

	store := session.Store{StateRoot: root}
	ran := false
	if err := store.WithLock("acme-cloud-login", func() error { ran = true; return nil }); err != nil {
		t.Fatalf("lock not recovered after holder was killed: %v", err)
	}
	if !ran {
		t.Fatal("writer never ran after holder was killed")
	}
}

// lockHelperEnv carries the state root into the helper subprocess and is what
// makes TestHelperHoldsSessionLock do anything at all.
const lockHelperEnv = "CHOREO_CLI_TEST_LOCK_HELPER_ROOT"

// TestHelperHoldsSessionLock is not a test: it is the subprocess body for
// TestWithLockSurvivesKilledHolder. It takes the lock, signals that it holds
// it, and blocks until it is killed.
func TestHelperHoldsSessionLock(t *testing.T) {
	root := os.Getenv(lockHelperEnv)
	if root == "" {
		t.Skip("helper process only")
	}
	keyring.MockInit()
	store := session.Store{StateRoot: root}
	_ = store.WithLock("acme-cloud-login", func() error {
		if err := os.WriteFile(filepath.Join(root, "held"), nil, 0o600); err != nil {
			return err
		}
		select {}
	})
}

func assertProblemCode(t *testing.T, err error, code string) {
	t.Helper()
	var typed problem.Problem
	if !errors.As(err, &typed) || typed.Code != code {
		t.Fatalf("expected problem code %q, got %v", code, err)
	}
	if typed.Category != problem.CategoryAuthPolicy {
		t.Fatalf("expected auth_policy category, got %q", typed.Category)
	}
}

func TestDeleteRemovesTheEntry(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Save("acme-cloud-login",
		session.Session{Issuer: "https://issuer.example.test", RefreshToken: "rt-1"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	removed, err := store.Delete("acme-cloud-login")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !removed {
		t.Error("delete did not report removing the entry it removed")
	}
	_, err = store.Load("acme-cloud-login")
	assertProblemCode(t, err, "auth.login_required")
}

// Deleting what is not there is the state the caller asked for, so it is not a
// failure. Logging out twice must not turn the second attempt into an error a
// user has to interpret.
func TestDeleteMissingEntrySucceeds(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	removed, err := store.Delete("never-logged-in")
	if err != nil {
		t.Fatalf("delete of a missing entry: %v", err)
	}
	if removed {
		t.Error("delete reported removing an entry that was never there")
	}
}

// A stale entry Load refuses to read is still an entry, and deleting it reports
// that something was removed. Load cannot distinguish it from a missing one, so
// this is the only way a caller learns a session was really ended.
func TestDeleteReportsRemovingAnUnreadableEntry(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := keyring.Set(session.Service, store.EntryName("acme-cloud-login"), "not json"); err != nil {
		t.Fatalf("seed foreign entry: %v", err)
	}
	removed, err := store.Delete("acme-cloud-login")
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !removed {
		t.Error("delete did not report removing an unreadable entry")
	}
}

// Stored answers existence, not usability: an entry Load would refuse as
// unreadable is still stored, and a missing one is not, without either answer
// being an error.
func TestStoredDistinguishesAbsenceFromPresence(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	stored, err := store.Stored("never-logged-in")
	if err != nil {
		t.Fatalf("stored of a missing entry: %v", err)
	}
	if stored {
		t.Error("an entry that was never written is reported as stored")
	}
	if err := keyring.Set(session.Service, store.EntryName("acme-cloud-login"), "not json"); err != nil {
		t.Fatalf("seed foreign entry: %v", err)
	}
	stored, err = store.Stored("acme-cloud-login")
	if err != nil {
		t.Fatalf("stored of an unreadable entry: %v", err)
	}
	if !stored {
		t.Error("an unreadable entry is still an entry, and is not reported as stored")
	}
}

func TestKeyringUnavailableOnStoredIsTyped(t *testing.T) {
	keyring.MockInitWithError(errors.New("no secret service"))
	store := session.Store{StateRoot: t.TempDir()}
	_, err := store.Stored("acme-cloud-login")
	assertProblemCode(t, err, "auth.keyring_unavailable")
}

// Deleting one reference leaves every other session alone. Two identities on
// one machine share the service name and are separated only by the reference.
func TestDeleteLeavesOtherReferences(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	for _, ref := range []string{"acme-cloud-login", "acme-staging-login"} {
		if err := store.Save(ref,
			session.Session{Issuer: "https://issuer.example.test", RefreshToken: "rt-" + ref}); err != nil {
			t.Fatalf("save %s: %v", ref, err)
		}
	}
	if _, err := store.Delete("acme-cloud-login"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	loaded, err := store.Load("acme-staging-login")
	if err != nil {
		t.Fatalf("load the untouched reference: %v", err)
	}
	if loaded.RefreshToken != "rt-acme-staging-login" {
		t.Fatalf("the untouched reference changed: %+v", loaded)
	}
}

func TestAProductSessionRoundTripsItsStrategyClientAndScopes(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	saved := session.Session{Issuer: "https://apim.example", RefreshToken: "rt", Strategy: "federated",
		ClientID: "cli-sso", Scopes: []string{"apim:api_view"}}
	if err := store.Save("thunder.apim", saved); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("thunder.apim")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Strategy != "federated" || loaded.ClientID != "cli-sso" || len(loaded.Scopes) != 1 {
		t.Fatalf("loaded %+v", loaded)
	}
	// The login session under the bare reference is untouched by the product one.
	if _, err := store.Load("thunder"); err == nil {
		t.Fatal("a product session answered for the login reference")
	}
}

func TestASessionWrittenBeforeStrategiesExistedStillLoads(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := keyring.Set(session.Service, store.EntryName("legacy"), `{"issuer":"https://is.example","refreshToken":"rt"}`); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("legacy")
	if err != nil || loaded.Strategy != "" || loaded.RefreshToken != "rt" {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}
}

// macOS's secure-store tool refuses an entry whose command exceeds 4096
// bytes, and a session holding an access token and an identity token beside
// its refresh token is larger than that once encoded. The two large tokens
// therefore live in side entries of their own, and the session entry itself
// stays small.
func TestLargeTokensLiveInSideEntries(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	written := recordWrites(t)
	saved := session.Session{Issuer: "https://apim.example", RefreshToken: "rt", AccessToken: "at", IDToken: "idt"}
	if err := store.Save("thunder.apim", saved); err != nil {
		t.Fatal(err)
	}
	raw, err := keyring.Get(session.Service, store.EntryName("thunder.apim"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, `"accessToken"`) || strings.Contains(raw, `"idToken"`) {
		t.Fatalf("the session entry carries a large token inline: %s", raw)
	}
	loaded, err := store.Load("thunder.apim")
	if err != nil || loaded.AccessToken != "at" || loaded.IDToken != "idt" || loaded.RefreshToken != "rt" {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}
	// Saving a session without the tokens drops the side entries too, so a
	// later load cannot resurrect a token from an earlier session.
	if err := store.Save("thunder.apim", session.Session{Issuer: "https://apim.example", RefreshToken: "rt2"}); err != nil {
		t.Fatal(err)
	}
	if loaded, _ := store.Load("thunder.apim"); loaded.AccessToken != "" || loaded.IDToken != "" {
		t.Fatalf("a stale side entry survived a save: %+v", loaded)
	}
	if err := store.Save("thunder.apim", saved); err != nil {
		t.Fatal(err)
	}
	if removed, err := store.Delete("thunder.apim"); err != nil || !removed {
		t.Fatalf("delete: %v %v", removed, err)
	}
	for _, key := range written.keys {
		if _, err := keyring.Get(session.Service, key); err == nil {
			t.Fatalf("%s survived delete", key)
		}
	}
}

// A session written before the side entries existed carries its access token
// inline, and still loads.
func TestAnInlineAccessTokenStillLoads(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := keyring.Set(session.Service, store.EntryName("legacy"), `{"issuer":"https://is.example","refreshToken":"rt","accessToken":"inline"}`); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("legacy")
	if err != nil || loaded.AccessToken != "inline" {
		t.Fatalf("loaded %+v, %v", loaded, err)
	}
}

// TestTwoStateRootsNeverShareASession proves a session is served only to the
// state root that stored it: two CHOREO_HOMEs whose context documents both name
// an identity "thunder" hold two sessions, not one.
func TestTwoStateRootsNeverShareASession(t *testing.T) {
	keyring.MockInit()
	first := session.Store{StateRoot: t.TempDir()}
	second := session.Store{StateRoot: t.TempDir()}
	if err := first.Save("thunder", session.Session{Issuer: "http://localhost:8492", RefreshToken: "rt-first"}); err != nil {
		t.Fatalf("save under the first root: %v", err)
	}

	_, err := second.Load("thunder")
	assertProblemCode(t, err, "auth.login_required")

	if err := second.Save("thunder", session.Session{Issuer: "http://localhost:8492", RefreshToken: "rt-second"}); err != nil {
		t.Fatalf("save under the second root: %v", err)
	}
	loaded, err := first.Load("thunder")
	if err != nil {
		t.Fatalf("load under the first root: %v", err)
	}
	if loaded.RefreshToken != "rt-first" {
		t.Errorf("the first root reads %q, want its own session rt-first", loaded.RefreshToken)
	}
	if removed, err := second.Delete("thunder"); err != nil || !removed {
		t.Fatalf("delete under the second root: removed=%v err=%v", removed, err)
	}
	if _, err := first.Load("thunder"); err != nil {
		t.Errorf("deleting the second root's session removed the first root's: %v", err)
	}
}

// TestALegacyEntryUnderTheBareReferenceIsNotServed proves an entry written
// by a shell that keyed sessions by the credential reference alone is not
// read as this root's session: nothing can tell which root wrote it.
func TestALegacyEntryUnderTheBareReferenceIsNotServed(t *testing.T) {
	keyring.MockInit()
	if err := keyring.Set(session.Service, "thunder", `{"issuer":"http://localhost:8492","refreshToken":"rt-legacy"}`); err != nil {
		t.Fatalf("seed a legacy entry: %v", err)
	}
	store := session.Store{StateRoot: t.TempDir()}

	_, err := store.Load("thunder")
	assertProblemCode(t, err, "auth.login_required")

	// A login under the new key retires the legacy entry, so a token nothing
	// can read any more does not stay on the machine.
	if err := store.Save("thunder", session.Session{Issuer: "http://localhost:8492", RefreshToken: "rt-new"}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, err := keyring.Get(session.Service, "thunder"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("the legacy entry survived a save under the same reference: %v", err)
	}
}

// TestEntryNameIsTheReferenceScopedToTheRoot pins the shape of the key: the
// credentialRef, then a digest of the state root, so two state roots naming
// the same reference never collide in the operating system's secure store.
func TestEntryNameIsTheReferenceScopedToTheRoot(t *testing.T) {
	store := session.Store{StateRoot: t.TempDir()}
	name := store.EntryName("thunder")
	if !strings.HasPrefix(name, "thunder@") || len(name) == len("thunder@") {
		t.Errorf("entry name = %q, want the reference followed by @ and a digest", name)
	}
	if other := (session.Store{StateRoot: t.TempDir()}).EntryName("thunder"); other == name {
		t.Errorf("two roots derive the same entry name %q", name)
	}
	if again := store.EntryName("thunder"); again != name {
		t.Errorf("the entry name is not stable: %q then %q", name, again)
	}
}

// A login session from a fresh ThunderID sign-in carries three JSON web
// tokens and a device secret. Each keychain value must still fit the 4096-byte
// command macOS's secure-store tool accepts, which go-keyring builds by
// base64-encoding the value behind a prefix.
func TestAFullLoginSessionFitsTheMacOSSecureStore(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	written := recordWrites(t)
	scopes := make([]string, 24)
	for i := range scopes {
		scopes[i] = fmt.Sprintf("ap:rest_api:deployment:%02d", i)
	}
	saved := session.Session{
		Issuer:                "https://platform-idp-development.gateway.dev.cloud.wso2.com",
		RefreshToken:          tokenOfLength(1600),
		AccessToken:           tokenOfLength(2200),
		IDToken:               tokenOfLength(2000),
		DeviceSecret:          tokenOfLength(1800),
		ExpiresAt:             time.Now(),
		SessionExpiresAt:      time.Now(),
		DeviceSecretExpiresAt: time.Now(),
		Subject:               "0d5e8b1c-3f4a-4c2e-9a1b-ac0e00000001",
		Name:                  "A Person With A Rather Long Display Name",
		Email:                 "a.person.with.a.long.address@example.com",
		Strategy:              "direct",
		ClientID:              "WSO2_CLI",
		Scopes:                scopes,
		Granted:               append([]string{"openid", "profile", "email", "device_sso"}, scopes...),
		Resource:              "https://apim.example.test/api/am/publisher",
		Audience:              "https://apim.example.test/api/am/publisher",
		Bound:                 true,
	}
	if err := store.Save("cloud-dev", saved); err != nil {
		t.Fatal(err)
	}
	if len(written.keys) != 6 {
		t.Errorf("the save wrote %d entries, want the pending marker, the session entry and four side entries",
			len(written.keys))
	}
	for _, key := range written.keys {
		value, err := keyring.Get(session.Service, key)
		if err != nil && strings.HasSuffix(key, "#pending") {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if n := macOSSetCommandLength(session.Service, key, value); n > 4096 {
			t.Errorf("%s needs a %d-byte secure-store command, over macOS's 4096", key, n)
		}
	}
	loaded, err := store.Load("cloud-dev")
	if err != nil || loaded.RefreshToken != saved.RefreshToken || loaded.DeviceSecret != saved.DeviceSecret ||
		loaded.AccessToken != saved.AccessToken || loaded.IDToken != saved.IDToken {
		t.Fatalf("the session did not round-trip: %v", err)
	}
	if removed, err := store.Delete("cloud-dev"); err != nil || !removed {
		t.Fatalf("delete: %v %v", removed, err)
	}
	for _, key := range written.keys {
		if _, err := keyring.Get(session.Service, key); err == nil {
			t.Errorf("%s survived delete", key)
		}
	}
}

// The backend's own answer stays reachable through the error chain for the
// diagnostic log, though the rendered problem leaves it out.
func TestAnUnavailableBackendKeepsItsOwnError(t *testing.T) {
	backend := errors.New("data passed to Set was too big")
	keyring.MockInitWithError(backend)
	store := session.Store{StateRoot: t.TempDir()}
	err := store.Save("acme-cloud-login", session.Session{RefreshToken: "rt-1"})
	assertProblemCode(t, err, "auth.keyring_unavailable")
	if !errors.Is(err, backend) {
		t.Errorf("the backend's error is not in the chain: %v", err)
	}
}

func tokenOfLength(n int) string {
	return strings.Repeat("a", n/3) + "." + strings.Repeat("b", n/3) + "." + strings.Repeat("c", n-2*(n/3)-2)
}

// macOSSetCommandLength mirrors go-keyring's darwin Set, which refuses a
// command over 4096 bytes.
func macOSSetCommandLength(service, account, value string) int {
	quoted := "go-keyring-base64:" + base64.StdEncoding.EncodeToString([]byte(value))
	return len(fmt.Sprintf("add-generic-password -U -s '%s' -a '%s' -w '%s'\n", service, account, quoted))
}

// A save that wrote the session entry and failed before all its side entries
// leaves the entry naming a generation the side entries do not carry; the
// side entries of the earlier save, perhaps another person's or another
// organization's, are not read with it.
func TestASaveThatFailedPartwayLeavesNoSession(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	earlier := session.Session{Issuer: "https://is.example", RefreshToken: "rt-a", AccessToken: "at-a", DeviceSecret: "ds-a"}
	if err := store.Save("cloud-dev", earlier); err != nil {
		t.Fatal(err)
	}
	name := store.EntryName("cloud-dev")
	raw, err := keyring.Get(session.Service, name)
	if err != nil {
		t.Fatal(err)
	}
	var written map[string]any
	if err := json.Unmarshal([]byte(raw), &written); err != nil {
		t.Fatal(err)
	}
	written["subject"] = "someone-else"
	written["generation"] = "0000000000000000"
	later, _ := json.Marshal(written)
	if err := keyring.Set(session.Service, name, string(later)); err != nil {
		t.Fatal(err)
	}
	_, err = store.Load("cloud-dev")
	assertProblemCode(t, err, "auth.login_required")
}

// An earlier shell keeps the refresh token and device secret inline and the
// identity tokens in unmarked side entries, and its logout removes only those.
// The side entries it does not know of are never read with its entry.
func TestAnEarlierShellsEntryReadsOnlyTheSideEntriesItOwns(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt-new", DeviceSecret: "ds-new"}); err != nil {
		t.Fatal(err)
	}
	name := store.EntryName("cloud-dev")
	for key, value := range map[string]string{
		name:             `{"issuer":"https://is.example","refreshToken":"rt-old"}`,
		name + "#access": "at-old",
		name + "#id":     "idt-old",
	} {
		if err := keyring.Set(session.Service, key, value); err != nil {
			t.Fatal(err)
		}
	}
	loaded, err := store.Load("cloud-dev")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RefreshToken != "rt-old" || loaded.DeviceSecret != "" || loaded.AccessToken != "at-old" || loaded.IDToken != "idt-old" {
		t.Fatalf("loaded %+v", loaded)
	}
}

// An earlier shell's inline entry moves into side entries on the next save.
func TestAnEarlierShellsInlineEntryIsSplitOnTheNextSave(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	name := store.EntryName("cloud-dev")
	if err := keyring.Set(session.Service, name, `{"issuer":"https://is.example","refreshToken":"rt","accessToken":"at","deviceSecret":"ds"}`); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Load("cloud-dev")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save("cloud-dev", loaded); err != nil {
		t.Fatal(err)
	}
	raw, err := keyring.Get(session.Service, name)
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`"rt"`, `"at"`, `"ds"`} {
		if strings.Contains(raw, value) {
			t.Errorf("the entry still carries %s inline: %s", value, raw)
		}
	}
	again, err := store.Load("cloud-dev")
	if err != nil || again.RefreshToken != "rt" || again.AccessToken != "at" || again.DeviceSecret != "ds" {
		t.Fatalf("loaded %+v, %v", again, err)
	}
}

// pausingStore is the OS secure store with a pause before every write, in
// which another invocation reads.
type pausingStore struct{ pause func() }

func (p pausingStore) Get(service, user string) (string, error) { return keyring.Get(service, user) }

func (p pausingStore) Set(service, user, password string) error {
	p.pause()
	return keyring.Set(service, user, password)
}

func (p pausingStore) Delete(service, user string) error {
	p.pause()
	return keyring.Delete(service, user)
}

// A read in the middle of a save finds one whole session, the earlier one or
// the new one, and never none.
func TestAReadDuringASaveFindsOneWholeSession(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	earlier := session.Session{Issuer: "https://is.example", RefreshToken: "rt-a", AccessToken: "at-a", IDToken: "idt-a", DeviceSecret: "ds-a"}
	later := session.Session{Issuer: "https://is.example", RefreshToken: "rt-b", AccessToken: "at-b", IDToken: "idt-b"}
	if err := store.Save("cloud-dev", earlier); err != nil {
		t.Fatal(err)
	}
	pauses := 0
	defer session.UseSecureStore(pausingStore{pause: func() {
		pauses++
		loaded, err := store.Load("cloud-dev")
		switch {
		case err != nil:
			t.Errorf("pause %d: %v", pauses, err)
		case loaded.RefreshToken == "rt-a" && (loaded.AccessToken != "at-a" || loaded.DeviceSecret != "ds-a"),
			loaded.RefreshToken == "rt-b" && (loaded.AccessToken != "at-b" || loaded.DeviceSecret != ""):
			t.Errorf("pause %d: a mix of two sessions: %+v", pauses, loaded)
		}
	}})()

	if err := store.Save("cloud-dev", later); err != nil {
		t.Fatal(err)
	}
	if pauses == 0 {
		t.Fatal("the save wrote nothing")
	}
	if loaded, err := store.Load("cloud-dev"); err != nil || loaded.RefreshToken != "rt-b" || loaded.DeviceSecret != "" {
		t.Fatalf("after the save: %+v, %v", loaded, err)
	}
}

// recorded is every key a test's saves wrote.
type recorded struct{ keys []string }

func recordWrites(t *testing.T) *recorded {
	t.Helper()
	written := &recorded{}
	t.Cleanup(session.UseSecureStore(recordingStore{written}))
	return written
}

type recordingStore struct{ written *recorded }

func (r recordingStore) Get(service, user string) (string, error) { return keyring.Get(service, user) }

func (r recordingStore) Set(service, user, password string) error {
	if !slices.Contains(r.written.keys, user) {
		r.written.keys = append(r.written.keys, user)
	}
	return keyring.Set(service, user, password)
}

func (r recordingStore) Delete(service, user string) error { return keyring.Delete(service, user) }

// crashingStore dies, as the process would, on the write of one key, and
// records the keys it wrote before.
type crashingStore struct {
	at      string
	written *recorded
}

func (c crashingStore) Get(service, user string) (string, error) { return keyring.Get(service, user) }

func (c crashingStore) Set(service, user, password string) error {
	if user == c.at {
		panic("crashed")
	}
	c.written.keys = append(c.written.keys, user)
	return keyring.Set(service, user, password)
}

func (c crashingStore) Delete(service, user string) error { return keyring.Delete(service, user) }

// crashBeforeTheEntry runs a save that dies after its side entries and before
// its session entry, into the keys it wrote.
func crashBeforeTheEntry(t *testing.T, store session.Store, ref string, value session.Session, written *recorded) {
	t.Helper()
	restore := session.UseSecureStore(crashingStore{at: store.EntryName(ref), written: written})
	defer restore()
	defer func() {
		if recover() == nil {
			t.Fatal("the save did not reach its session entry")
		}
	}()
	_ = store.Save(ref, value)
}

// A save that died before its session entry leaves tokens nothing reads; the
// next save or delete of that reference removes them.
func TestTheTokensOfASaveThatDiedAreRemovedByTheNextSaveOrDelete(t *testing.T) {
	for name, next := range map[string]func(store session.Store) error{
		"delete": func(store session.Store) error { _, err := store.Delete("cloud-dev"); return err },
		"save": func(store session.Store) error {
			return store.Save("cloud-dev", session.Session{RefreshToken: "rt-c"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			store := session.Store{StateRoot: t.TempDir()}
			if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt-a", DeviceSecret: "ds-a"}); err != nil {
				t.Fatal(err)
			}
			var abandoned recorded
			crashBeforeTheEntry(t, store, "cloud-dev", session.Session{RefreshToken: "rt-b", DeviceSecret: "ds-b"}, &abandoned)
			if len(abandoned.keys) == 0 {
				t.Fatal("the save that died wrote nothing")
			}

			if err := next(store); err != nil {
				t.Fatal(err)
			}
			for _, key := range abandoned.keys {
				if value, err := keyring.Get(session.Service, key); err == nil && strings.Contains(value, "-b") {
					t.Errorf("%s from the save that died survived", key)
				}
			}
		})
	}
}

// hookedStore is the OS secure store that runs a hook after every read.
type hookedStore struct{ after func(user string) }

func (h hookedStore) Get(service, user string) (string, error) {
	value, err := keyring.Get(service, user)
	h.after(user)
	return value, err
}

func (h hookedStore) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

func (h hookedStore) Delete(service, user string) error { return keyring.Delete(service, user) }

// A save that lands while a read is collecting the side entries does not leave
// that read holding part of the earlier session.
func TestAReadThatASaveOvertakesFindsOneWholeSession(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	earlier := session.Session{Issuer: "https://is.example", RefreshToken: "rt-a", AccessToken: "at-a", IDToken: "idt-a", DeviceSecret: "ds-a"}
	later := session.Session{Issuer: "https://is.example", RefreshToken: "rt-b", AccessToken: "at-b", IDToken: "idt-b", DeviceSecret: "ds-b"}
	if err := store.Save("cloud-dev", earlier); err != nil {
		t.Fatal(err)
	}
	overtaken := false
	defer session.UseSecureStore(hookedStore{after: func(user string) {
		if overtaken || !strings.Contains(user, "#refresh.") {
			return
		}
		overtaken = true
		restore := session.UseSecureStore(hookedStore{after: func(string) {}})
		defer restore()
		if err := store.Save("cloud-dev", later); err != nil {
			t.Error(err)
		}
	}})()

	loaded, err := store.Load("cloud-dev")
	if err != nil {
		t.Fatal(err)
	}
	if !overtaken {
		t.Fatal("no save overtook the read")
	}
	if !reflect.DeepEqual(loaded, earlier) && !reflect.DeepEqual(loaded, later) {
		t.Fatalf("loaded a mix of two sessions: %+v", loaded)
	}
}

// failingStore is the OS secure store with reads of one key failing.
type failingStore struct{ failing func(user string) bool }

func (f failingStore) Get(service, user string) (string, error) {
	if f.failing(user) {
		return "", errors.New("the secure store did not answer")
	}
	return keyring.Get(service, user)
}

func (f failingStore) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

func (f failingStore) Delete(service, user string) error { return keyring.Delete(service, user) }

func TestASideEntryTheStoreCannotReadIsReportedAsTheStore(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt", AccessToken: "at"}); err != nil {
		t.Fatal(err)
	}
	defer session.UseSecureStore(failingStore{failing: func(user string) bool { return strings.Contains(user, "#refresh.") }})()

	_, err := store.Load("cloud-dev")
	assertProblemCode(t, err, "auth.keyring_unavailable")
}

// A save or delete that cannot read the entry it replaces changes nothing,
// rather than leave that entry's side entries behind.
func TestAnEntryTheStoreCannotReadIsLeftAsItWas(t *testing.T) {
	for name, change := range map[string]func(store session.Store) error{
		"delete": func(store session.Store) error { _, err := store.Delete("cloud-dev"); return err },
		"save":   func(store session.Store) error { return store.Save("cloud-dev", session.Session{RefreshToken: "rt-b"}) },
	} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			store := session.Store{StateRoot: t.TempDir()}
			earlier := session.Session{RefreshToken: "rt-a", AccessToken: "at-a"}
			if err := store.Save("cloud-dev", earlier); err != nil {
				t.Fatal(err)
			}
			name := store.EntryName("cloud-dev")
			restore := session.UseSecureStore(failingStore{failing: func(user string) bool { return user == name }})

			err := change(store)
			restore()
			assertProblemCode(t, err, "auth.keyring_unavailable")
			if loaded, err := store.Load("cloud-dev"); err != nil || !reflect.DeepEqual(loaded, earlier) {
				t.Fatalf("after the refused %s: %+v, %v", name, loaded, err)
			}
		})
	}
}

func TestASecondReadOfTheEntryTheStoreCannotAnswerIsReportedAsTheStore(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt"}); err != nil {
		t.Fatal(err)
	}
	name := store.EntryName("cloud-dev")
	reads := 0
	defer session.UseSecureStore(failingStore{failing: func(user string) bool {
		if user != name {
			return false
		}
		reads++
		return reads == 2
	}})()

	_, err := store.Load("cloud-dev")
	assertProblemCode(t, err, "auth.keyring_unavailable")
}

// deleteFailingStore is the OS secure store with deletes of some keys failing.
type deleteFailingStore struct{ failing func(user string) bool }

func (d deleteFailingStore) Get(service, user string) (string, error) {
	return keyring.Get(service, user)
}

func (d deleteFailingStore) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}

func (d deleteFailingStore) Delete(service, user string) error {
	if d.failing(user) {
		return errors.New("the secure store did not answer")
	}
	return keyring.Delete(service, user)
}

// A save that cannot remove a dead save's tokens keeps the marker that names
// them, so a later save still can.
func TestTokensADeadSaveLeftStayFindableUntilTheyAreRemoved(t *testing.T) {
	keyring.MockInit()
	store := session.Store{StateRoot: t.TempDir()}
	if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt-a"}); err != nil {
		t.Fatal(err)
	}
	var abandoned recorded
	crashBeforeTheEntry(t, store, "cloud-dev", session.Session{RefreshToken: "rt-b", DeviceSecret: "ds-b"}, &abandoned)

	restore := session.UseSecureStore(deleteFailingStore{failing: func(user string) bool { return strings.Contains(user, "#device.") }})
	err := store.Save("cloud-dev", session.Session{RefreshToken: "rt-c"})
	restore()
	assertProblemCode(t, err, "auth.keyring_unavailable")

	if err := store.Save("cloud-dev", session.Session{RefreshToken: "rt-c"}); err != nil {
		t.Fatal(err)
	}
	for _, key := range abandoned.keys {
		if value, err := keyring.Get(session.Service, key); err == nil && strings.Contains(value, "-b") {
			t.Errorf("%s from the save that died survived", key)
		}
	}
}
