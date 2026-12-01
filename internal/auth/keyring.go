package auth

import (
	"encoding/json"
	"errors"

	"github.com/zalando/go-keyring"

	"gitlab.com/yagizkambak/glabby/internal/app"
	"gitlab.com/yagizkambak/glabby/internal/config"
)

// Keyring is the subset of an OS keyring the resolver needs.
type Keyring interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

type systemKeyring struct{}

// SystemKeyring returns a Keyring backed by the OS secret service.
func SystemKeyring() Keyring { return systemKeyring{} }

func (systemKeyring) Get(service, user string) (string, error) { return keyring.Get(service, user) }

func (systemKeyring) Set(service, user, secret string) error {
	return keyring.Set(service, user, secret)
}

func (systemKeyring) Delete(service, user string) error { return keyring.Delete(service, user) }

// Keyring layout: service "glabby", user = context name, value =
// JSON {"host": <normalised host>, "token": <token>}. The secret is bound to
// the host it was stored for, so editing a context's host (or deleting a
// context whose keyring delete failed and re-creating it elsewhere) can never
// make the token travel to another host.
//
// Why JSON in the value and not user "name@host": a mismatch must be
// detectable. With "name@host" an entry for the old host is simply never
// looked up, so the user could only be told "no token" instead of "the token
// belongs to another host", and the stale secret would stay in the keyring
// under a key nothing can enumerate or clean. With one entry per name, a host
// change overwrites or deletes it.
//
// Legacy entries (a bare token, written by old versions) carry no host. The host
// they were stored for cannot be recovered, and older set-context versions
// kept them when the host changed, so "unchanged since stored" is not
// verifiable. They are ignored (fail closed): the user runs set-token once.
type keyringEntry struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

// Why a keyring entry was refused. Both wrap into the error Token returns, so
// callers can tell them apart; neither carries any token text.
var (
	// ErrKeyringHostMismatch: the entry is bound to a different host.
	ErrKeyringHostMismatch = errors.New("the keyring token was stored for another host")
	// ErrKeyringEmpty: the entry is bound to a host but holds no token.
	ErrKeyringEmpty = errors.New("the keyring entry holds no token")
	// ErrKeyringUnbound: the entry has no host (written by an old version).
	ErrKeyringUnbound = errors.New("the keyring token was stored by an older version without a host")
)

// StoreToken saves token for context name, bound to host (normalised here).
func StoreToken(k Keyring, name, host, token string) error {
	h := config.NormalizeHost(host)
	if h == "" {
		return errors.New("context host is not usable; fix it with `config set-context`")
	}
	b, err := json.Marshal(keyringEntry{Host: h, Token: token})
	if err != nil {
		return err
	}
	return k.Set(app.Name, name, string(b))
}

// ClearResult says what ClearToken did.
type ClearResult int

// ClearToken outcomes.
const (
	ClearNothing ClearResult = iota // no entry existed
	ClearRemoved                    // an entry was deleted
	ClearKept                       // an entry bound to another host was left alone
)

// ClearToken removes the entry for context name when it is bound to host (the
// context's old host, normalised here) or has no binding. An entry bound to a
// different host belongs to someone else (e.g. another --config file that
// reuses the name) and survives. keyring.ErrNotFound means "nothing there";
// any other error means the keyring could not be reached.
func ClearToken(k Keyring, name, host string) (ClearResult, error) {
	raw, err := k.Get(app.Name, name)
	if errors.Is(err, keyring.ErrNotFound) {
		return ClearNothing, nil
	}
	if err != nil {
		return ClearNothing, err
	}
	var e keyringEntry
	if json.Unmarshal([]byte(raw), &e) == nil && e.Host != "" && e.Host != config.NormalizeHost(host) {
		return ClearKept, nil
	}
	switch err := k.Delete(app.Name, name); {
	case errors.Is(err, keyring.ErrNotFound):
		return ClearNothing, nil
	case err != nil:
		return ClearNothing, err
	}
	return ClearRemoved, nil
}

// OtherHostEntry reports whether the keyring holds a token for context name
// that is bound to a host other than host (set-token would overwrite it).
func OtherHostEntry(k Keyring, name, host string) bool {
	raw, err := k.Get(app.Name, name)
	if err != nil {
		return false
	}
	var e keyringEntry
	return json.Unmarshal([]byte(raw), &e) == nil && e.Host != "" && e.Host != config.NormalizeHost(host)
}

// keyringToken returns the token only when its binding equals host. reason is
// non-nil (one of the Err* above) when an entry exists but was refused.
func keyringToken(k Keyring, name, host string) (tok string, reason error) {
	raw, err := k.Get(app.Name, name)
	if err != nil || raw == "" {
		return "", nil //nolint:nilerr // an unreadable keyring counts as "no token"
	}
	want := config.NormalizeHost(host)
	var e keyringEntry
	if json.Unmarshal([]byte(raw), &e) != nil || e.Host == "" {
		return "", ErrKeyringUnbound
	}
	if e.Token == "" {
		return "", ErrKeyringEmpty
	}
	if want == "" || e.Host != want {
		return "", ErrKeyringHostMismatch
	}
	return e.Token, nil
}
