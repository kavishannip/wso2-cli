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

// Package session persists interactive login sessions in the OS secure store.
//
// One credential reference under one state root maps to one keychain entry.
// The entry is the only place a refresh token lives: it is never written to a
// file, and the state root hosts only the advisory lock files that keep
// refresh-token rotation single-writer across concurrent shell invocations.
//
// The entry is named by the reference and a digest of the state root, so two
// state roots (two CHOREO_HOMEs) whose context documents both name an identity
// "thunder" never share a session: a session is served only to the root that
// stored it. See EntryName.
package session

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	keyring "github.com/zalando/go-keyring"

	"github.com/wso2/wso2-cli/sdk/problem"
)

// secureStore is the OS secure store; a test stands in a store of its own.
var secureStore backend = osSecureStore{}

type backend interface {
	Get(service, user string) (string, error)
	Set(service, user, password string) error
	Delete(service, user string) error
}

type osSecureStore struct{}

func (osSecureStore) Get(service, user string) (string, error) { return keyring.Get(service, user) }
func (osSecureStore) Set(service, user, password string) error {
	return keyring.Set(service, user, password)
}
func (osSecureStore) Delete(service, user string) error { return keyring.Delete(service, user) }

// Service is the OS secure store service name every session entry lives under.
const Service = "wso2-cli"

// Session is one identity's interactive login state, stored as a single
// keychain entry. It exists only inside the shell and the OS secure store.
type Session struct {
	Issuer       string    `json:"issuer"`
	RefreshToken string    `json:"refreshToken"`
	AccessToken  string    `json:"accessToken,omitempty"`
	ExpiresAt    time.Time `json:"expiresAt,omitempty"`
	// Subject is the verified identity token's subject, recorded at login.
	// omitempty so a keychain entry written before this field existed decodes
	// with it empty rather than failing to decode: encoding/json leaves an
	// absent JSON member as the Go zero value. choreo whoami is the one place
	// that reads this field, and it renders an empty Subject as unknown rather
	// than as a blank field, rather than this type asserting a guarantee it
	// cannot enforce.
	Subject string `json:"subject,omitempty"`
	// Name is the human-readable display name the login resolved for the
	// signed-in person — the identity token's name claim, given_name and
	// family_name joined, or email, whichever oauthflow's displayName found
	// first (internal/auth/oauthflow/login.go). omitempty, so an entry written
	// before this field existed decodes with it empty rather than failing to
	// decode, exactly as Subject's own comment explains. choreo whoami is the one
	// place that reads it, and it falls back to the subject it already knows
	// rather than rendering a blank field or inventing a name.
	Name string `json:"name,omitempty"`
	// Email is the verified identity token's email claim, recorded at login
	// when the token carries one. omitempty for the reason Subject gives. choreo
	// whoami reads it to say who is signed in.
	Email string `json:"email,omitempty"`
	// SessionExpiresAt is when the REFRESH token stops working, not the access
	// token — see ExpiresAt above for that one. It is the zero value whenever
	// the issuer has not disclosed a refresh-token lifetime, which most
	// issuers today do not; nothing in this package treats that as an error,
	// and nothing here invents a substitute for it.
	SessionExpiresAt time.Time `json:"sessionExpiresAt,omitempty"`
	// Strategy is how this session was obtained (a contexts.Strategy* value),
	// ClientID the client it was obtained as, and Scopes what it was
	// authorized for. choreo whoami reports the document's own strategy for a
	// product, not this field; what these three guard is drift instead — a
	// product whose namespace sorts ahead of the current login product can
	// become the login product itself the moment it is recorded, and
	// sessionSource.renew refuses to present a session recorded here for a
	// different client or scope set as if it belonged to the product now
	// asking. omitempty, so an entry written before they existed decodes with
	// them empty rather than failing to decode: encoding/json leaves an
	// absent JSON member as the Go zero value.
	Strategy string `json:"strategy,omitempty"`
	// IDToken is the identity token the authorization returned, kept so that
	// choreo logout can name this session to the provider's end-session
	// endpoint. It is not a credential: it grants nothing and was verified
	// before it was stored.
	IDToken  string   `json:"idToken,omitempty"`
	ClientID string   `json:"clientId,omitempty"`
	Scopes   []string `json:"scopes,omitempty"`
	// Resource is the RFC 8707 resource indicator the session was authorized
	// for, and Audience the audience its tokens are proved against. Bound
	// records that this entry carries them at all: an entry written before
	// they existed decodes with Bound false, and is reused only by a record
	// that asks for no resource, since nothing says which resource it holds.
	// Together with Issuer, ClientID, Scopes and Strategy they are the
	// session's binding, which sessionSource.renew compares with the record
	// asking before it presents the session (ADR 0016).
	Resource string `json:"resource,omitempty"`
	Audience string `json:"audience,omitempty"`
	Bound    bool   `json:"bound,omitempty"`
	// Granted are the scopes the authorization that established the session
	// issued, when the issuer stated them. It may be fewer than Scopes: an
	// issuer such as ThunderID leaves out a scope the user's roles do not
	// carry and still answers 200. Nil for a session stored before the field
	// existed, or from an issuer that stated nothing.
	Granted []string `json:"granted,omitzero"`
	// DeviceSecret is the ThunderID device secret the login's sign-in
	// returned, kept on the login session alone so that ending the login
	// session ends it too. Each further product session is obtained from it
	// without a browser while the sign-on it describes lasts.
	// DeviceSecretExpiresAt is its exp claim, zero when it states none.
	DeviceSecret          string    `json:"deviceSecret,omitempty"`
	DeviceSecretExpiresAt time.Time `json:"deviceSecretExpiresAt,omitempty"`
	// EstablishedBy is how a session was obtained when it was not a browser
	// authorization: EstablishedByDeviceSecret, EstablishedByDeviceCode, or
	// empty.
	EstablishedBy string `json:"establishedBy,omitempty"`
}

// EstablishedByDeviceSecret marks a session obtained by exchanging the login
// session's device secret.
const EstablishedByDeviceSecret = "device-secret"

// EstablishedByDeviceCode marks a session obtained by an RFC 8628 device
// authorization.
const EstablishedByDeviceCode = "device-code"

// Store reads and writes sessions in the OS secure store.
type Store struct {
	// StateRoot hosts the advisory lock files, never session content.
	StateRoot string
}

// EntryName is the secure-store name a credential reference's session lives
// under: the reference, '@', and a digest of the state root.
//
// The digest is what keeps one root from reading another's session. Its input
// is the root's cleaned path, so the same CHOREO_HOME spelled two ways is one
// root, and '@' is admitted by neither a credential reference nor a product
// namespace, so the name can never be mistaken for a reference of its own.
// The digest is truncated because it identifies a root rather than protecting
// anything: the store it names is what protects the session.
func (s Store) EntryName(ref string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(s.StateRoot)))
	return ref + "@" + hex.EncodeToString(sum[:rootDigestBytes])
}

// rootDigestBytes is how much of the state root's digest the entry name keeps.
const rootDigestBytes = 8

// Load returns the stored session for a credential reference.
//
// A missing entry is auth.login_required; an unavailable keyring backend is
// auth.keyring_unavailable. An unreadable or undecodable entry is
// auth.login_required as well: stale entries are re-logged-in, not repaired.
//
// An entry a shell before this one stored under the bare reference is not
// read: nothing records which root wrote it, and a fresh root that read it
// would be reporting, and refreshing, another deployment's session. Such an
// entry is retired by the next Save or Delete under the same reference.
func (s Store) Load(ref string) (Session, error) {
	name := s.EntryName(ref)
	previous := ""
	for range loadAttempts {
		value, err := secureStore.Get(Service, name)
		switch {
		case errors.Is(err, keyring.ErrNotFound):
			return Session{}, loginRequired("no stored login session exists for the selected context",
				"Run choreo login to establish a session for this context.")
		case err != nil:
			return Session{}, keyringUnavailable(err)
		case value == previous:
			// A stale or foreign entry is indistinguishable from no session.
			return Session{}, unreadable()
		}
		var stored entry
		if json.Unmarshal([]byte(value), &stored) != nil {
			return Session{}, unreadable()
		}
		session := stored.Session
		if err := readSideEntries(name, stored.Generation, &session); err != nil {
			return Session{}, err
		}
		// A save may have moved the entry to a new generation, and retired
		// the side entries this one names, while they were being read.
		again, err := secureStore.Get(Service, name)
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return Session{}, keyringUnavailable(err)
		}
		if err == nil && again == value && session.RefreshToken != "" {
			return session, nil
		}
		previous = value
	}
	return Session{}, unreadable()
}

// loadAttempts bounds how often Load follows an entry that saves keep moving.
const loadAttempts = 3

func unreadable() problem.Problem {
	return loginRequired("the stored login session for the selected context cannot be read",
		"Run choreo login to establish a fresh session for this context.")
}

// The suffixes of a session's side entries. '#' is admitted by neither a
// credential reference nor a product namespace, so a side entry can never be
// mistaken for, or collide with, a session entry.
const (
	accessTokenSuffix  = "#access"
	idTokenSuffix      = "#id"
	refreshTokenSuffix = "#refresh"
	deviceSecretSuffix = "#device"
)

var sideSuffixes = []string{accessTokenSuffix, idTokenSuffix, refreshTokenSuffix, deviceSecretSuffix}

// largeValues are the session's fields that live in side entries, by suffix.
func (v *Session) largeValues() map[string]*string {
	return map[string]*string{
		accessTokenSuffix:  &v.AccessToken,
		idTokenSuffix:      &v.IDToken,
		refreshTokenSuffix: &v.RefreshToken,
		deviceSecretSuffix: &v.DeviceSecret,
	}
}

// readSideEntries fills a session's large values from the side entries of
// the generation its entry names.
func readSideEntries(name, generation string, session *Session) error {
	if generation == "" {
		// An entry an earlier shell wrote keeps the refresh token and device
		// secret inline and the two identity tokens in unmarked side entries.
		for _, suffix := range []string{accessTokenSuffix, idTokenSuffix} {
			if field := session.largeValues()[suffix]; *field == "" {
				if err := sideEntry(name+suffix, field); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, suffix := range sideSuffixes {
		if err := sideEntry(sideKey(name, suffix, generation), session.largeValues()[suffix]); err != nil {
			return err
		}
	}
	return nil
}

// sideEntry reads one side entry into field, empty when there is none.
func sideEntry(key string, field *string) error {
	value, err := secureStore.Get(Service, key)
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		*field = ""
	case err != nil:
		return keyringUnavailable(err)
	default:
		*field = value
	}
	return nil
}

// Stored reports whether any entry exists for a credential reference, without
// judging whether the entry is usable.
//
// Load cannot answer this: it reports a stale or foreign entry with the same
// auth.login_required a missing one gets, because both recover by logging in
// again. choreo doctor needs the two told apart anyway — a machine with no entry
// is the state choreo logout deliberately leaves behind, while an entry that
// exists but cannot be used is a fault — so existence is its own question,
// asked before Load judges usability.
func (s Store) Stored(ref string) (bool, error) {
	_, err := secureStore.Get(Service, s.EntryName(ref))
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, keyring.ErrNotFound):
		return false, nil
	default:
		return false, keyringUnavailable(err)
	}
}

// ProbeCredentialRef is the reserved reference Probe reads under.
//
// The key is reserved by convention, not by a pattern this package enforces:
// a credential reference of "probe" paired with a product namespace of
// "reachability" would form this same string through ProductSessionRef. That
// collision is harmless, because Probe never reads what a real session would
// have written there — it only asks the backend whether the key is known,
// and treats "not found" and "found" identically. See Probe.
const ProbeCredentialRef = "probe.reachability"

// Probe reports whether the OS secure store answers a read at all, without
// touching any identity's session.
//
// It asks for the reserved reference above, which nothing ever stores a
// session under. A "not found" answer means the backend was reached and had an
// opinion about the key, which is what "reachable" means here: there is
// nothing to probe with, only whether the backend can be asked. Any other
// error means the backend itself, not the key, could not be reached.
func (s Store) Probe() error {
	_, err := secureStore.Get(Service, ProbeCredentialRef)
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return keyringUnavailable(err)
	}
	return nil
}

// Save writes the session, replacing any previous entry.
//
// The tokens and the device secret go to side entries of their own, and the
// session entry holds the rest. macOS's secure-store tool refuses a command
// over 4096 bytes, base64-encoded, and a login session carrying three JSON web
// tokens and a device secret is far larger than that; split up, every piece
// stays under. A side entry a session no longer has a value for is removed,
// so a later read cannot resurrect a token from an earlier session.
func (s Store) Save(ref string, value Session) error {
	generation, err := newGeneration()
	if err != nil {
		return keyringUnavailable(err)
	}
	stored := entry{Session: value, Generation: generation}
	for _, field := range stored.largeValues() {
		*field = ""
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return keyringUnavailable(err)
	}
	name := s.EntryName(ref)
	current, err := s.generationOf(name)
	if err != nil {
		return err
	}
	if err := s.retireAbandoned(name, current); err != nil {
		return err
	}
	// The generation is named before its side entries are written, so a save
	// that dies before its entry leaves nothing the next save or delete
	// cannot find.
	if err := secureStore.Set(Service, name+pendingSuffix, generation); err != nil {
		return keyringUnavailable(err)
	}
	written := []string{name + pendingSuffix}
	for suffix, field := range value.largeValues() {
		if *field == "" {
			continue
		}
		key := sideKey(name, suffix, generation)
		if err := secureStore.Set(Service, key, *field); err != nil {
			discard(written)
			return keyringUnavailable(err)
		}
		written = append(written, key)
	}
	// The entry is the one write a read sees switch from the previous
	// session to this one: until it lands, the previous side entries stand.
	if err := secureStore.Set(Service, name, string(data)); err != nil {
		discard(written)
		return keyringUnavailable(err)
	}
	discard(append(s.sideKeysOf(name, current), name+pendingSuffix))
	retireLegacyEntry(ref)
	return nil
}

// pendingSuffix names the entry that holds the generation a save is writing
// until its session entry lands.
const pendingSuffix = "#pending"

// retireAbandoned removes the side entries of a save that died before its
// session entry. Until it has, the marker naming them must stay, so a store
// that cannot answer stops the save or delete before it is replaced.
func (s Store) retireAbandoned(name, current string) error {
	pending, err := secureStore.Get(Service, name+pendingSuffix)
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return nil
	case err != nil:
		return keyringUnavailable(err)
	case pending == "" || pending == current:
		return nil
	}
	for _, suffix := range sideSuffixes {
		err := secureStore.Delete(Service, sideKey(name, suffix, pending))
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return keyringUnavailable(err)
		}
	}
	return nil
}

// entry is what the session entry holds: the session without its large
// values, and the generation of the save that wrote it. That save's side
// entries are keyed by the same generation, so a later save writes its own
// beside them and replaces the entry in one write. An entry without one is an
// earlier shell's.
type entry struct {
	Session
	Generation string `json:"generation,omitempty"`
}

func newGeneration() (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func sideKey(name, suffix, generation string) string {
	return name + suffix + "." + generation
}

// generationOf is the generation the stored entry names, empty when there is
// no entry or it names none. A backend that cannot read the entry is an
// error: its side entries could not be found again once it is replaced.
func (s Store) generationOf(name string) (string, error) {
	value, err := secureStore.Get(Service, name)
	switch {
	case errors.Is(err, keyring.ErrNotFound):
		return "", nil
	case err != nil:
		return "", keyringUnavailable(err)
	}
	var stored entry
	if json.Unmarshal([]byte(value), &stored) != nil {
		return "", nil
	}
	return stored.Generation, nil
}

// sideKeysOf are every side entry an entry of that generation may own,
// with the unmarked ones an earlier shell kept.
func (s Store) sideKeysOf(name, generation string) []string {
	var keys []string
	for _, suffix := range sideSuffixes {
		keys = append(keys, name+suffix)
		if generation != "" {
			keys = append(keys, sideKey(name, suffix, generation))
		}
	}
	return keys
}

// discard removes side entries, best effort: what the caller is told is
// decided by the session entry.
func discard(keys []string) {
	for _, key := range keys {
		_ = secureStore.Delete(Service, key)
	}
}

// retireLegacyEntry removes what a shell before this one stored under the bare
// reference. No shell reads such an entry any more (see Load), so leaving it
// would keep a refresh token on the machine that nothing can reach, and
// nothing can end. Best effort: the entry this store owns has already been
// written or removed, and that is the answer the caller gets.
func retireLegacyEntry(ref string) {
	for _, suffix := range append(sideSuffixes, "") {
		_ = secureStore.Delete(Service, ref+suffix)
	}
}

// Delete removes the session for a credential reference, reporting whether
// there was one to remove.
//
// A missing entry is not an error. The caller asked for a machine with no
// session for this reference, and that is the state either way; a second logout
// would otherwise refuse for having succeeded the first time.
//
// The boolean is the only honest answer to "was a session ended", and Load
// cannot give it: a stale or foreign entry is reported by Load as
// auth.login_required exactly as a missing one is, so a caller that inferred
// existence from Load would tell a user nothing was stored while this method
// removed something.
//
// Only the shell-owned entry goes. Whether the issuer's own copy of the session
// was retracted is a separate fact the caller establishes separately, because
// nothing this store can see reveals it. See
// docs/adr/0010-best-effort-revocation-on-session-end.md.
func (s Store) Delete(ref string) (bool, error) {
	// The side entries go first and unconditionally: whether a session was
	// ended is the session entry's answer, and a side entry left behind
	// would be a token on the machine that nothing can reach any more.
	name := s.EntryName(ref)
	current, err := s.generationOf(name)
	if err != nil {
		return false, err
	}
	if err := s.retireAbandoned(name, current); err != nil {
		return false, err
	}
	for _, key := range append(s.sideKeysOf(name, current), name+pendingSuffix) {
		if err := secureStore.Delete(Service, key); err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return false, keyringUnavailable(err)
		}
	}
	retireLegacyEntry(ref)
	err = secureStore.Delete(Service, name)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, keyring.ErrNotFound):
		return false, nil
	default:
		return false, keyringUnavailable(err)
	}
}

// loginRequired reports the absence of a usable session, whatever its cause.
// Missing, stale, foreign, and lock-contended sessions all recover the same
// way, so they share one stable code.
func loginRequired(message, recovery string) problem.Problem {
	return problem.New(problem.CategoryAuthPolicy, "auth.login_required", message).
		WithRecovery(recovery)
}

// keyringUnavailable reports the secure store as unusable. The rendered
// problem leaves the backend's own error out: it may describe the user's
// desktop session in terms the shell cannot vouch for, and the recovery is the
// same regardless. It stays in the error chain for the diagnostic log.
func keyringUnavailable(backend error) error {
	return fmt.Errorf("%w: %w", problem.New(problem.CategoryAuthPolicy, "auth.keyring_unavailable",
		"the OS secure store is not available to the shell").
		WithRecovery("Enable the OS keychain or secret service for this user, then retry. "+
			"The shell does not store credentials in files."), backend)
}
