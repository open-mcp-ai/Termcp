package webui

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestAKeychainSetIsOneRequest pins the two set-shaped keychain routes.
//
// A restore writes back a file of many keys, a ticked delete destroys many, and a
// backup writes down the words of many — all three were one request per key. A key
// is independent of the next one, which is why the answer is per key rather than a
// status code for the set, but independence is not a reason to send N requests: the
// guards are per key on the server, so one request still refuses exactly the keys
// that must be refused.
func TestAKeychainSetIsOneRequest(t *testing.T) {
	_, _, mux := newKeychainServer(t, 0x63)

	// Two phrases and no keys: this is the restore path — the words come from a
	// backup file, not from this machine.
	phrase := func() string {
		var body struct {
			Mnemonic string `json:"mnemonic"`
		}
		rec := keychainCall(t, mux, http.MethodPost, "/api/keychain/new-mnemonic", "", http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body.Mnemonic == "" {
			t.Fatal("new-mnemonic returned no words")
		}
		return body.Mnemonic
	}
	w1, w2 := phrase(), phrase()

	// One import: the middle entry is not a phrase, and it must not stop the third
	// from landing. A restore that stopped at the first bad line would leave the
	// caller unable to tell which half arrived.
	rec := keychainCall(t, mux, http.MethodPost, "/api/keychain/import",
		`{"keys":[{"label":"one","secret":`+jsonString(w1)+`},{"label":"junk","secret":"not a phrase"},{"label":"two","secret":`+jsonString(w2)+`}]}`,
		http.StatusOK)
	var imported struct {
		Keys []struct {
			ID string `json:"id"`
		} `json:"keys"`
		Results []struct {
			Index int    `json:"index"`
			OK    bool   `json:"ok"`
			Code  string `json:"code"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &imported); err != nil {
		t.Fatal(err)
	}
	if len(imported.Results) != 3 {
		t.Fatalf("results = %d, want one per key (%s)", len(imported.Results), rec.Body.String())
	}
	if !imported.Results[0].OK || imported.Results[1].OK || !imported.Results[2].OK {
		t.Errorf("a bad entry must fail alone: %+v", imported.Results)
	}
	if imported.Results[1].Code != "key_mnemonic_invalid" {
		t.Errorf("bad phrase code = %q, want key_mnemonic_invalid", imported.Results[1].Code)
	}
	if len(imported.Keys) != 2 {
		t.Fatalf("keychain = %d keys, want the two good ones (%s)", len(imported.Keys), rec.Body.String())
	}
	// The list rides along, so a client needs no read-back after the import.
	ids := []string{imported.Keys[0].ID, imported.Keys[1].ID}

	// Both sets of words in one response: one file to write down, one no-store header.
	rec = keychainCall(t, mux, http.MethodGet, "/api/keychain/"+ids[0]+","+ids[1]+"/mnemonic", "", http.StatusOK)
	var words struct {
		Results []struct {
			ID       string `json:"id"`
			OK       bool   `json:"ok"`
			Mnemonic string `json:"mnemonic"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &words); err != nil {
		t.Fatal(err)
	}
	if len(words.Results) != 2 || !words.Results[0].OK || !words.Results[1].OK {
		t.Fatalf("export must answer both keys: %s", rec.Body.String())
	}
	if got := map[string]bool{words.Results[0].Mnemonic: true, words.Results[1].Mnemonic: true}; !got[w1] || !got[w2] {
		t.Error("the exported words must be the ones that were imported")
	}

	// One key is sealed by a host, so destroying the SET must refuse that one and
	// still destroy the other: independence is per key, in both directions.
	profile := []byte("kind = \"remote\"\nhost = \"host.example\"\nuser = \"operator\"\npassword = \"placeholder\"\n")
	keychainCall(t, mux, http.MethodPut, "/api/connections/alpha?key="+ids[1], string(profile), http.StatusNoContent)

	rec = keychainCall(t, mux, http.MethodDelete, "/api/keychain/"+ids[0]+","+ids[1],
		`{"backup_confirmed":true}`, http.StatusOK)
	var removed struct {
		Keys []struct {
			ID string `json:"id"`
		} `json:"keys"`
		Results []struct {
			ID   string `json:"id"`
			OK   bool   `json:"ok"`
			Code string `json:"code"`
		} `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &removed); err != nil {
		t.Fatal(err)
	}
	if len(removed.Results) != 2 || !removed.Results[0].OK {
		t.Fatalf("the unsealed key must go: %s", rec.Body.String())
	}
	if removed.Results[1].OK || removed.Results[1].Code != "key_in_use" {
		t.Errorf("the key that still seals a host must be refused with key_in_use: %s", rec.Body.String())
	}
	if len(removed.Keys) != 1 || removed.Keys[0].ID != ids[1] {
		t.Errorf("the refusing key must still be in the keychain: %s", rec.Body.String())
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
