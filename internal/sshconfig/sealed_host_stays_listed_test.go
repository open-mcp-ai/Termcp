package sshconfig

import (
	"errors"
	"strings"
	"testing"

	"github.com/open-mcp-ai/termcp/internal/configstore"
)

// TestASealedHostIsStillListedWhenItsKeyIsNotLoaded pins the behaviour a user reported as
// missing: "after a restart I have to re-plug the key before I can see the locked host".
//
// THE HOST HAS TO STAY ON THE LIST. Its name is a directory, not a secret, and an entry
// the operator wrote and cannot see is worse than one they can see is shut: they cannot
// tell "the profile is gone" from "the key is not inserted", and the first reading invites
// re-creating a profile over ciphertext that is still perfectly good.
//
// THE ERROR HAS TO NAME THE HOST AND THE ACTION. Twenty hosts with one key missing is the
// normal case; "no key loaded" without a name sends the reader to the wrong row, and
// without the action it reads as a permission problem rather than as something a person
// fixes in the keychain panel.
//
// A KEY WHOSE WRAPPER THIS PROCESS CANNOT PRESENT is the shape of a restart with nobody at
// the keyboard: the keychain file is intact and its keys are listed, but nothing can be
// unwrapped until a human supplies what the wrapper needs. A passphrase key is the same
// state — the wrapper is the human — which is why this is the property to hold, not the
// mechanism that produced it.
func TestASealedHostIsStillListedWhenItsKeyIsNotLoaded(t *testing.T) {
	dir := t.TempDir()
	env := configstore.NewEnvProvider("TERMCP_SEALED_TEST_KEK")
	t.Setenv("TERMCP_SEALED_TEST_KEK", environmentConfigKEK(0x3b))

	store, err := OpenConfiguredStore(dir, env)
	if err != nil {
		t.Fatal(err)
	}
	info, _, err := store.CreateKeyWithLabel("", "", "sealed-test", env)
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	profile := "kind = \"remote\"\nhost = \"locked.example\"\nuser = \"operator\"\npassword = \"synthetic\"\n"
	if err := store.Save("locked", []byte(profile)); err != nil {
		t.Fatal(err)
	}
	var id configstore.ID
	if err := id.UnmarshalText([]byte(info.ID)); err != nil {
		t.Fatal(err)
	}
	results, err := store.EncryptProfiles([]string{"locked"}, id, "")
	if err != nil || len(results) == 0 || !results[0].OK {
		t.Fatalf("encrypt: %+v, %v", results, err)
	}
	if mode, _ := store.StorageMode("locked"); mode != StorageEncrypted {
		t.Fatalf("mode = %q, want %q", mode, StorageEncrypted)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// THE RESTART: the same directory, a process that cannot present the wrapper.
	after, err := OpenConfiguredStore(dir, configstore.NewEnvProvider("TERMCP_ABSENT_KEK"))
	if err != nil {
		t.Fatalf("the keychain file itself must still open: %v", err)
	}
	t.Cleanup(func() { _ = after.Close() })

	names, err := after.List()
	if err != nil {
		t.Fatalf("listing does not depend on a key: %v", err)
	}
	found := false
	for _, n := range names {
		if n == "locked" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the sealed host is missing from the list after a restart: %v", names)
	}

	ent, err := after.Load("locked")
	if err == nil {
		t.Fatalf("a sealed host loaded with nothing plugged in: %+v", ent)
	}
	if !errors.Is(err, configstore.ErrKeyNotLoaded) {
		t.Errorf("the reason is not 'a key is missing', so a caller cannot tell it from a broken file: %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "locked") {
		t.Errorf("the error does not name the host, with 20 rows to choose from: %q", msg)
	}
	if !strings.Contains(msg, "keychain panel") {
		t.Errorf("the error does not say what fixes it: %q", msg)
	}
	// A LISTING HAS TO RENDER THE LOCK, which needs the mode rather than the plaintext
	// fallback: answering "" here is what makes a row look like a missing file.
	if mode, err := after.StorageMode("locked"); err != nil || mode != StorageEncrypted {
		t.Errorf("StorageMode = %q, %v; want %q", mode, err, StorageEncrypted)
	}
}
