# Termcp HTTP API

Base URL: `http://localhost:18765` — the port an instance serves on by default. It is
NOT a constant: the address THIS instance answers on is the one published to agents
(§1, the `term` tool description, which names the origin the request arrived on). Read
the examples below as shapes rather than as a host — an instance on another port, a
proxy name or a tunnel host is answering at its own address, not this one.

**Read this only if you are building on the transport.** If you are an agent
driving Termcp, you need one endpoint — `POST /api/term` (§15) — or the MCP
`term` tool, and the command language announces itself: `{"cmd":""}` returns the
guide, `{"cmd":"help"}` every directive, `{"cmd":"help <directive>"}` one
directive's shape and traps. Those replies are generated from the same table the
tool uses, so they match the build you are talking to; this file describes the
wire, which a command-space caller never touches.

The sections below are ordered for a reader building a client — sessions,
shells, byte cursors, the WebSocket — not for one issuing commands.

Termcp is a terminal-session platform. One port serves the same sessions to four
kinds of callers:

| Entrance | Path | Caller |
|----------|------|--------|
| Web UI | `/` + `/api.html` | Humans (browser) |
| MCP | `/sse` + `/message` or `/stream` | AI agents with an MCP client |
| REST (one entrance) | `POST /api/term` + `/api/*` | AI agents, scripts and CLI — no MCP client needed |
| REST + WebSocket | `/api/*` + `/api/ui/ws` | Scripts / programs |

This document covers the REST surface (scripting). Real-time terminal I/O goes over
the WebSocket (`/api/ui/ws`); everything else is REST.

## 1. MCP transports (AI integration)

MCP shares the same port and the same session core as REST; it is the platform's
integration surface for AI agents. Pick one transport depending on client support:

| Transport | Path | Notes |
|-----------|------|-------|
| SSE | `GET /sse` + `POST /message` | Configure only `/sse`; JSON-RPC goes over `/message` |
| Streamable HTTP | `/stream` | Single endpoint; used by Open WebUI and similar |
| Streamable HTTP, one extension | `/ext/{name}/stream` | That extension's OWN MCP server — its tools, `serverInfo` and `protocolVersion`, not termcp's `term` tool. See §14, *One extension as an MCP endpoint* |
| stdio (bridge) | local subprocess | Stdio-only clients: `termcp stdio` relays stdin/stdout to one of the two HTTP endpoints above; `termcp daemon stdio` brings the instance up first. See the README's *Option C* |

MCP tool arguments, results, and error codes are described by the tool schemas from
`tools/list`. The command language itself is self-describing (`help`, `help <directive>`, empty `cmd` for the guide), so no written directive reference is served. Browser users
can open `/api.html` (Web UI **API / MCP**) for copy-ready MCP config and the HTTP
API cheat sheet.

## 2. Agent-facing documents (HTTP)

The instance serves its own documentation on the same origin, so agents and scripts
can learn the API without MCP and without version drift:

| Document | Path | When to use it |
|----------|------|----------------|
| HTTP API reference (this file) | `/api.md` | You drive Termcp over HTTP yourself (REST/WebSocket): endpoints, bodies, output-cursor semantics |

This is the only document the instance serves, and it covers the *transport*
layer — endpoints, bodies, cursors, auth. The **command language** is not
documented here on purpose: it is self-describing. An empty `cmd` returns the
guide, `{"cmd":"help"}` returns the whole directive table, and
`{"cmd":"help <directive>"}` returns one directive's shape and traps — all
generated from the same table the MCP tool uses, so they cannot drift from the
build that serves them. The same is true of the extension layer: `help ext`
carries what a pinned, capability-trimmed session is and how to drive one.

A written tutorial would be a second description of the protocol, and the one
thing a second description reliably does is drift.

MCP clients do **not** get this file as an MCP resource: the server publishes one
tool whose command line describes itself, so a model driving termcp over MCP has no
reason to read the REST endpoint table — it sends `help`, not `GET /api/sessions`.
The `learn-api` prompt is still published, and it points an agent at this URL when
the task really is to script against REST.

The instance's own address is published to agents, so one can tell a human where to look
(watch live output, type a secret, approve a reviewed command) instead of naming a page
they would have to find themselves. It rides on the `term` tool description in
`tools/list` — the one channel guaranteed to reach the model, since a client that drops
the tool listing cannot call any tool at all. It is deliberately **not** in the
`initialize` instructions (optional in MCP, routinely discarded, and a per-request value
baked into a fixed rule set would be a second source of truth) and not a resource
(`termcp://…` is the [locator scheme](#5-resource-locators-termcp), so a
`termcp://instance` would parse as an SSH entry named `instance`).

The origin is the one the **request** arrived on — the host the client dialed (or
`X-Forwarded-Host`, when a proxy rewrote `Host`), with the scheme taken from TLS or
`X-Forwarded-Proto` — so the client that dialed a LAN IP, a proxy name, or a tunnel host
is told exactly the address it reached, and a human on that same path can open it. It is
resolved per request, so one instance can serve several addresses at once, and every
published address follows it: the `term` tool description and the `learn-api` prompt
both name the caller's own address.
A proxy must
keep `Host` (or set `X-Forwarded-Host`); one that rewrites it to an internal upstream
name makes the published address unusable, since termcp has no self-origin override.
The one fallback is a request that names no host at all (HTTP/1.0 without `Host`), which
is handed the discovered bind address instead.

## 3. Authentication (optional, off by default)

With `--auth-token` / `--auth-hash` (or `TERMCP_AUTH_TOKEN` / `TERMCP_AUTH_HASH`),
**every** HTTP surface requires credentials: Web UI, REST, MCP SSE, `/stream`, and
the WebSocket. One shared `internal/auth` middleware guards the whole mux. Missing or
wrong credentials return `401 Unauthorized` with `WWW-Authenticate: Basic` (browsers
show their native login prompt).

A valid token is not the only gate. A session created by an **extension** carries a
capability whitelist (`allow` / `paths`), and it is enforced on this surface too — a
call outside it answers `403` with `{"error_code":"forbidden", ...}` instead of
performing the work. The list names **capabilities** (`shell.input`, `file.read`, …),
which is the one vocabulary every surface shares: the MCP `term` entry, the
specialised MCP tools, REST and the WebSocket all resolve a request to a capability
and ask the same table, so an operation is admitted identically whichever transport
carries it; a route that mirrors a gated capability is gated with it. Old manifests
that list tool names (`shell_input`, `file_read`) still work — the names are
translated at load. There is no point retrying: `ext get` reads what the template
permits, or ask the operator to widen it.

| Caller | Credentials |
|--------|-------------|
| REST / MCP / curl | `Authorization: Bearer <token>` |
| Browser (Web UI) | Native Basic prompt — username is ignored, **password = token** |
| Browser WebSocket (`/api/ui/ws`) | The `termcp_token` cookie set after a successful Basic prompt is sent automatically on same-origin handshakes |

```bash
# Generate a salted SHA-256 hash (no echo in the terminal, no shell history)
termcp --gen-auth-hash

# Two equivalent ways to call REST
curl -u :<token> http://127.0.0.1:18765/api/sessions
curl -H "Authorization: Bearer <token>" http://127.0.0.1:18765/api/sessions
```

Constraints:

- `--auth-token` and `--auth-hash` are mutually exclusive; the flag wins over the
  environment variable for the same setting.
- Binding a non-loopback address (`0.0.0.0`, a LAN IP, …) without auth **refuses to
  start**.
- `--disable-auth` (or `TERMCP_DISABLE_AUTH_TOKEN=1`) lifts that requirement on
  purpose, for loopback-only setups where the token protects nothing (demo
  recordings, single-user workstations). Combining it with a token or hash is a
  startup error, and the env var only accepts `1`/`true`/`yes`/`on` — `=0` means
  "not set" rather than "open the server".
- A **hash-configured** server also accepts the hash string itself as the
  credential (`Authorization: Bearer sha256-<salt>-<digest>`), so tooling that
  kept only the hash — `termcp daemon` management, `termcp stdio` — can
  still authenticate. The hash then doubles as a secret.
- Tokens are never logged and must not go into URLs (query strings) — use headers.
- Public exception: the documentation endpoint `/api.md`
  (GET/HEAD only, no data inside) are served **without** credentials, so agents
  and scripts can fetch the docs before they have a token. All other surfaces
  require the token.

---

## 4. Connection profiles

### `GET /api/connections`

Lists summaries of all connection profiles.

```
Response 200:
{
  "connections": [
    { "name": "pi", "kind": "remote", "host": "192.168.1.100", "user": "pi", "port": 22, "default_approval": false }
  ]
}
```

`default_approval` is the profile's **review default**: with it on, every
session created from this profile starts with review mode enabled, so each AI
write waits for a human decision before any byte reaches the shell. It is a
property of the connection rather than of one session because the decision is
about the host — a production box is the reason to want every write reviewed,
and remembering to flip the switch after each launch is the step that gets
forgotten. Set it in the connection editor's checkbox or as
`default_approval = true` in the profile's TOML.

`temporary: true` marks a remote profile held only in process memory. It remains
available to REST, MCP, and the Web UI until termcp exits. It is never written
under `ssh_configs/`.

### `GET /api/connections/{name}`

Returns the raw TOML of one connection profile.

### `PUT /api/connections/{name}`

Creates or updates a connection profile. Body is TOML. Add
`?temporary=true` to keep a remote profile only in memory, or
`?temporary=false` to persist it. When omitted, an existing profile keeps its
current storage mode; a new profile is persisted. The built-in `internal`
profile cannot be temporary.

```
Response: 204 No Content
```

### `DELETE /api/connections/{name}`

Deletes a connection profile. Running sessions are untouched: a session owns
its already-open connection, so only future dials lose the profile.

```
Response: 204 No Content
```

`{name}` may be a comma-separated batch (`a,b,c`) — profile names cannot
contain a comma, so the split is unambiguous. Every entry is deleted
independently and the response is `200` with a per-name `results` array instead
of `204`; one bad entry does not stop the rest. The codes mirror the session
routes: `reserved_profile` names the built-in `internal` profile, and
`connection_not_found` means the profile was already gone (treat as cleared).

### `GET /api/connections/batch`

Downloads all remote profiles as one TOML file, including temporary profiles.
The built-in `internal` profile is excluded. The file contains credentials, so
handle it as a secret.

`?names=a,b` filters the download to exactly those profiles; a name that no
longer resolves is skipped rather than failing the file. Naming `internal` in
`names` is refused with `400` — export of the built-in profile does not exist.

**Password-protected export.** Send `X-Termcp-Password: <password>` and the
response is sealed with it instead of being plain TOML: `Content-Type:
application/x-termcp-encrypted`, filename `termcp-connections.enc`. The file is
an envelope (`TERMCP-ENC 1` header, then base64 of salt ‖ nonce ‖
AES-256-GCM ciphertext, 64-column wrapped) so it survives mail and chat, and it
is recognisable as encrypted — an operator who tries to import it without the
password is told to supply one instead of seeing a TOML parse error. The key is
PBKDF2-HMAC-SHA256 at 600 000 iterations; nothing in the file is readable
without the password.

A header rather than a query parameter: a URL lands in shell history, proxy logs
and browser history, so a password in one is leaked by the same act that used it.
No header = the plain TOML export this route has always produced.

This is export/import protection only. It is **not** at-rest encryption of the
stored configuration: that is a separate problem (OS keychain, container
fallback, invisible to the user).

### `POST /api/connections/batch?temporary=false`

Imports a TOML file. Send its bytes as the request body (`Content-Type:
application/toml`). Set `temporary=true` to keep **all** imported profiles only
in memory. The upload limit is 16 MiB. Existing names, case-insensitive
duplicates, and the reserved `internal` name receive a unique `-2`, `-3`, …
suffix; existing profiles are never overwritten. Invalid profiles reject the
whole import before any profile is added.

An **encrypted** export imports the same way, with the password in
`X-Termcp-Password`. Missing password → `401` naming the header; wrong password
or a modified file → `400` (the two are indistinguishable by design — GCM
authenticates, it does not identify). A plain TOML document needs no password
and keeps working, so old exports stay importable.

The format is the same for import and
export:

```toml
[[connections]]
name = "host-one"
kind = "remote"
host = "host-one.example"
user = "tester"
password = "placeholder"

[[connections]]
name = "host-two"
kind = "remote"
host = "host-two.example"
user = "tester"
password = "placeholder"
```

Response: `201 { "imported": 2, "renamed": [{ "from": "host-one", "to": "host-one-2" }] }`
when a name is changed; `renamed` is omitted when no names change. The Web UI
passes the file to this endpoint unchanged; parsing and validation happen on
the server.

### `POST /api/connections/test`

Backend of the Web UI's "test connection" button: validates connectivity over the
full dial path (SOCKS5 proxy → bastion jump → target host) including opening an exec
channel. **Nothing is kept after a successful test.** Body is TOML (same as `PUT`).
`internal`-kind profiles skip dialing and return `{ "ok": true }` directly.

```
Request: TOML body

Response 200:
{ "ok": true, "duration_ms": 123 }
{ "ok": false, "duration_ms": 123, "error": "<failure reason + diagnostic hint>" }
```

---

### Configuration at rest

`GET /api/config-storage` reports whether a keychain exists, whether new profiles
will be encrypted, whether addresses are masked, how much of the keychain is
loaded, and each listed host's `mode`, key, and two-layer state. There is no
index: the hosts are the directories under `ssh_configs/`, and a host's key is the
`keyID` in its own envelope header:

```json
{
  "initialized": true,
  "encrypt_new": true,
  "masked": false,
  "keys": 2,
  "keys_plugged": 1,
  "system_available": true,
  "error_code": "",
  "legacy_encryption_artifacts": false,
  "hosts": [
    {"name": "internal", "mode": "builtin", "activated": false, "passphrase": false, "orphaned": false},
    {"name": "prod", "mode": "plaintext", "activated": false, "passphrase": false, "orphaned": false},
    {"name": "staging", "mode": "encrypted", "key_id": "89abcdef…", "activated": true, "passphrase": true, "orphaned": false}
  ]
}
```

No field names a "default" key, because none exists: nothing in the keychain
decides which key a new host gets, and a request that omits the key id is refused
(`400 key_required`) unless exactly one key is loaded.

Two independent switches decide whether a host can be read:

| switch | states | survives a restart |
| --- | --- | --- |
| the key | loaded / released | yes — the `plugged` bit in `config.keys` |
| the host | activated / inactive | only for a key without a passphrase (catalog boolean) |

The switches are an AND. A loaded key unwraps the host's DEK; the host's
activation key is the other half of the body key. Neither half alone opens
anything: with only the key you cannot derive the body key, and with only the
passphrase you cannot unwrap the DEK.

Opening the Web UI or reading status never creates a keychain. Whether a profile
is encrypted is a property of that profile, not a global setting:
`PUT /api/connections/<name>` takes `?encrypt=true|false` alongside `?temporary=`,
and `?key=<id>` to name the key that seals it. There is no implicit choice: with
more than one key in the keychain an encrypted save that names none is refused with
`404 key_unknown`. `true` writes the profile into the encrypted catalog and `false`
restores it to plaintext, so the connection form's own checkbox decides the mode.
Ciphertext generations live at `ssh_configs/<profile>/<generation>.enc`, and a host
whose key carries a passphrase has a `<generation>.adk` beside it.

`PUT /api/config-storage/mask` with `{"masked":true|false}` flips the global mask.
Masking changes serialization only, and the same answer reaches every surface that
prints an address: `GET /api/connections` and the MCP `ls host` / `get host`
results print a fixed-width dots string instead of the address, the user name and
the port, and `GET /api/connections?reveal=true` prints the real ones.

All three parts go, the port included. Leaving `:2222` in place would narrow down
which machine this is through the one field the mask did not cover, so a masked row
is `{"host":"••••••","user":"••••••","port":0,"masked":true}`. The `masked` flag is
what distinguishes "hidden" from "no port written down" — both legitimately report
zero. Storage, dialing and validation are untouched, and the mask works with no
keychain at all: it hides what the page prints, which is not a property of
encryption.

### The keychain

`keys/config.keys` is a keychain: an array of keys, and each key has exactly **one
root** — the 24 words a person wrote down.

```text
{"version":2,"store_id":…,"masked":false,
 "keys":[{"id":…,"plugged":true,"passphrase":true,
          "slots":[{"provider":"dpapi",…},{"provider":"env",…}]}]}
```

A slot seals **those words** under one provider's key-encryption key. The slots are
several ways to open the same secret, not several secrets: this machine's credential
store, a mounted KEK file, an environment variable. The Main Key is derived from the
words, so exporting the phrase and using this machine are strictly the same ability
— which is what makes exporting mean something.

There is no `mnemonic` slot and no `password` slot any more. A phrase used as a
wrapper would seal the Main Key under a key derived from the very words that
determine it; a password-derived Main Key was a different model, and a keychain file
that still names `password` is refused as an unsupported format.

Inserting a key is silent: the words are already in the slots, so nothing is typed.
A key none of this machine's providers can open is **FAILED** — the file is intact
and re-importing the words is the way back.

```text
GET    /api/keychain                        → {"keys":[…]}
POST   /api/keychain                        {"label":"…"}                     add a key, phrase generated
POST   /api/keychain/import                 {"keys":[{label,secret}…]}         add a whole backup
                                            {"secret":"word word …"}          adopt written-down words
                                            {"passphrase":"…"}                mark the key as one whose hosts need it
                                            `label` is REQUIRED; without one the
                                            request is 400 key_label_invalid
DELETE /api/keychain/{id}                   {"backup_confirmed":true}         delete a key
POST   /api/keychain/{id}/plug              {"passphrase":"…"}                load it (unseal the
                                            words into memory) and activate every
                                            host it seals — one step, one answer.
                                            The passphrase is required when the key
                                            has one; an empty body loads only.
POST   /api/keychain/{id}/unplug            remove it
POST   /api/keychain/{id}/rename            {"label":"…"}                     rename it
POST   /api/keychain/{id}/rotate            {"passphrase":"…"} → {"keys":[…],"mnemonic":"…"}
POST   /api/keychain/{id}/passphrase        {"old":"…","new":"…"} → {"keys":[…]}
                                            (same words, same id, same address; every
                                             host it seals is re-sealed under `new`)
                                            new words; hosts handed over
POST   /api/keychain/new-mnemonic         → {"mnemonic":"word word …"}
                                            fresh words only; creates nothing
GET    /api/keychain/{id}/mnemonic          → {"mnemonic":"word word …"}
POST   /api/config-storage/discard-keychain discard an unreadable key file
```

Each key is reported as:

```json
{"id":"0123456789abcdef0123456789abcdef","catalog":true,"plugged":true,
 "auto":true,"passphrase":true,"hosts":3}
```

- `plugged` — its Main Key is in memory right now.
- `auto` — the words are sealed into a wrapper this machine can open by itself
  (its credential store, a mounted KEK file, an environment variable), so a
  `plugged` key comes back on the next start with nothing typed. Each key carries
  its **own** wrappers: no key wraps another, and there is no master key.
- `passphrase` — this key's hosts need a passphrase to activate. The passphrase
  itself is never stored.
- `hosts` — how many profiles it seals, so deleting it can say what it would strand.

The list is readable with nothing loaded: the panel has to render the rows before
anyone can load one. `POST /api/keychain` is also how encryption is switched on
from scratch — the first key and the first keychain are the same object — and it
sets `encrypt_new=true`.

Guards the endpoints enforce:

- Deleting without `"backup_confirmed":true` → `409 key_backup_required`. Deleting a
  key destroys its slots, so the words on paper become the only copy.
- Deleting a key that still seals hosts → `409 key_in_use`.
- Removing a key's last wrapper → `409 key_last_wrapper`.
- A secret that is not valid BIP39 → `400 key_mnemonic_invalid`, before any KDF runs.
- An id that is not in this keychain → `404 key_unknown`.

Two routes take a **set** — both are one request for the whole thing, answering a
per-id `results` array, because a key is independent and its guards are per key:

- `POST /api/keychain/import` adopts a whole backup. Every entry is added on its
  own, so a phrase that does not parse (or a label the store refuses) does not stop
  the entries after it — a restore that stopped at the first bad line would leave
  the caller unable to tell which half landed. Each result carries
  `{"index":N,"ok":true,"label":…}` or `{"index":N,"ok":false,"code":…,"error":…}`,
  and the response also carries the keychain list, so a client needs no read-back.
  There is no `mnemonic` in it: an import restores words that already exist.
- `DELETE /api/keychain/{id}` with a comma-separated batch (`a,b,c`) destroys each
  independent of the others. Refusing one (still sealing hosts, words not confirmed,
  it owns the index) leaves the rest done, and each row says which it was. The
  response carries `results` beside the keychain list. A single id keeps the
  original contract.

`GET /api/keychain/{id}/mnemonic` also takes the comma-separated batch, for the
backup: one request writes down the words of every inserted key as one response
with one `Cache-Control: no-store`, instead of N responses each carrying one phrase.
It answers `{"results":[{"id":…,"ok":true,"mnemonic":"…"}]}`.

Deleting the last key **turns encryption off** when nothing is sealed by it: the
keychain file is removed, the store keeps its plaintext profiles, and later saves
are plaintext. A key still sealing hosts is refused (`409 key_in_use`), because
deleting it would make those profiles unreadable forever.

A generated phrase is returned **once**, in the response body as `"mnemonic"`.
A key has a **name**, and a name is **required**. It is stored in clear beside the
plugged bit — the keychain file has to be readable while nothing is loaded, so you
can tell the keys apart before any of them is in memory — which also means a name is
not a secret. Create and rename both take one, and an empty or whitespace-only one
is `400 key_label_invalid`: a nameless row is one you cannot tell from the next one,
in a list whose whole job is telling keys apart. The only key that gets a name
without being asked is the one a store is born with, which is called `default` and
can be renamed like any other.

`POST /api/keychain/{id}/passphrase` changes a key's second layer and nothing else:
same 24 words, same id, same sharing address. It is not a field edit — a host's body
key is HKDF(DEK ‖ activation key), and the activation key comes from the passphrase and
that host's own salt — so every host sealed by the key is re-sealed with a new salt
and a new `.adk`. Both passphrases are supplied in one request: the old one proves the
caller can open the hosts, the new one is what they will be sealed with. A wrong old
passphrase is refused before anything is written, and an empty `new` removes the
second layer (the hosts fall back to the keychain boolean, i.e. an `active` marker).
`/rotate` is the other way to change a passphrase: it changes the words too and hands
the hosts over to the new key.

`POST /api/keychain/{id}/rotate` gives a key new words. The optional `passphrase`
is the second layer the NEW key carries; leaving it out produces a key with none,
which is a decision the caller states rather than one that happens to them — the
first version of this endpoint dropped the passphrase silently, and a security
property changed as a side effect of an unrelated action.

Rotation is three operations, not a re-encryption: a second key is created with the new phrase and the same name,
every object is handed over one at a time (only the wrapper holding the DEK moves —
the body ciphertext is untouched, so nothing is decrypted), and the old key is
deleted, which the store refuses until it seals nothing. A crash at any point leaves
both keys present with every object readable by exactly one of them, which is a
state the panel shows rather than a state that needs repairing.

`GET /api/keychain/{id}/mnemonic` returns it again on request: this machine already
holds the slot, so it asks for no passphrase.

Inserting a key, activating a host and exporting the words are **human actions**. A
request that identifies itself as an agent (`X-Termcp-Role: agent`) is refused with
`403 forbidden` on those routes. Every key operation answers `Cache-Control: no-store`.

### A host that cannot be read

Nothing fails closed at startup. A store whose keys need a passphrase, or whose keys
were never loaded, opens with nothing readable, lists every host, and answers the
profile reads it cannot serve with a code — not prose, so each surface can say it in
its own language:

| state | answer |
| --- | --- |
| the key that seals it is not loaded | `409 key_locked` |
| the key is loaded, the host is not activated | `409 host_not_activated` |
| its key was deleted | `409 config_encryption_orphaned` |

The first two are recoverable and are different actions: load the key, or activate
the host. The third is permanent — no key will ever open it, and the panel's advice
is to delete and recreate the profile.

Writing while a host is inactive is refused rather than falling back to plaintext,
and a save that would silently drop a host's second layer (re-saving a
passphrase-bearing host without its activation key in memory) fails with
`409 passphrase_required` instead of writing a body nobody could open.

### Activating and deactivating hosts

```text
POST /api/config-storage/activate    {"names":["a","b","c"],
                                      "passphrases":{"<key id>":"…","<key id>":"…"}}
POST /api/config-storage/deactivate  {"names":["a","b"]}
```

**A passphrase is given per key, not per host.** A selection of 5 hosts under 2
passphrase-bearing keys needs 2 passphrases and one request: the panel groups the
selection by `key_id` and renders one box per key, labelled with that key's short id
and its host count. Each host under one key has its own 16-byte Argon2id salt, so one
passphrase derives N different activation keys for N hosts.

The batch is all-or-nothing:

1. Every host is decided first. A host whose key is not loaded refuses the whole
   batch, and nothing changes.
2. Every passphrase-bearing key in the selection must be supplied. A missing one
   refuses the batch with `409 passphrase_required`, listing the keys by short id.
   Extra entries for keys that are not in the selection are ignored.
3. Each host's activation key is derived from its own salt.
4. A wrong passphrase refuses the batch with `400 passphrase_incorrect`, naming the
   **key** — never a host, because one passphrase belongs to a whole key.

A key without a passphrase needs nothing for its hosts: activation for those is the
authenticated catalog boolean, and a mixed selection is allowed.

Deactivating drops the in-memory activation key (or clears the boolean) and touches
no ciphertext: the body key is computed per read, so there is nothing to rewrite.
Deactivating does not change whether the key is loaded, and loading a key does
not activate its hosts.

Restart behaviour follows from the two switches being independent: a key whose
`plugged` bit is set comes back loaded, hosts whose key has no passphrase come back
activated from the catalog boolean, and hosts whose key has a passphrase come back
**inactive** — the activation key was never on disk, so the passphrase has to be
typed again.

Releasing a key never asks for anything: the words leave memory and the passphrase
plays no part in that direction. Loading one asks for its passphrase exactly when the
key carries one, and that single answer does both layers — the words go into memory
and every host the key seals is activated. A wrong passphrase rolls the load back, so
the panel never shows a key that is "loaded" while nothing it seals can be read.

### The two switches on a host card

A host card carries two controls, and they answer different questions:

| control | question | passphrase |
| --- | --- | --- |
| the padlock in the title row | is this host stored as ciphertext or as plaintext TOML? | never |
| the caption on the protocol row | can this host be read right now? | only when its key has one |

The padlock is storage mode, and it is a toggle: 已加锁 (ciphertext) ↔ 未加锁
(plaintext), each direction confirmed, neither direction asking for a passphrase —
it only changes the form the bytes are kept in.

The caption has three states in one slot, and its press moves the host to the other
side of the one it is in:

| caption | press |
| --- | --- |
| 钥匙未载入 | load that key (and activate this host) |
| 未激活 | activate this host |
| 已激活 | deactivate this host |

Only the first two replace the address line: a host that cannot be read has no address
to show, while an activated host keeps its address and wears the state beside it.
Deactivating drops the in-memory activation key and touches no ciphertext, so the
press is reversible and needs nothing from the person.

### Sharing one host with another person

A profile can be handed to somebody else as a single block of text, so it travels
through whatever chat the two people already use. The address a host is sent to
belongs to a **key**, not to the store: each key derives its own stable X25519
identity from its own Main Key, so a keychain with ten keys has ten addresses.
Nothing new is stored — an address is a function of a key that already exists — and
a key has to be loaded to answer at its address, which is the same rule the rest
of the panel follows.

That granularity is the point. The sender picks the address, and the address picks
the key: a host sealed to key A's address is saved under key A, and one sealed to
key B's is saved under key B. The receiving side is never asked which key to use,
because asking would be a second decision about something the sender already
decided.

- `GET /api/share/identity?key=<key id>` returns `{"public_key": "..."}` — that
  key's public half. `key` is required: there is no such thing as "the" address of
  a keychain, and defaulting to one would silently pick where a stranger's host
  lands. The keychain list carries the same value as `public_key` on each key, so
  the panel does not make a request per row; it is absent while the key is not
  loaded, because an address is derived from a Main Key and a key that is not in
  memory cannot answer at one.
- `POST /api/share/export` takes `{"name": "...", "recipient": "<their public key>"}`
  and answers `{"blob": "termcp-host-v1:..."}`. The profile is sealed to the
  recipient with an ephemeral X25519 exchange; the sender cannot open the result.
- `POST /api/share/import` takes `{"blob": "..."}` and answers `{"name": "..."}`
  with the name it was saved under, suffixed when the sender's name is taken. The
  profile is validated like any other paste before it lands.

The blob authenticates its contents, not its author: anyone holding the public key
can seal a profile to it, so an imported host is untrusted input until its recipient
decides otherwise. The name travels inside the authenticated envelope, so a blob
cannot be relabelled to overwrite a different profile on the way in.

Import tries the keys this store is currently holding and saves under whichever one
opens the blob; a blob addressed to a key that is not loaded answers
`share_wrong_key`, because an address nobody is holding cannot be answered.
Rotating a key's words gives it a new address, so shares made to the old one stop
opening — that is what rotation means.

There is no index file. Each profile is its own directory under `ssh_configs/`,
the directory name is the profile name, and a directory holding exactly one `.enc`
is one committed generation. Two `.enc` files in one directory is damage (a save
that died between the write and the cleanup), reported as an ambiguity rather than
resolved by picking the newest. A profile is one independent envelope:

```text
random DEK encrypts the TOML
Main Key encrypts the DEK into an EDK
the current Main Key ID, wrap nonce, and EDK are stored with the body ciphertext
```

`POST /api/keychain/new-mnemonic` hands out a phrase **without creating anything**.
The panel's create form asks for one when the person presses Generate: the words are
a field they can read, keep, or replace with ones they already wrote down, and Save is
what makes a key. Before this the only way to get words was to create a key, which is
how a key could be born with no name.

`POST /api/config-storage/encrypt` takes
`{"names":["prod","staging"],"key":"<id>","passphrase":"…"}` and
`POST /api/config-storage/restore` takes `{"names":["prod","staging"]}`; both report
one result per requested host. `key` may also be given as `?key=<id>`. Encryption
commits all selected ciphertext objects and the catalog before removing their
plaintext `config.toml` files — and, for a key that carries a passphrase, writes each
host's `.adk` and leaves the hosts active, because the person creating them is
present (that passphrase is the "type it once while setting up" moment). A missing
passphrase for such a key answers `409 passphrase_required`, and one that does not
open a host the key already seals answers `400 passphrase_incorrect` — the seal
proves the passphrase first. A key keeps no verifier of its own, because a stored one
would be an offline oracle for guessing; the hosts it seals are the verifier, each
with its own salt. A key that seals nothing yet has nothing to compare against, and
that first sealing defines the passphrase. Without this check a typo was not a
refusal but a silent redefinition: the new host answered to the typo while its
siblings stayed sealed to the real passphrase. Restore writes an atomic
plaintext file first, then removes the encrypted catalog entry, and needs an active
host: an inactive or orphaned one cannot be read, so it cannot be restored. Temporary
profiles cannot be converted. These routes use the instance's existing HTTP
authentication.

Encrypting a host that is **already** sealed means "move it to this key": the
plaintext is read into memory (which needs the old key loaded and the host
activated), validated, and written again under the named key. Reading first is the
point — it proves the existing ciphertext still opens before the only surviving copy
is replaced, and a host that cannot be read answers `not_activated` or
`key_not_loaded` per host rather than failing the batch. Asking for the key a host is
already under is a no-op that reports `already_encrypted`.

### When no key can be loaded

If the keychain parses but none of this machine's providers can open it, the server
keeps running: status reports `initialized:true`, `keys_plugged:0`, and an
`error_code`:

- `key_provider_unavailable`: no system or ENV provider secret exists at all.
- `keyring_authentication_failed`: the credential this machine presents cannot
  authenticate the keychain (a wrong KEK, for instance).
- `keyring_missing`: the keychain file is gone or does not parse while the catalog
  it sealed is still there — damaged state, and the encrypted profiles are
  permanently unreadable.

Reads and writes of encrypted profiles fail with `409 key_locked` until the key is
loaded; plaintext profiles keep working, and the host list still succeeds.
A keychain that does not parse is a different fault from one this machine cannot
open, and only the first may be replaced. `POST /api/keychain` over an unparseable
file discards it and starts a new keychain — unless profiles are still sealed, in
which case it answers `409` and nothing is written.

That implicit replacement has an explicit form: `POST /api/config-storage/discard-keychain`
throws the unreadable file away and leaves an uninitialized store, which is what a
panel needs when the human wants to start over without also creating a key in the
same breath. It answers `409 keychain_readable` for a file that reads fine (deleting
keys you can still read is `DELETE /api/keychain/{id}`, with its own guards) and
`409 keychain_seals_hosts` while any ciphertext depends on it. A keychain that parses but whose
keys none of this machine's providers can open is not damaged at all: it is waiting
for the words, and adding a key would leave the file's own keys unreachable while
their hosts stayed sealed. So that case refuses, and the words are the way back.

Inserting needs nothing typed: a key whose words are held by this machine's
credential store comes back on every start, because `plugged` is a persisted bit, not
a memory state that a human re-creates.

Set `TERMCP_CONFIG_KEK` to the canonical Base64 encoding of 32 random bytes to mount
a KEK from the environment instead. It is a key-encryption key that seals the words
for startup, not the words themselves. Without a working provider the service starts
with nothing loaded, and a host's passphrase is what a person has to type — the
words live on paper, not in the workflow.

---

## 5. Resource locators (termcp://)

A locator names a Termcp object in one string. The Web UI's copy buttons emit
them (entry cards, session cards, shell tabs) so a user can paste "open this"
into a chat, an issue, or a script. MCP tools accept locators anywhere an id or
profile name is expected; over plain HTTP, resolve them first with
`GET /api/resolve`.

The two surfaces expose locators differently, and the difference is deliberate:

- **MCP** — every tool that takes `session_id`, `shell_id` or `ssh_config`
  accepts a locator for it. A `session_id` argument also accepts a shell id (a
  shell names its container), and a `shell_id` argument also accepts a session id
  (the primary channel). Responses always carry the **resolved** ids, never the
  locator that was passed in, so the values can be pasted straight back into the
  next call.
- **HTTP** — path and query parameters are plain ids; a locator is turned into
  ids by `GET /api/resolve` first. This is not a convenience gap: a locator
  contains `#` and `:` and cannot survive a URL path, so accepting one there
  would only work for the encodings that happen to be unambiguous. Write tools
  named in an `ssh_config` body field do accept an entry locator
  (`termcp://<entry>`), because that field is a JSON body value rather than a
  path segment.

Both surfaces resolve through the same code (`term/locator` for syntax,
`internal/session` for shell lookup), so a locator cannot mean one thing in a
chat and another in curl.

| Locator | Names | Resolves to |
|---------|-------|-------------|
| `termcp://<entry>` | a connection profile (ssh_config), e.g. `termcp://rock64` | `ssh_config` name |
| `termcp://#<session>` | a session | `session_id` |
| `termcp://#<session>:<N>` | shell channel N of that session | `session_id` + `shell_id` |

A bare name with no scheme and no `#` (including `session-<id>`) is **not** a
locator: connection profile names and session ids share that namespace, so a
profile may legitimately be called `session-foo` and must keep resolving. Only an
explicit session address is recognised as one — `#<id>`, `termcp://#<id>`, or
`termcp://<entry>#<id>` — and the `session-` prefix is stripped there (so
`#session-foo` means session `foo`).

The shell index is the channel's number inside its session: 1-based, assigned
when the channel is created, and **never renumbered or reused** — closing an
earlier channel does not change it, so a locator you copied keeps naming the same
channel (and a number whose channel is gone resolves to nothing rather than to a
neighbour). It matches the `shell-1`/`shell-2` tab labels; without `:N` the
primary (first) shell is meant. The long form
`termcp://<entry>#<session>` is accepted for back-compat, but the entry prefix is
ignored — session ids are unique, profile names are not. `termcp://shells/<id>`
is a notification broadcast URI, not a locator.

### `GET /api/resolve?url=<locator>`

Turns a locator into concrete ids. The response is one object whose `kind` tells
you what you got; only the relevant fields are set.

```
Request:
  GET /api/resolve?url=termcp://rock64
  GET /api/resolve?url=termcp://%23abc123
  GET /api/resolve?url=termcp://%23abc123:2

Response 200 (entry — "open termcp://rock64" means connect to that profile):
{ "kind": "entry", "entry": "rock64", "ssh_config": "rock64" }

Response 200 (session):
{ "kind": "session", "session_id": "abc123", "name": "rock64", "status": "running" }

Response 200 (closed / DEAD session — read-only):
{ "kind": "session", "session_id": "abc123", "name": "old-box", "status": "exited" }

Response 200 (shell channel):
{ "kind": "shell", "session_id": "abc123", "shell_id": "def456", "index": 2, "name": "shell-2", "status": "running" }
```

`index` is the channel's number inside the session and is the same value the
locator carries. It is stable for the channel's whole life, so resolving a copied
`termcp://#<session>:2` after other channels were closed still returns the same
`shell_id`; a locator for a closed channel is a `404`, never a different shell.

Then use the ids with the ordinary endpoints: an `entry` becomes
`POST /api/sessions` with that `ssh_config`; a `session_id` drives output,
files and forwards; a `shell_id` drives input/key/resize/output-range.

Errors: `400` malformed locator, `404` unknown profile / session / shell index
out of range, `409` shell locator on a closed session (read it with the
session-level `output-range` instead).

## 6. Session

**Timestamps.** Every timestamp in every response (and on disk) is **Unix
milliseconds as a number** — `created_at`, `updated_at`, `mod_time`, and the
`time` field of a transcript span. There are no locale or RFC3339 strings on the
wire: the unit is always ms, and formatting for display is the client's job.

**Concept:** a Session is an SSH connection container holding 0..N shells and 0..N
forwards. Shell IDs are separate from the session ID; the first shell has its own ID.

### `GET /api/sessions`

Lists every session in the registry: running ones plus closed (DEAD) read-only tiles
(the tile keeps its retained output readable).

```
Response 200:
{
  "sessions": [
    { "id": "abc123", "name": "pi", "status": "running",
      "rows": 24, "cols": 80, "ssh_endpoint": "remote", "created_at": 1758499200123 }
  ]
}
```

A session record also carries `ssh_config` (the profile it was created from), a
non-secret label added for host attribution. It is separate from `name` because
the display name is user-editable: the NetHub reads it to decide which host a
session belongs to, so a renamed session keeps its lamp.

`status` is `running`, `exited` or `error` for a session that has connected.
`awaiting_auth` is the fourth value and only `POST /api/sessions` produces it, when
the profile declares `keyboard_interactive = true`: the handshake is parked on a
question and the session has no channel until somebody answers (see that route).

A record may also carry `namespace` (absent on ordinary sessions). It marks a
session a subsystem owns rather than one a caller asked for: the extension layer
keeps one connection per host and serves its extensions through channels in it,
so those sessions are reported in the extension column (section 14) instead of as
session or archive cards. They are still addressable everywhere an id is
accepted — an extension hands out `{session_id, shell_id}` — but they are not
listed by the MCP `session_list`, and the Web UI hides their cards.

Session records carry no `pid`, for the reason given under `POST /api/sessions`.

### `POST /api/sessions`

Creates a new SSH connection and session (including its first shell).

Every session dials its own SSH connection. The transport pool is reserved for
one-shot `use` operations (`run use:<host>`, `read use:<host>`), so user-created
sessions never share an underlying SSH client. If a session closes or times out,
sibling sessions on the same profile keep running uninterrupted.

```
Request:
{
  "ssh_config": "pi",    // profile name; REQUIRED — an omitted or blank value is
                         // refused (400), never defaulted. Name "internal" to get
                         // the host loopback explicitly, the same as the MCP
                         // `connect` directive
  "command": "",         // command; empty = login shell
  "args": [],
  "mode": "pty",         // "pty" | "pipe" — mode of the FIRST shell only
  "name": "my-session",  // display name, defaults to ssh_config
  "rows": 24,
  "cols": 80
}

Response 200:
{ "session_id": "abc123", "shell_id": "def456", "ssh_config": "pi", "index": 1 }

Response 202: the profile declares `keyboard_interactive` and the host is asking —
             see "A host that asks a question" below. Same request, same route.
```

**One route, two outcomes.** There is no separate route for hosts that ask a
question: the profile says whether this host may ask (`keyboard_interactive =
true`), so the same create either connects (200) or parks on the question (202).
A caller that does not need to care can treat 200 and 202 as "the session exists"
and read `status` to see whether it is usable yet.

`index` is the first shell's channel number (always 1) — returned with the ids so
a client labels and copies the primary tab from server data rather than assuming
a number of its own. See section 5 for the locator meaning of `index`.

An omitted or blank `ssh_config` is refused with `400` (`ssh_config is required`),
exactly as MCP's `pipe` / `pty` refuses it. It is not defaulted to any profile:
a misspelled name fails loudly, and a missing one must too, because the only
plausible default is the host loopback — the machine holding every stored
credential. Ask for it by name (`"ssh_config": "internal"`) when that is what
you want. `--no-internal` additionally refuses that profile outright.

No `pid` is returned: the process lives on the remote side and SSH does not report its
number, so the field could only ever have been a constant. To get the real one, ask the
shell itself (`echo $$`).

### A host that asks a question

A host that **asks during the handshake** — a one-time code, a bastion's MFA
prompt — authenticates with SSH `keyboard-interactive`, whose question only exists
inside the handshake: it cannot ride in the request, so the reply carries it.

There is no second create route. `POST /api/sessions` answers `202` instead of
`200` when the profile declares `keyboard_interactive = true`:

```
Response 202 (the host is asking):
{
  "session_id": "abc123",       // real, addressable, and NOT usable yet
  "status": "awaiting_auth",
  "challenge": {
    "id": "9f3c",               // this round, stable across a re-ask of the same question
    "round": 1,
    "name": "Two-factor",
    "instruction": "Enter the code from your authenticator",
    "questions": ["Verification code:"],
    "echos": [false]            // per question: false = the value must be hidden
  }
}
```

A session in this state has **no channel**: nothing can be read, run or typed into
it, because the connection is parked mid-handshake. It is still listed, still
closable, and `DELETE /api/sessions/{id}` is what cancels it (the half-open
connection is released immediately rather than at the round's timeout). An
unanswered round is abandoned after 120 s and the session turns `error`.

The id is the session, not a ticket: answering it does not create a second one.

### `POST /api/sessions/{id}/auth`

Answers the question that session is parked on.

```
Request:  { "answer": "123456" }
          { "answers": ["123456", "deploy"] }   // a round with several questions
```

With a single question, `answer` is the whole of it; `answers` is there for a
round that asks more than one, and the count must match `questions` from the
challenge.

```
Response 200: { "session_id": "abc123", "shell_id": "def456", "ssh_config": "pi", "index": 1 }
Response 202: the same body as the challenge above (another round)
Response 400: nothing is waiting — already answered, or this session never asked
Response 404: no such session
Response 502: the answer was accepted and the connection then failed
```

`202` is also what a **rejected** answer looks like: sshd re-asks rather than
reporting a wrong code, so the same question arrives as round 2 and the client
shows it again. A client that only checks the status code reads "ask again" out
of both, which is the right move in both cases.

### `GET /api/sessions/{id}`

Returns one session.

```
Response 200: Session object (same shape as a list element)
```

### `DELETE /api/sessions/{id}`

**Permanent deletion**: disconnects the session (shells → forwards → SSH connection)
and removes its on-disk session directory (`manifest.json` + `log.bin` + `log.jsonl`).
Irreversible.

```
Response: 204 No Content
```

**Batch**: `{id}` may be a comma-separated list (`DELETE /api/sessions/a,b,c`).
Every entry is deleted independently — one failing entry (locked log file,
already-gone session) does not stop the rest — and the batch answers 200 with
per-id outcomes instead of 204:

```
Response 200:
{ "results": [
  { "id": "a", "ok": true },
  { "id": "b", "ok": false, "code": "session_not_found", "error": "session 'b' not found" }
] }
```

`code` is `session_not_found` or `operation_failed`, mirroring the MCP error
codes. A single id keeps the original contract above.

> Note: this differs from `POST /api/sessions/{id}/terminate` (close only — the
> session stays in the registry as a read-only DEAD tile and its output remains
> readable). `terminate` and `disconnect` also accept the comma-separated batch
> form, with the same per-id results shape and no batch-level status code.

### `PATCH /api/sessions/{id}`

Renames a session.

```
Request:
{ "name": "my-ctf-box" }

Response 200: Session object
```

---

## 7. Shell

A shell is a sub-resource of a session; shell IDs are globally unique.

### `GET /api/sessions/{id}/shells`

Lists a session's shells.

- A `running` session lists only **existing** channels: live shells plus shells that
  exited naturally but were retained (status `exited`, so their tail output stays
  readable). **Manually closed shells are removed** — they do not appear here and do
  not come back as dead tabs.
- An `exited` (DEAD) session returns the retained shell snapshot (only shells that
  exited naturally or lost the connection).

```
Response 200:
{
  "shells": [
    { "id": "abc123", "index": 1, "name": "pi", "status": "running", ... },
    { "id": "def456", "index": 2, "name": "shell-2", "status": "running", ... }
  ]
}
```

`index` is the channel number the `termcp://#<session>:N` locator resolves, and it
is per-channel stable: closing one channel leaves the others' numbers untouched, so
a copied locator keeps meaning what it meant. Numbers are not reused, so a locator
for a closed channel never points at a different shell. An
`exited` (DEAD) session's snapshot carries the same numbers, and a session restored
from a manifest written before the field existed has them backfilled from creation
order — the numbering does not change across a restart.

**Batch**: `{id}` may be a comma-separated list (`a,b,c`), answered as a per-id
`results` array — the same shape the delete routes take. A workspace with several
panels open reads every shell list it needs in one request, and it reads them on
every sessions frame; a session that is gone answers `session_not_found`
(`ok: false`) rather than `404`, because a batch cannot have one status code for
several answers, and its `shells` is an empty list so a reader never has to ask
whether the answer was "none" or "nothing said".

```
Response 200:
{ "results": [
  { "id": "a", "ok": true, "shells": [ { "id": "abc123", ... } ] },
  { "id": "gone", "ok": false, "code": "session_not_found", "shells": [] }
] }
```

A single id keeps the original contract above.

### `POST /api/sessions/{id}/shells`

Opens another shell channel on an existing session (reusing the SSH connection).
The requested `mode` applies to this shell only; `"pipe"` runs a command to exit
without a TTY.

An empty `command` resolves through the shell priority chain: the profile's
`default_shell` first, then — pty only — the target's own login shell. `"pipe"`
with an empty command and no profile `default_shell` is rejected (400): a pipe
channel has no login shell to request, and termcp never guesses one from the
PATH of the machine it happens to run on.

`command` is an executable, not a command line: the shell is started by exec'ing
`command` with `args`, so `"ls -la"` is one file name and fails with "executable
file not found". Send `{"command":"ls","args":["-la"]}`. (The Web UI dialog
accepts a line and splits it client-side.)

```
Request:
{ "command": "", "name": "shell-2", "mode": "pty", "rows": 24, "cols": 80 }

Response 200:
{ "shell_id": "def456", "session_id": "abc123", "name": "shell-2", "index": 2 }
```

`index` is this channel's number in the session (the N of
`termcp://#<session>:N`). It is assigned by the server, so a client labels and
copies the tab from it rather than from a counter of its own — a counter would
disagree with the resolver as soon as an earlier channel was closed.

### `DELETE /api/shells/{id}`

**Deletes** one shell channel (path id is a **shell_id**). Manual close is a delete,
not DEAD: the shell disappears from the live list, the retained snapshot, and
`sessions/<session_id>/`, leaving no `end`/dead tab. The SSH connection and the session's other
shells are untouched. Closing the internal primary shell is a no-op (the process can
outlive the tab).

Closing a shell — even the last one — leaves the container `running`: the session owns the
SSH transport, and forwards, SFTP and new shells all ride it. Only `DELETE /api/sessions/{id}`,
terminate/disconnect, or a lost connection turn the container `exited` (DEAD, read-only).

Closing a shell that no longer exists also returns 204 (idempotent).

```
Response: 204 No Content
```

### `POST /api/shells/{id}/archive`

**Archives** one shell channel and preserves its history record (`POST /api/shells/{id}/archive`).

This is the verb called when a terminal tab is closed ("X") in the Web UI: the child shell
is terminated, but its metadata, exit code, and buffer output are preserved in the
retained shell snapshot (`archived = true`). It remains addressable by `shell_id` for
output reads. If the containing session later ends, its read-only snapshot includes
this shell; the archive ledger itself is session-level.

In contrast, `DELETE /api/shells/{id}` is the **erase** verb: it terminates the channel
AND removes it from shell history entirely.

Closing the internal primary shell via `DELETE` is a no-op (the process can outlive the
tab), whereas `POST /api/shells/{id}/archive` archives the primary shell normally.

Closing a shell that no longer exists returns 204 (idempotent).

```
Response: 204 No Content
```

---

## 8. Terminal I/O

### WebSocket `GET /api/ui/ws`

Bidirectional real-time channel.

**Client → Server:**

| type | Fields | Meaning |
|------|--------|---------|
| `watch_add` | `id` | Subscribe to terminal output and request a `watch_ready` acknowledgement |
| `watch_remove` | `id` | Unsubscribe |
| `input` | `id`, `d`(string), `nl` | Send keystrokes (dropped for a session in review mode — see §11) |
| `resize` | `id`, `rows`, `cols` | Change PTY size (1-4096 per dimension) |

**Server → Client:**

| type | Fields | Meaning |
|------|--------|---------|
| `sessions` | `sessions` | Session list (on connect and on change) |
| `watch_ready` | `id`, `cursor` | Subscription accepted; `cursor` is the first absolute byte offset that may appear in subsequent terminal frames |
| `watch_error` | `id`, `error` | Subscription rejected; no terminal output will be sent for this `watch_add` |
| `terminal` | `id`, `d`(string), `start`, `end` | Terminal output chunk covering the half-open absolute byte range `[start,end)` |
| `shell_activity` | `shell_id`, `src`(`api`\|`ai`), `submit` | A shell received input, and from where |
| `ui_notify` | `title`, `message`, `level`, `session_id`, `duration_seconds`, `show`, `quiet` | User-facing notification (MCP `notify_user`); `show` also brings that session's window forward, `quiet` skips the toast |
| `approval` | session, request | Approval queue changed (see §11) |

The row↔byte mapping the timeline rail draws from is not carried on this frame:
a mapping recorded as bytes arrive cannot survive a reload (one write delivers
the whole transcript) or a resize (every line reflows), so the Web UI asks the
server to lay the log out at the width in hand — `GET /api/shells/{id}/rail` —
and draws one timeline cell per terminal row. Rows, not bytes: a progress bar's
megabyte is one row of the terminal, while two bytes spread over ten rows by a
slow paste are ten, and a rail sized by bytes ranks those two exactly backwards.

`shell_activity` is emitted for every input a shell receives, including the
browser's own keystrokes (so one server-side path paints the channel status,
rather than a local guess racing the push). `src` says who sent it — `api` for
the HTTP/WebSocket surface, `ai` for MCP — which the page cannot work out on its
own: an agent's keystrokes exist only on the server. `submit` says whether that
input ended the line (enter, or a key sequence a line editor treats as one).
It is reported rather than inferred because a terminal's byte stream does not
delimit lines: a redraw emits a line break and a cursor move without ending
anything, so a consumer that watched newlines for line ends would close a line
that is still being typed.

A client showing what a shell is doing has to combine these frames with the
`terminal` ones, because neither is meaningful alone: every keystroke is echoed
back as output, and the echo of a submitted line is byte-for-byte the shape of a
redraw. `submit` is what separates them — the Web UI holds the status while an
input has a line pending (a keystroke that did not submit) and lets the submit
hand the channel over to output. It deliberately does not guess from timing
instead: an echo-window heuristic fails both ways, holding real output from a
fast command (`ls`) and letting a slow echo through on a laggy link. A silence
of a few seconds is reported as "finished" on top of that, since a byte stream
offers no better a signal that a command returned.
| `terminal_done` | `id`, `cursor` | Shell exited after all output through the absolute offset `cursor` |

> Terminal I/O `id` values are shell IDs; session IDs are only for connection-level
> REST resources.

`watch_ready` is ordered before the first `terminal` frame for that
subscription. A client that needs both retained history and live output sends
`watch_add`, waits for `watch_ready`, reads history ending at
`watch_ready.cursor`, and buffers subsequent terminal frames until that history
has been applied. `[start,end)` ranges make overlap, duplication and gaps
detectable; clients must not infer continuity from frame timing or payload
text.

### `GET /api/shells/{id}/output-range`

Reads a slice of a shell's retained output (**path id is a shell_id**).

Compat: `GET /api/sessions/{id}/output-range` still works — a shell_id hits directly,
a session_id falls back to that session's primary shell.

```
Query:
  start=0          first byte (default 0; mutually exclusive with tail=1)
  max=262144       max bytes returned (hard cap 512KiB)
  tail=1           take max bytes from the end (ignores start)
  stream=all       which bytes return: "o" stdout only, "e" stderr only
                   (pipe channels; a pty merges stderr at the source, so
                   "e" is always empty there), default "all"

Response 200:
{
  "start": 0,
  "end": 1024,
  "total": 4096,
  "d": "<bytes as a JSON string>"
}
```

> `stream=` filters which of the window's bytes are returned, by low-level
> producer. It never moves an offset: `start`, `end` and `total` always
> describe the raw window (start..end covers everything the window held), only
> `d` shrinks. A line that spans an o/e boundary is split by the filter and
> rejoined across segments without losing a byte. This is the REST twin of the
> MCP `read --stream o|e`, reading the same `log.stdio` switch
> index through the same manager.

> `d` is the raw byte window placed in a standard JSON string (not base64). A
> byte sequence that is not valid UTF-8 cannot survive a JSON string; on Windows
> ConPTY already replaces such sequences before Termcp sees them, and on Linux
> `cat` of binary data may appear as U+FFFD. The bytes in `log.bin` are never
> altered — only this transport representation is lossy.

### `GET /api/shells/{id}/marks`

The status index behind `output-range`: every span of a shell's byte log, in
order, with what produced it. This is the REST twin of the MCP
`message(action=list)` tool — both read the same `log.jsonl` through the same
manager, so the two surfaces never disagree about a span or its unit.

```
Response 200:
{
  "marks": [
    { "status": "o", "time": 1758499205123, "start": 0,    "end": 1024 },
    { "status": "i", "time": 1758499206000, "start": 1024, "end": 1080 },
    { "status": "a", "time": 1758499207412, "start": 1080, "end": 2048 }
  ],
  "total_bytes": 2048,
  "session_id": "sess-abc123"
}
```

| Field | Meaning |
|-------|---------|
| `status` | `o` shell output · `i` a write from the HTTP/WebSocket API (the human at the browser) · `a` a write from an AI agent through MCP · `q`/`A` a review decision (no bytes of its own) |
| `time` | Unix **milliseconds** — the moment the span started. Same unit as every other timestamp in this API (`clock.Now`, the manifests, `log.jsonl`) |
| `start` | Byte offset in `log.bin` where the span starts |
| `end` | The next mark's `start`; the last span ends at `total_bytes` |
| `total_bytes` | Current length of the byte log |

Spans carry no payload: the bytes are read through `output-range`. An input span
(`i`/`a`) is recorded when the input *submits a line* (enter, or a key sequence a
line editor treats as one) and is zero-length: it marks who submitted a command
and when, and the bytes of what they typed are the terminal's echo, already in
the log as output. Keystrokes that do not submit anything write no span at all,
so a command still being typed does not appear. `end` is derived rather than
stored, so a mark whose bytes were never written still yields a consistent chain.

Path id is a **shell_id**; a `session_id` falls back to that session's primary
shell (same compatibility as `output-range`). DEAD and restart-restored sessions
answer from the persisted index, so a closed session's timeline stays readable.

| Query | Meaning |
|-------|---------|
| `start`, `end` | Restrict the answer to the byte window `[start, end)` of `log.bin`. Both must be given together (`400` otherwise), `start >= 0` and `end >= start` |

With no parameters the response is the shell's whole index, exactly as above —
the window is an addition, not a change. A windowed response is the part of the
index that **decides** those bytes, in the same shape and with the same `end`
derivation: the span the window starts inside (so the rows at the top of a screen
still have a status), every mark that starts inside it, and — as the derived `end`
of the last one — the offset of the first mark at or after `end`. Because that
boundary is a value and not a span, the last span of a windowed response can end
at a mark that is not in the list, and `end` is still the true end of the bytes
shown. Costs of the two answers are not comparable: for a shell with 200k marks
over a 97 MiB log, the whole index is a 12 MiB body produced in ~360 ms, while a
24-row window is ~1.7 KB served in ~0.1 ms. The rail asks for windows (through
`/rail`, which bundles the marks of the rows it laid out); tooling that wants to
reason over the entire history asks without them.

Errors: `404` unknown shell; `400` a half-named or invalid window
(`start and end must be byte offsets with start <= end`).

### `GET /api/shells/{id}/lines`

Line-addressed reads over a shell's byte log — the REST twin of the MCP
`read --from-line N` directive, reading the same line index
(`log.stdio`'s sibling `log.lines`) through the same manager. Line numbers are
1-based and absolute, they never shift for the life of the shell, and the
trailing partial line (bytes with no closing newline) takes no number.

```
Query:
  from=1           first line to return (1-based)
  count=50         max lines per page (hard cap 1000)
  content=1        include each line's raw text (newline included); without it
                   the response carries only the offsets, so a megabyte-sized
                   line costs nothing until requested

Response 200:
{
  "lines": [ { "n": 1, "start": 0, "end": 6, "content": "alpha
" },
             { "n": 2, "start": 6, "end": 11 } ],
  "total_lines": 2,
  "total_bytes": 16,
  "session_id": "s-lines",
  "requested_id": "sh-lines"
}
```

`from` past the end is `400` with the reason (the stream has N complete lines),
never a silent page from elsewhere. Reads work on live and DEAD/restored
sessions alike; `requested_id` echoes the path id, `session_id` the resolved
session.

### `GET /api/shells/{id}/rail`

Which bytes of the shell's log sit on which terminal row: the row↔byte mapping
the Web UI draws its timeline rail from. The index above says what a span *is*;
this says where its bytes ended up on screen, which is the only thing a strip
beside a terminal can be indexed by — a row is what the reader sees.

```
GET /api/shells/{id}/rail?cols=120&top=1840&count=24&height=24

Response 200:
{
  "cols": 120,
  "top": 1840,
  "spans": [
    { "start": 98120, "end": 98201 },   // row 1840
    null,                                // row 1841: erased, no bytes to colour
    { "start": 98231, "end": 98302 }
  ],
  "marks": [ { "status": "i", "time": 1758499206000, "start": 98120, "end": 101244 } ],
  "total_rows": 20481
}
```

| Query | Meaning |
|-------|---------|
| `cols` | **Required.** The terminal's width in columns. Half the input to the layout, and a wrong one puts every cell on the wrong row, so it is a parameter rather than a default |
| `top` | First row wanted, in the terminal's own numbering (`viewportY`). Default `0`; at most 100000 |
| `count` | How many rows to answer for. Default `0`; at most 2048 |
| `height` | The terminal's height in rows, which the layout needs to know where the top of the screen is when a program addresses the cursor and where the terminal buffer trims. This is the screen height, **not** `count`: the client may ask for a larger window with margin rows. Defaults to `count` when omitted, for a caller that asks for exactly one screen; when supplied it is never raised to match `count` |

`top`, `count` and `height` are read leniently: a value outside its range falls
back to the default rather than failing the request. `cols` is the one parameter
that is required and validated.

| Field | Meaning |
|-------|---------|
| `spans[i]` | Row `top+i`'s byte range `[start, end)`, or `null` for a row holding no bytes |
| `marks` | The marks covering the byte window those rows hold — the same shape as `GET /api/shells/{id}/marks`, so the client needs no second request and there is one definition of a span |
| `total_rows` | Rows the layout has, so the client can tell how far the rail extends. This is an **absolute row number** (the terminal's own numbering), not a length counted from `top`; a client deciding whether a response already covers the viewport has to bound it by this as well as by `spans.length`, which is only the requested `count` |

The row number is the terminal's own buffer number (`viewportY`). The model keeps the
same retention rules as xterm: the line buffer holds `scrollback + height` rows, and
`CSI 3 J` — the erase-saved-lines sequence a shell's `clear` sends — trims the
scrollback and renumbers the surviving screen rows. Both matter after a clear:
without them every later cell would be indexed in the pre-clear scrollback's
numbering and would sit far from the text it describes.

The whole log is replayed before the window is answered, never just the part up to
`top + count`. Rows are not settled when the cursor leaves them: a cursor-addressing
sequence further down rewrites rows that were already passed, and `CSI 3 J`
renumbers the entire buffer, so stopping at the window answers in a numbering the
rest of the log has not finished deciding. The cost is bounded by the trim being
amortized constant — a 20 MB log replays in roughly 0.2s — and a client watching a
live shell has its viewport at the end of the log, where the loop ran to the end
anyway.

The mapping is **derived from the log and the width per request**, never
recorded: a reloaded channel delivers its whole transcript in one write, and a
resize reflows every line, so a recorded row number is stale the moment either
happens. The bytes are replayed through a small terminal model — wrap at `cols`, a
carriage return overwrites from column one, cursor addressing moves the cursor,
erases blank rows — and each row ends up with the bytes that reached it.

**Rows tile the log.** Every byte the terminal consumed belongs to the row the
cursor was on at the time, the line ending included, so no byte falls between two
rows — and neither can a mark, which is what would otherwise leave an input bar
missing from the strip. A blank line a program printed therefore holds its line
break and draws a cell like any other line. The one exception is a row the
terminal **erased**: its bytes are not on screen any more, so the row holds
nothing and no cell is drawn.

Only rows that put text somewhere are modelled: colours and the modes that decide
how a terminal behaves are parsed but not applied. A normal shell's transcript
(prompts, commands, their output) is exact. A **full-screen program** (vim, less,
the pagers) paints the alternate screen, which the transcript does not contain:
none of its bytes reach a row, and the rows that come back when it exits are the
ones standing there before it started. What stays approximate is a program that
repaints rows it already passed *without* the alternate screen — a model with no
scrolling region cannot follow that faithfully.

Errors: `404` unknown shell; `400` a missing or out-of-range `cols`.

### `POST /api/shells/{id}/input`

Write text bytes to a running shell (path id is **shell_id**). Script-friendly
counterpart of the WebSocket `input` message and the MCP `type` directive.

```
Request:
{
  "text": "ls -la",
  "press_enter": false   // true appends the shell's line ending
}

Response 200: { "ok": true }
```

**In review mode** the text is *held*, not written and not yet queued, and the
response is `202 Accepted`:

```
Response 202:
{
  "ok": true,
  "approved": false,
  "review_pending": true,
  "approval_id": "9f0c…",          // present once the command line is queued
  "session_id": "3f2a…",
  "expires_at": 1790130035403
}
```

A command line is text plus the enter that ends it. `press_enter: true` ends it
here, so the held text becomes one reviewable request immediately; with
`press_enter: false` the text waits for a `/key` call. Nothing reaches the shell
until a human accepts it (see §11).

Errors: `404` unknown shell, `409` shell is not running, `400` malformed body.

### `POST /api/shells/{id}/key`

Send a named key sequence (path id is **shell_id**).

```
Request:
{
  "key": "enter",   // enter, tab, esc, up/down/left/right, backspace, delete,
                    // home, end, ctrl+c/d/z/l/u/w
  "repeat": 1       // 1..20, default 1
}

Response 200: { "ok": true }
```

**In review mode** the key commits whatever text was held for this shell, as one
request (`202 Accepted`, same shape as `/input`). With nothing held, the key is
the request on its own: `ctrl+c` interrupts a running process, so it is reviewed
rather than sent. The request records the key *by name* (`"keys": ["ctrl+c"]`),
never as a raw byte, so a reviewer reads `Ctrl+C` instead of an invisible
`0x03`.

### `POST /api/shells/{id}/resize`

Resize a shell's PTY window (path id is **shell_id**). TUI programs re-layout on the
next redraw. Only a `pty` shell has a window to resize: a `pipe` shell has no TTY and
the request is rejected with `409`. Both `rows` and `cols` must be integers from
1 to 4096. Invalid dimensions return `400` and leave the size unchanged.

```
Request:  { "rows": 40, "cols": 120 }
Response 200: { "rows": 40, "cols": 120 }
```

---

## 9. Port forwarding

### `GET /api/forwards`

Lists all active port forwards.

```
Response 200:
{ "forwards": [{ "forward_id": "L-abc123", "session_id": "abc123", "direction": "local", ... }] }
```

### `GET /api/sessions/{id}/forwards`

Lists one session's forwards.

### `GET /api/sessions/{id}/forwards/ext`

Renders this session's forwards as an extension template — the Web UI's forwards-as-an-
extension button in the forwarding panel. It writes nothing: the reply is the document,
and the extension editor (or `POST /api/extensions`) is where it is read, edited and
saved.

With no forwards open the reply is still a document — the session's host and no tunnels —
because the same button is how you start a forward extension without opening a tunnel in
the session first: the target is the one thing the panel knows and the editor would have
to guess.

```
Response 200:
{ "name": "vps-forwards",            // suggestion; -2, -3 … when that name is taken
  "target": "vps",                   // the host the tunnels ride
  "count": 2,                        // 0 = nothing open yet, template has the target only
  "template": "target = \"vps\"\n\n[[forward]]\n  kind = \"local\"\n  …" }

404 — no such session
```

With two local tunnels the `template` value is:

```toml
target = "vps"

[[forward]]
  kind = "local"
  local_port = 18080
  remote_host = "db.internal"
  remote_port = 5432

[[forward]]
  kind = "dynamic"
  bind_host = "0.0.0.0"
  local_port = 1080
```

The declaration is rebuilt from the addresses the forwards were BOUND to, so a
`local_port` the kernel picked appears as the number it got, and a loopback listener is
written as the default (`bind_host` left out) rather than as `127.0.0.1`.

### `POST /api/sessions/{id}/forwards`

Creates a forward on a session. The session_id comes from the URL; no `ssh_config`
needed.

```
Request (one per direction — a body carries the fields of the direction it names):
{ "direction": "local",   "remote_host": "localhost", "remote_port": 80,
  "bind_host": "127.0.0.1",   // what THIS host listens on (default 127.0.0.1)
  "local_port": 8080 }        // 0 = auto-assign (local/dynamic only)

{ "direction": "remote",  "local_host": "127.0.0.1",  // what the TARGET listens on
  "local_port": 9090, "remote_host": "localhost", "remote_port": 80 }

{ "direction": "dynamic", "local_port": 1080 }        // loopback only; no target
```

| direction | Required fields |
|-----------|-----------------|
| `local` | `remote_host`, `remote_port` (1-65535); `bind_host` optional |
| `remote` | `local_host`, `local_port`, `remote_host`, `remote_port` (1-65535) |
| `dynamic` | `local_port` optional; `bind_host` is refused unless loopback; `remote_host`/`remote_port` are refused |

`bind_host` and `local_host` name two different machines, which is why they are two
fields: `local` and `dynamic` listen here, `remote` listens on the target. **Both
default to `127.0.0.1`**: a forward carries an already-authenticated tunnel, so
publishing it is an explicit act. Setting either to `0.0.0.0` (or `*`, OpenSSH's own
spelling of "every interface") publishes the tunnel to every interface, and the
review prompt says so before the forward is created. The two are not
interchangeable: the field of the side that does not listen is a `400` naming the
one that does, never a silently dropped value. A `dynamic` forward refuses any
non-loopback `bind_host`: its SOCKS5 handshake performs no authentication, so it
would be an open proxy for anything that can reach the port. It also refuses
`remote_host`/`remote_port`, because the SOCKS5 client names the destination per
connection — the forward carries no fixed target for them to describe.

Errors: `400` a field the direction cannot use, `404` unknown session, `409` the
session is closed (DEAD — a closed session is read-only and accepts no new
forwards).

```
Response 201: ForwardInfo
```

### `DELETE /api/forwards/{id}`

Closes a forward.

```
Response 200: { "ok": true }
```

---

## 10. Files

All file operations go over the session's SFTP channel (remote) or the local file
system (internal). A closed (DEAD) session is read-only: every file endpoint
returns `409` (even when its SSH client is still open after a clean command exit),
and output is readable via `GET /api/shells/{id}/output-range` instead.

### `GET /api/sessions/{id}/files`

Lists a directory or stats a file.

| Parameter | Type | Meaning |
|-----------|------|---------|
| `path` | query | Path (required) |

```
Response 200:
{ "name": "home", "size": 4096, "is_dir": true,
  "children": [{ "name": "file.txt", "size": 1024, "is_dir": false, "mod_time": 1758499200123 }] }
```

### `GET /api/sessions/{id}/files/download`

Downloads a file. Supports HTTP Range.

| Parameter | Type | Meaning |
|-----------|------|---------|
| `path` | query | File path |
| `h.<Name>` | query | Response header the download must carry, e.g. `?h.Content-Disposition=attachment%3B+filename%3D%22x.png%22`. Repeatable; `file_urls` folds its `response_headers` argument into the URL this way. |

Framing headers (`Content-Length`, `Content-Range`, `Transfer-Encoding`, `Connection`, `Trailer`) belong to the stream and cannot be requested; a requested own header overrides the default one (a requested `Content-Disposition` replaces the `attachment; filename=` the server would send).

```
Response: application/octet-stream (Range/206 Partial Content supported)
```

### `POST /api/sessions/{id}/files/upload`

Uploads a file. Accepts multipart/form-data or a raw body.

| Parameter | Type | Meaning |
|-----------|------|---------|
| `path` | query | Target path |
| `offset` | query | Write offset, default 0 |
| Content-Range | header | Resume support |

```
Response 200: { "bytes_written": 1024 }
```

### `DELETE /api/sessions/{id}/files`

Deletes a file or an empty directory.

| Parameter | Type | Meaning |
|-----------|------|---------|
| `path` | query | Path |

```
Response 200: { "ok": true }
```

### `PUT /api/sessions/{id}/files`

Renames/moves a file or directory (same file system).

| Parameter | Type | Meaning |
|-----------|------|---------|
| `from` | query | Source path |
| `to` | query | Destination path |

```
Response 200: { "ok": true }
```

### `POST /api/sessions/{id}/files/dir`

Creates a directory (including parents).

| Parameter | Type | Meaning |
|-----------|------|---------|
| `path` | query | Directory path |

```
Response 200: { "ok": true }
```

---

## 11. Review mode

A session can require **review** of everything the AI sends to its terminal.
The switch is per-session and covers every shell channel in it.

Why it exists: an agent driving a production host can issue a destructive
command as easily as a safe one. Review mode puts every write in front of a
human before any byte reaches the shell.

Scope, stated plainly: this gates **every change an AI makes through MCP** —
terminal input, file transfers, and port forwarding. An agent's three ways to
change a host are all covered, because a gate with a hole in it is worse than no
gate: it reads as protection without being any.

What is **not** gated is the operator's own surface. The WebSocket terminal, the
REST terminal endpoints, and the Web UI's file browser (which is the REST file
API) keep working while review is on. The rule is "the AI's programmatic surface
is reviewed; the human's interactive one is not", and it is not a loophole: a
holder of the deployment token can approve their own request just as directly as
they could bypass the gate, so the gate was never protecting against them. It
protects against an agent changing a host that nobody was watching.

Reads are not gated either — `file_read`, `file_stat`, `forward list` and the
like change nothing, and a reviewer asked to approve a directory listing learns
to click Accept without reading, which is how a gate stops working.

### Turning it on

Two entrances write the same state through `PATCH /api/sessions/{id}/approval`:

- **The lock at the head of the tab strip** in the terminal — a closed amber lock
  while the gate is on, an open one while it is off. Clicking it opens the review
  panel.
- **The switch inside that panel**, which is where the state is spelled out.

Either entrance may be used; the session card's lock is a third, for a session
with no terminal open. None turns it on behind your back, and none asks for an
approver count: review has one reviewer.

The lock sits **in the tab strip rather than beside the session title**, because
the strip is the part of the header that gives way when there is not enough room:
it takes the leftover width and **scrolls horizontally**. Put beside the title, the
lock competed with the connection name for the same fixed space — at a 320px
viewport that name collapsed to **zero width** and the tab bar was laid out over
the lock, so a press at its centre hit a tab button. In the strip the trade is
different, and at 320px the name keeps **108px of visible text** with the lock
present. The strip's scrollbar is hidden: the row is 34px tall and a bar would eat
the glyphs it exists to reach. On touch the **collapse** button is hidden instead —
collapsing a full-screen phone window leaves a header bar over the page with the
terminal gone, which is a state with no way back that a user reaches by accident.

To make it the **default** for a host rather than a switch flipped per session,
set `default_approval = true` on that connection profile (see §4). Sessions
created from it start gated — including sessions created by an agent through
MCP, which is the case the setting exists for: a human who forgets to flip the
switch is exactly the failure it prevents. The card shows a closed lock while the
profile is set that way. It can still be turned off per session afterwards.

The lock carries the mode as a glyph **and the count as a small red number on its
corner**. The count belongs there and only there, because the lock is the one
control that opens the queue the count refers to.

An earlier version badged the pane tab each request belonged to — a file write
badged Files, a forward badged Forwardings — on the theory that it would say
*which* face was waiting. In use that was wrong: those tabs show the file listing
and the forward list, **not the queue**, so a dot on them promises something the
tab cannot deliver. You click Files, see nothing pending, and the badge has taught
you to ignore badges. The count sits on the lock's corner so it never changes the
lock's 26px and the header row does not reflow when a request arrives.

The lock opens a **panel that floats over the window**, anchored top-right under
the header. It floats rather than taking height on purpose: as a flex sibling
it pushed the terminal up by its own height, so every open reflowed the PTY and
moved the lines being read. It is a child of the window content rather than of
the terminal wrapper, so it stays on screen while the Files or Forwardings tab is
open — those tabs hide the terminal wrapper, and an approval for a file write
arrives exactly there. It holds two things:

- the **switch** (with the state spelled out, since this is where it is changed),
- the **queue** of writes waiting for a decision. Each entry is a **read-only
  box, two lines tall and scrolling** for anything longer, with **Accept over
  Reject** stacked in a column beside it. A command line shows its text; a file
  or forward operation shows a **summary** ("write 1.2 KB to /etc/hosts", "open
  local forward :8080 -> db:5432") plus a **kind chip**, because the payload of
  an operation is not something a human can read back. On a touch device the box
  spans the row and the two buttons go back **side by side below it** at a 40px
  touch target.

There is no composer and no editable field. The commands in the queue are
written by the AI; a human's job is to accept or refuse them, and typing a
command belongs in the terminal behind the panel. The page header carries no
approval entry point: a decision is about one command line in one session, and
the terminal already says which session that is.

Named keys are shown as chips beside the command, with one exception: **Enter is
not shown**. It is the key that ends a command line, so it never varies and the
request already *is* a command — a chip saying "Enter" is noise on every row. A
key that a human could not infer from the text is still shown, because seeing it
is the whole point of approving it: `Ctrl+C` interrupting a running process,
`Tab` completing, an arrow moving the cursor. A request whose only key was Enter
renders no chips at all.

**A minimized window** cannot show the panel, so its queue shows up on the
**session tab** in the tab bar (a red count on the tab) and on the **session
card** in the grid (`N awaiting review`). Both also mark the session so a queued
command is never invisible just because its terminal is hidden.

**A notification about a pending decision opens the decision, not just the
session.** Clicking the toast focuses the session (creating, restoring, expanding
or raising its window as needed — the same entrance the session tiles use) and then
opens the review panel on it. Landing on a terminal and still having to find the
queue is the step the click exists to remove. The minimized case is the one that
matters most: there, the notification is often the only signal that anything is
waiting.

### Approving runs the thing, and by the right machinery

An approved request executes **when the decision is made**, in the same call as the
decision itself. The write happens after the state flip, so a failed execution
cannot leave the queue believing an unexecuted operation ran; a failure returns
`409` with the reason rather than reporting success.

There are two kinds of request and they execute on different machinery:

- **A command line** (text plus keys) is written to its shell.
- **A file transfer or a port forward** is replayed through the MCP handler that
  submitted it, with the session id re-resolved from the request rather than
  trusted from the payload.

Both routes matter, and confusing them fails in the worst possible way: the
decision is accepted, a failure is reported, and **nothing happens** — leaving the
reviewer believing the operation ran. That is exactly what shipped once, because
the executor looked up a shell for every request and an operation's payload carries
a session id and no shell id, so it failed with `shell  is no longer attached`
(note the empty id) before the operation was attempted. The kind now decides the
route, and a deployment with no MCP server refuses operation approvals explicitly
rather than failing obscurely.

### The Notifications tab is not the toast list

The terminal's **Notifications** tab (now titled *Notify rules*) lists **wake-up
rules** — the ones an agent registers with the `notify` tool, over
`/api/notifications`. It does **not** list the toasts that appear in the corner;
those are transient UI events, including the review notifications above. An empty
tab next to a toast you just saw is therefore correct, and the empty state says so
rather than leaving it ambiguous.

### What review holds: `scopes`

By default review holds **every** gated kind: command lines, the file operations
that change a host, and port forwards. That is the model it started with, and an
empty scope list still means exactly that.

A deployment that wants a narrower gate names the kinds instead (issue #75):

```
PATCH /api/sessions/{id}/approval
{ "enabled": true, "scopes": ["file_write", "file_delete"] }
```

Valid scopes are `shell_input`; `file_write`, `file_delete`, `file_rename`,
`file_mkdir`, `file_perm`, `file_link`, `file_truncate`; `forward_open`,
`forward_close`; `ext_create`, `ext_update`; `profile_create`, `profile_edit`.
Opening and closing a tunnel are separate names because they are separate
decisions, and so are creating and editing — the question a human answers is
different in each direction. This list is `approval.AllKinds`: ask the instance
(`PATCH` with an unknown name answers with the full list) rather than trusting a
copy that omits four of them, which this one did.

Two rules make the narrowing trustworthy:

- **An unknown name is an error**, never a silent drop. A misspelled scope that
  quietly did nothing would leave the operator believing an operation is gated
  when it is not — the one failure a gate must not have.
- **Anything outside the scope passes through untouched.** A session scoped to
  file writes lets `forward` run, and lets the operator type; a session scoped to
  `shell_input` holds the agent's commands and nothing else. This direction is
  the one that is easy to get wrong (a gate that checks "is review mode on"
  instead of "is this kind held" looks identical in the UI) and it is what the
  tests pin.

Reads are never held at any scope: listing a directory or reading a file changes
nothing, and gating it would train a reviewer to accept without reading.

`GET /api/sessions/{id}/approval` reports the scope in force as `"all"` or the
list, so a reloaded page draws the same lock. The session snapshot carries it as
`approval_scopes` (empty for "all").

### One reviewer

Whoever turns review on is the reviewer, and one approval is enough. There is no
approver count, and no name is collected.

This is deliberate rather than a simplification. Termcp authenticates a
deployment with a single token, so it cannot verify who clicked; a self-declared
name would look like attribution in the audit trail while proving nothing, and a
threshold over claimed names would look like a second opinion without being one.
A deployment that needs proven reviewer identity issues a token per reviewer and
records the authenticated subject — at which point a threshold becomes
meaningful and can be added.

The decision is recorded as `local` in the audit trail, which says what the
server actually knows: that the request was accepted through this deployment.

### The queue holds command lines, not keystrokes

An agent types a line and then presses enter, and those are two calls. Reviewing
them separately would be wrong twice over: the reviewer would decide twice on one
command, and could approve the text while rejecting the newline, leaving a
half-typed line in the shell.

So the typing directive **holds** its text, and the ending key **commits** it:

```
input s1:0 $1   {args:["echo hi"]}  → held         (nothing queued yet)
key s1:0 Enter                      → one queued request: text="echo hi", keys=["Enter"]
```

Two directives, one decision — the queue is keyed by the channel, so the second
call joins what the first one staged instead of starting a new request.

With nothing held, the key alone is the unit: a bare `ctrl+c` interrupts a
running process, and a bare enter runs an empty line, either of which a reviewer
must still see.

Holding is per shell. Text that is held but never ended is discarded when review
is turned off or reconfigured: it was never reviewable, and carrying it into the
next policy would let it reappear as something nobody saw.

### The one-way rule

While review is on, a write reaches a shell through exactly one path:

```
MCP type / key                    ─┐
MCP file_write / file_delete / …  ─┼─→ queue → a human → executed → host
MCP forward (local/remote/dynamic)─┘
```

The operator's own paths are **not** in that diagram, and that is the point:

- The **WebSocket `input` message** goes straight to the shell. It carries a raw
  character stream (xterm's `onData` hands over one keystroke at a time), and a
  per-keystroke queue would ask a reviewer to accept `l`, `s`, and the newline
  separately. The decision worth reviewing is the assembled command line, and an
  agent's assembled line arrives through MCP.
- The **REST terminal endpoints** (`/api/shells/{id}/input`, `/key`) and the
  **REST file and forward endpoints** are the Web UI's own backend — its file
  browser is built on them. They stay open, because locking the operator out of
  their own tooling protects against nobody who holds the token anyway.

So the gate follows the surface, not the byte: MCP is the AI's, WebSocket and
REST are the human's.

An operator typing into a reviewed session is not interrupted by any notice,
because nothing is refused: typing works.

### What the agent is told

A queued write answers `202 Accepted` with the request's correlation fields:

```json
{
  "ok": true,
  "approved": false,
  "review_pending": true,
  "approval_id": "9f0c…",
  "session_id": "3f2a…",
  "expires_at": 1790130035403,
  "message": "Submitted for review: write 1.2 KB to /etc/hosts. …"
}
```

`approval_id` is the `id` of the request in `GET /api/approvals`, and it exists
so a harness can PAIR the tool result with the decision it later observes —
proving which original call a decided request belongs to instead of matching on
time or wording. `session_id` is the request's session; `expires_at` is its
deadline in Unix milliseconds and is omitted when the request has none.

The agent cannot decide the request, so the fields are correlation only: they
change no authority and the reply still forbids polling or resubmitting. A
staged command line — text submitted with `input` but not yet ended by `key` — is
not queued yet and carries none of these fields.

### `GET /api/sessions/{id}/approval`

```
Response 200:
{
  "session_id": "3f2a…",
  "approval_mode": true,
  "need": 1,                 // always 1: review has a single reviewer
  "pending_count": 1,
  "requests": [ … ],         // every request this session has seen
  "websocket_input": true    // always true: the operator's stream is never gated
}
```

### `PATCH /api/sessions/{id}/approval`

Turn the gate on or off. Authorization is the deployment's existing HTTP auth:
whoever holds the token can flip it.

```
Request (enable):  { "enabled": true }
Request (disable): { "enabled": false }
```

`need` and `timeout_seconds` are accepted but optional: an omitted `need` means
1, and an omitted timeout means a pending request never expires. A `need` greater
than 1 is refused with `400` rather than silently downgraded, so a caller cannot
believe it configured a threshold the server ignores.

Turning it **off cancels everything pending**, and so does enabling again with a
different threshold: an input queued under one policy must not become
executable under another. A queued request that is cancelled is fail-closed —
its bytes are never written.

Closing a session also cancels its pending requests, but keeps the approval
queue available for reading. The cancelled entries remain visible through
`GET /api/approvals`; the closed queue refuses new submissions.

Errors: `400` `need` > 1, negative timeout, malformed body; `404` unknown session.

### `GET /api/approvals`

Every request across all sessions, so an approver's page shows one worklist.

```
Query:
  session_id=3f2a…   optional filter

Response 200:
{
  "count": 1,
  "approvals": [
    {
      "need": 1,
      "request": {
        "id": "9f0c…",
        "session_id": "3f2a…",
        "shell_id": "5e71…",
        "source": "mcp",          // mcp | rest
        "text": "rm -rf /tmp/x",
        "keys": ["ctrl+c"],       // named keys, never raw bytes
        "created_at": 1790129915403,
        "expires_at": 1790130035403,
        "state": "pending",       // pending|approved|rejected|expired|cancelled
        "approvals": ["local"],   // who accepted: always the deployment, never a claimed name
        "need": 1
      }
    }
  ]
}
```

### `GET /api/approvals/{id}`

Returns one approval request, including its `execution` object once replay has
started. Use this after a lost decision response: it is a read and never repeats
the approval decision or its side effects. Unknown ids return `404`.

### `POST /api/approvals/{id}/approve` · `POST /api/approvals/{id}/reject`

```
Request: {}                       // a decision needs no body
Response 200: {
  "request": {
    …,
    "execution": { "state": "submitted|succeeded", "started_at": 1790129915403,
                   "finished_at": 1790129916410 }
  }
}
```

A rejection may carry `{"reason": "…"}`. No name is sent: the decision is the
click, and the server records it as `local` because that is what it can actually
know. See "One reviewer" above for why a self-declared name was removed rather
than kept.

Semantics:

- **One approval is enough**, and the first decision wins. A second decision on
  the same request is refused (`409`) rather than re-applied.
- **One rejection is final.** Review gates a dangerous command; it is not a vote
  that can be outvoted.
- Expiry is fail-closed: the request becomes `expired`, never `approved`.
  Expiry is settled whenever the request is listed, read, decided, or awaited;
  it does not depend on a caller having entered `Wait`. A late approve is
  refused with `409` and executes nothing.
- An approved request is executed by the deciding call. If the write fails, the
  response says so (`409`) with the same request shape and
  `execution.state=failed`, rather than reporting success.
- `404` unknown id; `409` already decided or execution failed.

### Execution result

Approval state and execution state are separate. `request.state=approved` says a
human granted permission; it does not prove replay succeeded.

```
"execution": {
  "state": "running|submitted|succeeded|failed|unknown",
  "started_at": 1790129915403,
  "finished_at": 1790129916410,
  "error": "optional executor failure"
}
```

- `running`: replay started and has not recorded a final result yet.
- `submitted`: shell input bytes were handed to the shell. This is **not**
  command completion and says nothing about the command's exit code.
- `succeeded`: a non-shell operation (file operation or port forward) completed.
- `failed`: the executor reported failure. This does not imply that a partially
  applied operation had no effect.
- `unknown`: the client lost the response or cannot trust either outcome. A lost
  HTTP response must be treated as unknown, never as failure or success.
- If the session or approval queue closes while replay is still `running`, the
  execution becomes `unknown`; the approved decision remains recorded.

The execution object is also present in `GET /api/approvals` once replay starts,
so a client that lost the decision response can recover the recorded result.

When review is reached through the single `term` command surface, the outer
`TERM/1 202 Accepted` response keeps the human-readable message as its body and
also carries correlation headers:

```text
Approval-ID: 9f0c…
Session-ID: 3f2a…
Expires-At: 1790130035403
```

These are status headers, not decision capability or polling instructions. An
MCP host may use them to correlate the held operation with `/api/approvals`.

> **What is approved.** The request records the *input string*, not a parsed
> command. `type <channel> "rm -rf / ; ls"` is one request covering two commands.
> Splitting it would require shell parsing, which is not attempted.

> **A dead session cancels what is pending.** A request whose session has gone
> is cancelled rather than left decidable: approving it would record a grant
> while the bytes are refused, making the audit trail claim something that never
> happened.

### Audit trail

Approval transitions are written into the shell's own byte log
(`log.jsonl`), whose status field is an open set, so no schema change is needed:

| Status | Meaning |
|--------|---------|
| `q` | an input was queued for approval at this offset |
| `A` | approved input was written at this offset |

A rejected, expired, or cancelled request leaves the log at `q` — no bytes ever
followed it, which is exactly what a replay should show. Input that passed a gate
is distinguishable from input that never met one.

---

## 12. Instance info

### `GET /api/version`

Reports the version of the build being served — the same string `termcp -version`
prints first: the exact tag (`v0.2.4`) on a tagged commit, `dev-<commit>` otherwise
(a `make build` from a dirty tree appends `-dirty`; a bare `go build` falls back to
the module pseudo-version). The Web UI shows it beside the wordmark; scripts can
gate on it without parsing `termcp -version` output.

```
GET /api/version

Response 200:
{ "version": "v0.2.4" }
```

### `GET /api/activity`

Recent agent and human actions across **every** session, newest first — the "what
did the agent do, and when?" view (issue #110). It is derived entirely from the
per-shell marks the terminal timeline already reads (`log.jsonl`): nothing new is
recorded, and there is no second copy of the log.

Each row names the session and shell, the millisecond, who acted (`ai`, `human`,
or `system` for a review transition), what happened, and the byte offset where
the action's output begins — so a row leads to the exact transcript bytes.

Output spans are **not** in the feed. Every command produces output, and a single
`find` can print thousands of lines; including them would bury the handful of rows
a reader cares about. Follow `bytes` into `read` or the REST range route to
see the result.

Query parameters: `limit` (default 200, max 2000), `since_ms` (page forward without
re-reading), `session_id` (narrow to one session). An invalid value is `400` rather
than being silently defaulted.

```
GET /api/activity?limit=50

Response 200:
{
  "activity": [
    { "time": "2026-10-17T08:12:04Z", "unix_ms": 1760689924000,
      "session_id": "sess-1", "session_name": "prod", "shell_id": "sh-1",
      "source": "ai", "kind": "a", "verdict": "input", "bytes": 4096 }
  ]
}
```

> Token consumption is **not** reported. termcp never sees an agent's tokens —
> the model client does — so any number here would be invented.

### `GET /api/clients`

Reports who is attached to this instance — the question "who is driving it right
now?". Two lists, because they are two different things:

- `mcp` — MCP clients (agents). `name`/`version` are what the client announced in
  its `initialize` request and are empty when it announced nothing (the MCP spec
  makes `clientInfo` optional); `namespace` is the claim it made with
  `X-Termcp-Namespace`, when it made one; `session_id` is the transport session
  id, not a termcp session id. Rows come from the protocol layer's session
  hooks, so a row exists exactly as long as the client holds a live MCP session.
- `webui` — browser tabs holding the Web UI socket: the address they came from
  (port stripped), their user agent, how many sessions they are streaming, and
  when they attached. A closed tab disappears. Plain HTTP callers are not listed:
  a request has no lifetime, so listing one would report "someone was here" as
  "someone is connected".

Distinct from `GET /api/connections`, which lists the stored SSH **profiles** —
the hosts you can connect to, not the callers connected here.

```
GET /api/clients

Response 200:
{
  "mcp": [
    { "session_id": "7f3c...", "name": "claude-ai", "version": "0.1.0",
      "namespace": "ns:alice", "connected_at": "2026-10-17T08:12:04Z" }
  ],
  "webui": [
    { "id": "1", "addr": "10.0.0.5", "user_agent": "Mozilla/5.0 ...",
      "watching": 3, "since": "2026-10-17T08:10:00Z" }
  ]
}
```

### `GET /api/daemon`

Reports what instance this is: whether it runs as a daemon (a detached instance
started by `termcp daemon start` or `termcp daemon stdio`, which may carry an
idle countdown), plus its pid, version, start time, the effective idle countdown,
and — for daemons — the log
file it appends to. Every CLI
management action is built on this probe and nothing else, so an instance is
found by its endpoint no matter which data dir or platform started it.

```
GET /api/daemon

Response 200:
{
  "daemon": true,
  "pid": 4242,
  "version": "v0.2.4",
  "started_at": "2026-09-30T10:00:00Z",
  "log": "/home/you/.termcp/termcp.log",
  "idle_timeout_ms": 30000
}
```

`daemon` is `false` on a manually started instance, and `log` is empty unless
the instance is a daemon. `idle_timeout_ms` is the countdown actually in force
(`0` = it never exits on its own); the `termcp stdio` bridge reads it so it can
ping faster than the real countdown instead of assuming the default. The route
sits behind the auth middleware like the rest of `/api/*`.

The daemon probe is exempt from the idle countdown: a status query must never
keep an instance alive. That exemption covers the whole probe, including the
credential-free `/api.md` fingerprint it falls back to when the probe is
rejected — every request a management command makes carries `X-Termcp-Probe`,
and the instance counts that header as no activity. Without it, an
unauthenticated `termcp daemon status` against a guarded instance would feed the
very countdown it reports on.

### `POST /api/daemon/stop`

Asks a daemon instance to shut down gracefully — the same path a `SIGTERM`
takes (sessions marked DEAD, log flushed). The acknowledgment is written before
the shutdown begins.

```
POST /api/daemon/stop

Response 200:
{ "ok": true }

Response 409 (a manually started instance — stop it where it was started):
{ "error": "not a daemon instance" }
```

Only daemon instances accept the stop; a manually started instance is refused
with `409` rather than being hunted down as a process. `termcp daemon stop`
does exactly this over HTTP.

## 13. Backward-compatible routes

Old routes still work and delegate to the new ones. New code should use the canonical
paths above.

| Old path | Canonical path |
|----------|----------------|
| `POST /api/sessions/start` | `POST /api/sessions` |
| `GET /api/sessions/{id}/child-shells` | `GET /api/sessions/{id}/shells` (301) |
| `POST /api/sessions/{id}/terminate` | `DELETE /api/sessions/{id}` |
| `POST /api/sessions/{id}/disconnect` | `DELETE /api/sessions/{id}` |
| `POST /api/sessions/{id}/close-shell` | Close the primary shell (`session_id` in path) |
| `POST /api/forwards` | `POST /api/sessions/{id}/forwards` |
| `DELETE /api/sessions/{id}/files/delete` | `DELETE /api/sessions/{id}/files` |
| `POST /api/sessions/{id}/files/rename` | `PUT /api/sessions/{id}/files` |
| `POST /api/sessions/{id}/files/mkdir` | `POST /api/sessions/{id}/files/dir` |

> Note: the legacy `terminate` / `disconnect` only **close** a session (it stays in
> the registry as a DEAD, read-only entry). To erase it for good use
> `DELETE /api/sessions/{id}`. All three routes accept a comma-separated id
> list (batch) and then answer 200 with per-id results — see section 6.

## 14. Extensions

An extension is a stored template for a session whose capabilities are trimmed to
what the template's author decided (an MCP server over a pipe shell, a read-only
file window, an interactive terminal). Extensions that dial the same profile with
the same whitelist share one session and each drives its own shell channel in it.
The same templates are authorable over MCP with the `extension` tool — these
routes are its REST twin.

**Two files, and a caller never names either one.** An extension is a directory in
`<data>/extensions/<name>/`:

- `config.toml` is the **template**: what the extension *is*, written by whoever
  packaged it. It may contain holes — a value that is exactly `"{{name}}"` — and it
  declares each hole under `[params.name]`. This file is replaced wholesale when a
  package is upgraded.
- `config.local.toml` is **this installation's values**: one entry per hole, keyed
  by the hole's name. Termcp writes it; nothing else does. It survives a template
  replacement, which is what makes an upgrade safe.
- `state.toml` is **what a person decided about this installation**: today, whether
  to run it. It is a third file rather than a key in either of the others because
  the first one is the package's and the second one is its values — and because an
  extension distributed as a git repository has its `config.toml` under version
  control, where a local answer would show up as a modification, be lost by the next
  pull, and be pushed back to the package as a change. An installation that has
  never touched the switch has no `state.toml`; deleting it is how you return to the
  package's default.

The interface is the hole's name. `extension(action=set)` takes a `values` object,
the panel shows one box per hole, and neither has to know which file the answer
lands in.

```toml
# config.toml — the package's side
description = "debug the cluster"
mode = "pipe"
command = "{{command}}"
targets = "{{targets}}"

[params.command]
type = "string"
help = "the program that serves MCP over the pipe"

[params.targets]
type = "array"
help = "one entry per host, each with its own tunnels"
```

```toml
# config.local.toml — written by Termcp, never edited by hand
command = "kubectl-mcp"

[[targets]]
host = "pi"

[[targets.forward]]
kind = "local"
local_port = 8443
remote_port = 443
```

A hole is **the whole value**, quoted, and its declared `type` says what shape the
answer has (`string`, `integer`, `number`, `boolean`, `array`, `table`). The value
is substituted as that TOML value, never spliced into text: a command containing a
quote, a comma or a newline cannot corrupt the document around it, and a port stays
an integer. A hole embedded inside a longer string is refused, and so is a hole with
no `[params]` declaration — a template that cannot say what it needs is not a
package yet.

**A missing value is an error, never an empty expansion.** A template whose holes
are unfilled is *installed and waiting*: `Load` refuses it by naming the holes, the
panel shows `idle` with `needs: ["targets"]`, and `extension(action=get)` returns
`{name, needs, holes}` instead of pretending it is an extension. That is different
from a broken template, which is a card that can only ever report itself broken.

**A value is kept even when it does not render.** Setting one writes it to
`config.local.toml` first and only then asks whether the extension can be built, so
a half-typed port is never discarded; the answer says what is still missing.
Setting a name the template does not ask for is refused, and so is a value of the
wrong declared type.

**The switch is not in the package's file.** `enabled` in `config.toml` is the
author's default for a fresh install; a person's answer — the WebUI's switch, or
`extension(action=update)` with `enabled` — is written to `state.toml` and wins in
both directions, so a local "on" beats a package that ships off and a local "off"
beats one that ships on. The package's document is never rewritten by a toggle: an
extension pulled from a repository stays byte-identical to its upstream.

**Export never carries values.** They are this installation's: its hosts, its
ports, and whatever a header or a path holds. A package that shipped them would
hand the next person somebody else's machines, and that is exactly where a
credential sits.

There is **no `kind` field**. What an extension does is what it declares: `command`
(a program on a pipe channel), `url` (an HTTP MCP endpoint relayed by termcp),
`paths` (a read-only SFTP window), `mode = "pty"` (a terminal), or `forwards`
(tunnels). These are not alternatives: one template may declare a `command` **and**
`forwards`, and the tunnels come up and go down with that same session, so a program
on a remote host that also needs a port does not need two extensions that know
nothing about each other. `local`, `remote` and `dynamic` entries mix freely in one
list. (`url` is the one exception: the relay runs inside termcp, so an endpoint
template still requires an internal target.)

Three consequences of declaring `forwards` are not visible in the field:

- **It changes when the extension runs.** With none it is lazy — dialled only on a
  caller's ask, and reclaimed only if the template names an `idle_timeout`. With one
  it is resident from startup, because a listener has no "use" moment to start it.
- **Order is identity.** A forward is tracked by its position across reconciler
  walks, so reordering the list is not cosmetic.
- **A partial failure is kept.** A failure at entry 3 does not undo entries 1-2:
  they stay listening and recorded, and the retry targets only the one that failed.
  A failed tunnel therefore does not take the session down — the extension reports
  `failures[]`, is still usable for everything else it declares, and "some forwards
  failed" is not "the extension is broken".

A legacy template uses `target = "profile"` and top-level `[[forward]]`. A
multi-host template instead uses repeated `[[targets]]` entries, each with its own
`host` and optional `[[targets.forward]]` declarations. An extension remains one
row/card; its panel shows only host and forward counts, while its detail view shows
the per-host status and forward addresses. `open ext <name> --target <host>` selects
one host; an omitted target is refused if the extension declares more than one.

**A template that declares no `forwards` and no `resident = true` is started on
demand.** Nothing is dialled until a caller asks, and the ask is the MCP tool's
`action=use` (or `open ext <name>` on the terminal surface); it answers with the
`session_id`/`shell_id` to drive the extension through. Until then the row reads
`idle`, which is the design rather than a fault: nothing is running because
nothing asked.

Each ask is answered with its OWN channel — never one somebody else may still be
driving, because two callers on one channel share a cursor. Channels are labelled
with the extension name (`<name>` for the first, `<name>#2`, `<name>#3` for subsequent
instances on the shared connection). A channel nothing touches for the whole `idle_timeout`
is closed, and `action=release` (or `close ext <name> --channel <shell_id>`) hands one back at
once.

**`idle_timeout` has no default: a template that names no window is never
collected.** It used to default to `10m`, and that was the wrong answer for this
product — an extension is reached through a numbered address, the number dies with
the connection, and a caller that wrote the number down keeps using it. A reap
nobody asked for therefore costs more than a process nobody killed: the process is
still there to be found, while the handle is simply gone. A template that wants
collection says so (`idle_timeout = "10m"`), and `0` says the same thing out loud.
The window is reported as `idle_timeout_ms` on the row, `0` meaning "not
collected".

**`resident = true` and `idle_timeout` are mutually exclusive**, and the refusal is
by key rather than by value: `idle_timeout = "0"` is still refused, because the two
keys answer the same question in opposite directions and a template that says both
has not said which one it means. `resident` starts the extension at daemon boot,
keeps it up and restarts it if it exits, so there is nothing for an idle window to
apply to.

**A declared `forwards` entry also suspends collection**, for the same reason: a
listener has no "use" moment, so it is up from startup and stays up. An
`idle_timeout` written on such a template is accepted and inert — it cannot be
refused, because laziness is decided **per host** while the window is one value
for the extension: a multi-host template may declare a forward for one host and a
plain session for another, and the window is exactly what the plain one needs. A
host that declares a forward never arms a timer; the row reports no
`idle_timeout_ms` for such an extension, because no window is in force there, and
`lazy` is absent for the same reason.

**The connection is the install's, not the caller's.** Closing a channel leaves
the connection up, so the next ask forks again on the same SSH session instead of
paying for a handshake; it goes away only when the template is disabled or
deleted, or when the connection itself ends.

**Nothing is polled.** The idle window is kept by a timer per extension, and a
failed automatic retry is kept by the backoff's own timer, so both happen at the
moment the status printed rather than at the next sweep. Two consequences are worth
knowing: a channel whose process ended is noticed by whoever reads it next (reading
a status asks the connection whether the channel is still there), and a
`config.toml` or `config.local.toml` edited outside termcp is read at the next
start or the next ask — saving through the tool or the panel stops what is running
and rebuilds it from what the files now say.

**A template that declares a forward is not on demand.** A listener has no caller
whose absence could mean "idle", so it is established at startup and kept, and its
connection is not a caller's to close.

### `GET /api/extensions`

Lists every extension with its reconciler status.

```
Response 200:
{
  "extensions": [
    { "name": "docs", "target": "internal", "description": "docs tree",
      "enabled": true, "status": "available", "session_id": "8f2c1b", "shell_id": "3a91d0" }
  ]
}
```

A row carries `session_id`/`shell_id` when the extension is available (the channels
to drive it through), `forwards` with the address each declared tunnel bound, and
`failure` + `next_retry_ms` when it is not. `status` is one of `available`,
`idle`, `probing`, `unavailable`, `disabled`. An on-demand row also carries
`lazy` and, while a window is in force, `idle_timeout_ms` plus `idle_for_ms`
(how long ago anything last asked for or drove it), so "how long have I got" is a
fact rather than a guess. A template with no declared window omits
`idle_timeout_ms` rather than reporting `0`: the field is absent because nothing
is counting down. A resident or forwarding row carries none of the three. When an
instance is taken away — idled out, released, or its
process exited — the row carries `closed_session_id`, `closed_shell_id`,
`closed_at` and `closed_reason`, and the id that named it answers with the same
explanation instead of reading as a typo.

### `GET /api/extensions/{name}`

The rendered extension plus the holes behind it: the shape (`target`, `mode`,
`command`, `args`, `url`, `paths`, `forwards`), the whitelist (`allow`), the
`notes`, the failure history, and `holes` — one entry per hole with its `name`,
declared `type`, the author's `help`, whether this installation has filled it, and
the value it holds.

A template whose holes are unfilled is **not** a 404: the answer is
`{"name", "holes", "needs", "status": "idle"}`, because the extension exists and
what it is missing is one value.

With `?format=toml` the answer is the template itself (`application/toml`) — the
document with its holes, exactly as stored. It is deliberately not the rendered
extension: rendering would show a document nobody wrote and lose the holes on the
way back in. There is no per-file route; which file a value lives in is the
store's business.

### `POST /api/extensions/{name}/preview`

Renders the document in the body against **this installation's** stored values and
answers the resulting TOML (`application/toml`), or a 400 naming what is missing.
Nothing is written: the template being previewed is the one in the editor, which
may not be saved yet, so this is the only way to see the joined document before
committing to it. It is validated exactly as `GET /api/extensions/{name}` would
validate a stored one, so a preview cannot approve something the save refuses.

### `POST /api/extensions/template/forwards`

Reads and edits the `[[forward]]` tables of a template **document**, so a form can put a
tunnel into a template without anyone typing TOML. The document is the body, and it comes
back edited — nothing is stored, and saving is still `POST`/`PUT /api/extensions`.

```
{ "toml": "<document>", "op": "list" }
{ "toml": "<document>", "op": "add",    "forward": { "kind": "local", "local_port": 18080,
                                                    "remote_host": "db.internal", "remote_port": 5432,
                                                    "host": "vps" } }
{ "toml": "<document>", "op": "remove", "index": 0 }

Response 200: { "toml": "<the document after the edit>", "forwards": [ … ], "hosts": [] }
```

`forwards` names the tunnels the document declares, in document order. A tunnel under a
`[[targets]]` entry carries its `host`; a top-level one does not. `hosts` lists the
`[[targets]]` hosts, and is empty for the single-target form — the two shapes are edited
differently, because a top-level `[[forward]]` in a multi-host template has no host to
belong to and is refused at save time.

**Which host the table belongs to is `forward.host`, and it decides where the table is
written.** A document that lists its hosts in `[[targets]]` gets the table appended under
the block whose `host` names it — a `[[targets.forward]]` inside that block, since a
top-level `[[forward]]` in such a document belongs to no host and is refused at save time.
A document that names a single host in `target` accepts only that name. A document that
names none gets `target = "<host>"` written **with** the table, in one appended block: the
host reads as the heading of the tunnel it was picked for, and the reply is one insertion
at the end rather than a line on top plus a table at the bottom. Asking for a host the
document does not have, in a document that already names one, is refused: `target` decides
which machine the whole template runs on, and rewriting it would move every tunnel already
in the file — the shape that fits a second host is a `[[targets]]` list, which is written
in the template text.

The edit is text surgery checked by the parser: the reply's `toml` declares exactly what
the posted one did plus (or minus) the one table, and any other line — comments, keys this
layer does not know, the order the author chose — is left alone. A document whose
`[[forward]]` tables are not one plain block each (a bracketed name inside a multi-line
string, a table split across a nested sub-table) is refused for `remove` with
`cannot be edited as a list` rather than cut in the wrong place; `add` still works on it,
because appending touches no existing line.

`400` for a document that does not parse (the message is the parser's), an index that is
not declared, or an `op` other than `list`, `add`, `remove`.

### `POST /api/extensions`

Creates an extension, from either half of the same idea:

- `{"name", "template", "values"}` — install a package: the TOML document first,
  then the values this installation fills in. Missing values are fine; the answer
  names what is still needed.
- `{"name", "target", "command", …}` — author one from its fields, with the same
  key names `PUT` accepts. A declared `paths` window gets the read-only whitelist
  by default, and `allow` is never widened by a default.

A body sent as `application/toml` is the template document itself, with its name in
`?name=`. Responds `201`, or `409` when a *working* extension already holds the
name; a name whose stored template no longer loads is repaired rather than
protected, since create is the only way out of a broken file.

### `PUT /api/extensions/{name}`

Three bodies, one route:

- `{"values": {"command": "kubectl-mcp"}}` sets holes **by name**. It merges, so
  setting one value does not forget the others; `null` clears one. The value is
  written first and the extension is built second, so a value that cannot take
  effect yet is kept and the answer says why — a `200` with the row, not a `400`
  that would make a half-typed port look like a lost edit. A name the template does
  not ask for, or a value of the wrong declared type, is refused and nothing is
  written.
- `{"template": "…"}` replaces the document. The values are untouched: that is the
  upgrade path. A document that renders into an invalid extension is rolled back.
- A body sent as `application/toml` is the document itself, as above.

Field arguments (`{"command": …}`, `{"enabled": false}`, …) still patch a stored
extension that has no holes: an **omitted** field keeps its value, an **empty
array** clears it.

`{"enabled": …}` alone is answered **without loading the template**, because it is a
fact about this installation and lives in `state.toml` rather than in the package's
file — which may not even be readable by this build. A package that declares no
capability this version knows, or no target, still has a switch, and it is exactly
the card a person most wants to park; routing the write through the template made
it the one card whose switch answered `404`.

`{name}` may be a comma-separated batch (`a,b,c`) like the delete routes, and a
batch is **the switch only**: every other field describes one template, so
`{"enabled": true, "notes": …}` on a batch is a `400`. The answer is `200` with a
per-name `results` array, one bad entry does not stop the rest, and a name with no
stored template comes back as `extension_not_found` — a switch is not a way to
create an extension.

### `DELETE /api/extensions/{name}`

Removes the template (`204`). The connection it was served by is closed once no
other extension resolves to it, and the instances it handed out go with it —
their ids then say the template is gone rather than reading as a typo.

`{name}` may be a comma-separated batch (`a,b,c`) like the session and profile
routes: every name is removed independently, the answer is `200` with a per-name
`results` array instead of `204`, and one bad entry does not stop the rest —
`extension_not_found` counts as cleared, since another client got there first.

### `POST /api/extensions/{name}/retry`

Brings the extension up now instead of waiting. For an unavailable one that means
reconnecting rather than waiting out its backoff; for an `idle` on-demand template
it **is** the ask, so the panel's one key serves both and only its tooltip
differs. Answers 200 with `{ "ok": true }` or `{ "ok": false, "error": ... }`.

`{name}` may be a comma-separated batch, answered as a per-name `results` array —
the same shape as the delete and update routes, so a panel's selection is one
request rather than one per name.

### `POST /api/extensions/{name}/stop`

Brings the extension down **and keeps it down until something asks for it again**.
Answers `{ "closed": <channels closed>, "ok": true }`; a comma-separated batch
answers a per-name `results` array, each row carrying its own `closed`.

It is the runtime half of "turn this off", and it is not the switch. `enabled =
false` is a file: it covers every host and every later process. A stop closes what
is running, a restart forgets it, and the next `open ext <name>` (or this route's
sibling `…/retry`, which is the same ask) undoes it. The two exist because the
questions differ — "do I want this installed here" versus "is this running right
now" — and a panel with one control would have to throw one of them away.

**They are orthogonal: the switch does not undo a stop.** Turning `enabled` back on
makes the package installed and available again, and it stays *stopped* until
something asks for it. A stop is a statement about this run, not a promise to stay
down until an unrelated switch moves; the two keys would otherwise argue, and the
walk would have to guess "the switch just came back on" from state it writes
itself. The row says so: enabled and stopped reads as idle (`stopped: true`), not
as disabled.

**Why it is a route and not `DELETE` or a release.** Releasing is a caller giving
back its own instance, and the reconciler is free to bring the extension up again
on the next pass — for a resident or forwarding template that is the very next
pass, so "stop" spelled as a release was a switch that sprang back. A stop records
the pause, so the walk leaves the extension alone; only an ask clears it.

A stop that lands while an attempt is still dialling wins: the attempt closes what
it built and reports idle, because the newer statement about this run is the
person's. `stopped` on the row is how a client knows which key to offer.

### `GET /api/extensions/batch`

The export: one TOML document holding the named extensions (`?names=a,b`), or
every stored one when no names are given. A name that no longer resolves is
skipped rather than failing the download, so a selection captured in a stale tab
still exports what remains.

```toml
[[extensions]]
name = "k8s"
description = "debug the cluster"
mode = "pipe"
command = "{{command}}"

[params.command]
type = "string"
help = "the program that serves MCP over the pipe"
```

The exported entry is the template, holes and `[params]` declarations included, and
never the values.

### `POST /api/extensions/batch`

The import: a document in exactly the shape the export produces. Every entry is
checked before anything is written, so a file that is not a set of templates imports
nothing: it must parse, and every hole it asks for must be declared. A document with
no holes is validated all the way, because nothing is missing from it and an
unloadable one would be a card that can only report itself broken. Names already in
use are renamed rather than overwritten — up to the first free `-N` suffix — and the
response lists them:

```
Response 201: { "imported": 2, "renamed": [ { "from": "docs", "to": "docs-2" } ] }
```

### One extension as an MCP endpoint: `/ext/{name}/stream`

`/stream` and `/sse` serve termcp's own surface — one tool, `term`, whose vocabulary is
the directive language. An MCP client that does not speak that language cannot reach
anything an extension provides through it. `/ext/{name}/stream` is the door for that
client: it answers with the EXTENSION's MCP server — the peer's own `initialize`
(`serverInfo`, `capabilities`, `protocolVersion`), its `tools/list` and its `tools/call`
— while termcp keeps the extension's lifecycle and policy. The client is configured with
one URL and never learns that termcp exists.

```
http://<this instance>/ext/<extension name>/stream
```

It is the streamable-HTTP transport (§1), one transport and one session per extension,
so the shape is the standard one:

| Request | What it does |
|---------|--------------|
| `POST` | one JSON-RPC message per request — a batch (a JSON array) is refused; the answer is the peer's own frame |
| `GET` | the SSE stream for what the peer sends on its own (notifications); it also counts as watching the extension, so the idle sweep will not reap it |
| `DELETE` | end this client's session |

The session is the `Mcp-Session-Id` header of the standard handshake: `initialize`
without one creates a session and returns the id, later requests echo it. An `initialize`
that carries an id this instance no longer knows is answered as a fresh handshake with a
new id (a client that never clears its id must not be locked out after a restart); any
other method naming a dead session is a `404`, which is the spec's signal to start over.

**Shape requirement: the extension must have an http channel.** The endpoint relays to
the extension's own MCP server through its channel, so the template must bring one up —
a `[[channel]]` with `kind = "http"` (the default channel is the one this route uses).
The two answers when it does not:

* template with channels, none of them http → `409`, the body names the channels it has
  and says to add one with `kind = "http"`;
* a legacy template whose endpoint is a top-level `url = …` (no `[[channel]]` list) has
  no channel process, so it gets the same `409` and the `call ext:<name> …` surface is its
  way in. Write the same endpoint as a `[[channel]] kind = "http"` entry to give it the
  route.

A request naming an extension that does not exist is a `404`; extensions are not started
by this route's existence alone, and a lazy one is brought up (bounded wait) on the first
request.

Example — a phone's MCP server reached through termcp, no port forward and no security
group:

```sh
curl -s -X POST http://localhost:18765/ext/uia/stream \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}'
```

```json
{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2024-11-05","capabilities":{"tools":{"listChanged":false}},"serverInfo":{"name":"uia2-mcp","version":"0.1.0"}}}
```

`protocolVersion` above is the PEER's, answered verbatim — a client negotiates against
the version the extension actually implements, not this library's constant. The reply
also carries `Mcp-Session-Id`; send it back on `tools/list` and `tools/call`, and open a
`GET` on the same URL with it to receive notifications.

### Extension events on the MCP endpoint

A client attached to the instance's own MCP endpoint (`/stream` or `/sse`) can ask to be
told what the extensions say, instead of holding one MCP session per extension against
`/ext/{name}/stream`:

| Custom method | Params | Answer |
|---------------|--------|--------|
| `termcp/subscribe` | `{"ext":"<name>"}` or `{"ext":"*"}` | `{"subscribed":[…],"from_now":…}` |
| `termcp/unsubscribe` | the same | `{"subscribed":[…]}` |
| `termcp/subscriptions` | none | `{"subscribed":[…],"delivered":n,"dropped":n}` |

Frames arrive as `notifications/termcp/ext` with
`{"extension":"<name>","method":"<the peer's own method>","params":{…}}` on the client's
listening `GET` stream; the peer's method name and payload are unchanged inside the
envelope, so a subscriber filters by what the peer called it. `*` also covers extensions
created after the subscription.

A subscription also keeps the peer alive: an event-only extension is never "used" in the
sense the idle window measures, so a watched extension is not reaped, and subscribing to a
lazy template that is not running starts it (the reply does not wait for the start — a peer
that cannot come up shows where peers always show, in `ls ext` and its retry state). A
client holding an open `GET` stream on `/ext/{name}/stream` counts as watching in the same
way: somebody is waiting for the next frame, which is the strongest evidence of use there
is, even though the reconciler only ever sees requests.

When the extension's channel ends — the process exited, or the template was changed —
subscribers receive `notifications/termcp/ext_state` with `{"extension":"<name>","state":"ended"}`.
That frame carries `state` and no `method`, so "the peer said something" and "the peer is
gone" cannot be mistaken for one another; the same event reaches a client attached to
`/ext/{name}/stream` as the end of its MCP session.

There is no replay: a frame that arrived while the client was not attached is gone, and
the subscribe answer says so in words rather than leaving it to be discovered. `dropped`
counts frames a subscriber could not take (no open `GET` stream, or not reading), which is
what makes "nothing happened" and "I lost events" different answers. A frame the peer
sends as a *request* is not relayed — the extension endpoint answers those with an error,
because nothing there accepts a server-initiated request.

## 15. The term entrance

### `POST /api/term`

One call, one command line: the REST shape of the same protocol the MCP `term`
tool serves. The body is that tool's argument object, the reply is the same
envelope, and the execution is the same call — a directive does not behave
differently because HTTP carried it.

Why this exists: a script, a CLI and an agent skill need a shape they can already
send. The alternative was eight endpoints whose output cursor, stream filter and
window semantics are all one directive's job here.

```
Request:  { "cmd": "ls", "bytes_limit": 0 }

Response 200:
{ "protocol": "TERM/1", "code": 200, "reason": "OK",
  "Path": "ls", "body": "(nothing is running)\n" }
```

For an attached CDP tab, send `{"cmd":"get a1f3 cdp:1@T1 text --limit 20"}`
with the page address returned by `open`. The same address accepts `url`, `html`,
`links`, `table`, `shot` and `health`. Text, markup and links default to 200 lines,
tables to 200 rows. Screenshots travel as image blocks on MCP. See `help get`
for capture options and the event domains used by health reports.

<!-- BEGIN termdoc: args -->
| `run` | Execute one shell line verbatim without DSL parsing, placeholders, or flags. Pair with `session` (one-shot pipe returning exit_code) or `shell` (existing interactive shell). Mutually exclusive with `cmd` |
| `session` | Target session id, channel (uses its session), or `use:<host>` for `run`: runs the line in a fresh pipe and returns `exit_code` + stdout. Mutually exclusive with `shell` |
| `shell` | Existing channel for `run` (e.g. `6a29:1`): types the line into that interactive shell so `cd`/env state persists (no `exit_code`). Mutually exclusive with `session` |
| `cmd` | Empty or omitted returns the guide (where am I, what can I do, what is here) — never an error. A `cmd` that is present but not a string is a 400: a command that was sent and did not survive the transport is not the same request as one never sent. The grammar itself: statements are separated by `;`, a newline, or `&` — `&` runs the statement it ends concurrently with the next one and is termcp's, so the shell never sees it; `&&`/`||` between two directives make the second conditional on the first — a branch the condition refuses still answers, 208 with `Error-Code: short_circuited` (`help reply`); `|` joining is only `read <source> … | write <target> …`, `call <peer> <tool> … | write <target> …` and `connect … | notify`; a reference ($1, $2, $NAME) is the WHOLE word it sits in and is never glued to a literal; quoting groups one word and is taken off it (`--title "a b"` is the value `a b`), while a PAYLOAD is the rest of the line as written — `notify "hi"` sends the quotes too; and shell text reaches the shell as ONE value through args/vars rather than spliced into the line. `help run` has the worked examples; `help args` has the reference spellings and the two tables; `help best-practices --errors` has the shapes that fail most. On the `term` CALL, `command` is accepted as an alias for `cmd` when `cmd` is absent (it is read as the command line and logged as `cmd`); sending both with different values is a 400, because two spellings that disagree are two commands. |
| `encoding` | The default charset for reads in this call, as `read --encoding` sets per statement. A byte that is not UTF-8 refuses the whole reply otherwise, which is the one thing a caller cannot work around from outside |
| `timeout` | Seconds to look (default 2; a pipe returns when its process exits, or when its output goes still after this call's bytes — a tenth of a second). 60 is the wait to stay under, not a wall: a longer window is allowed, and the reply says how long it waited. An upper bound on waiting, not a completion wait |
| `bytes_limit` | Bytes per slot (default 8192; `0` = the channel only, no bytes, otherwise at least 4 — a window narrower than one character cannot return one). 32768 is the size to stay under, not a wall: you are paying for the context, so a larger window is allowed and said so in the reply.
Two paths read `0` as "name the object, consume nothing" and answer 204 with `Content-Range: bytes */N` so the page can be priced before it is bought: a channel read, and a generated reply (a listing, `help`, `cdp protocol`).
A FRAME IS EXEMPT FROM THE WINDOW, because half a frame is not a smaller answer: `read <peer> --frame` and `call <peer>` inline a frame when it fits and answer a receipt (`Frame: N`, decodable with `read <peer> --at N`) when it does not, with `0` meaning the default 8192 rather than none; a `mcp recv` never reads with a window under 8388608, so a smaller number is raised to it. Everywhere else this is the per-slot ceiling and a reply that exceeded it says so (`Truncated`, `Content-Range`). |
| `lines_limit` | Lines per slot (default 200; `0` = no line limit). 2000 is the size to stay under, not a wall: a longer tail is allowed, and said so in the reply |
| `total_bytes_limit` | Cap for the whole reply (default 32768): the default is the size to stay under. Raising it is allowed — it is not a wall but YOUR budget for one reply, and only you can say what you are willing to read |
| `on_bytes_overflow` | `truncate` (default) or `fold` (return no bytes this time) |
| `on_lines_overflow` | `truncate` (default) or `fold` (return no bytes this time) |
| `learn_mode` | Attach each directive's usage line once per reply |
| `dry_run` | Parse and validate `cmd` without executing. Substitutes `$1`/`$NAME` and expands aliases, then stops before dispatch: connects to nothing, creates no sessions, produces no audit spans, and bounds no wait. Each statement is ONE slot, in statement order: `Verdict: valid-syntax` or `invalid`. NOTHING IS RESOLVED and nothing is evaluated: a session that does not exist is still valid-syntax, the pair folds to the handle before `Target:` echoes it (`key a1f3 1 enter` answers `a1f3:1`), and `&&`/`||`/`&` leave no mark on the slots. WITH NO `cmd` IT ALSO PREVIEWS THE `run` SHORTCUT (`run` plus `session`/`shell`): the answer is `Verdict: valid-syntax`, `Target: <session>`, `Expanded: <the line>`, `Path: run <target> <line>`. THE PARSER's refusals answer here (unknown verb or flag, a glued or undefined reference, an unused value, `--local-path` on a write), AND SO DO THE SIX RULES THE LINE ALONE DECIDES — a `key` name outside the enumerated set, `--on` beside a `|` that starts the session, `--local-path` without `--mode file` (and `--mode file` without it), `ls --json`/`--tools` on anything but `ls ext` (and both together on it) and `--all` on an ls shape that does not read it, notify's `--quiet` without `--show`, `--show` without `--on` and a `--level` outside its four words, and any flag on `create`/`edit ext` that is not a document field. Everything else a verb refuses is about STATE: a refusal the HANDLER makes (`close <handle> --all`, `rm --dead --force`, `help --errors` with no page, `ls <session> <index>`) is only answered by a real call. So valid-syntax is a statement about the LINE, not a promise the verb will act. Secrets are never echoed in `Expanded:`, and only an ACCEPTED statement carries one. **Off by default** |
| `structured_content` | Also send the JSON projection as `structuredContent`. **Off by default**: the two projections carry the same bytes, so the JSON copy is a duplicate a human sees on every call. Pass `true` for a client that reads structured content |
| `content` | Send the rendered text projection. **On by default**. `content:false` with `structured_content:true` answers with `structuredContent` only; `content:false` alone is refused, because a reply with neither projection carries nothing |
| `args` | The values for references in `cmd`, in either of the two shapes the substitution engine has: an **array** is positional (`$1`, `$2`, …; 1-based, `$0` refused, `${10}` for ten or more) and an **object** is named (`$NAME`), which is what carries a JSON frame without writing it as a quoted string — `call s1:0 $FRAME` with `args: {"FRAME": {"jsonrpc":"2.0","method":"ping"}}`. A digit-only key is refused: `$1` is positional, so `args: {"1": …}` would name something no reference can reach. **A string is sent verbatim; every other JSON value is sent as its compact JSON text** (`{"a": 1}` → `{"a":1}`, `3` → `3`, `true` → `true`). Nothing quotes or escapes a string — if you want one word, write the quotes inside the value. **A `$NAME` inside a value is DATA**: the grammar reads `cmd` and never the values, so a literal `$TEXT` or `${A}` written inside a value is sent as those characters. The reference must BE the payload: the value is the shell line and cmd is DSL, so a reference beside other shell text is refused rather than guessed at. A `$` IN `cmd` IS A REFERENCE ONLY WHILE ITS OWN TABLE IS IN USE: `$NAME` while a named table (`vars`, `secrets`, or `args` as an object) holds anything, `$1` while `args` is an array with an element in it — with that table empty the word passes through as those characters, which is how a shell line keeps its own `$HOME`; a flag's value is in `cmd` too, so `--grep $FOO` with no named table is the literal pattern `$FOO`. EVERY value must be referenced by cmd — WITH ONE EXCEPTION THAT IS THE COMMON CASE: a `call` that writes no `$` at all takes the table AS the frame, in ONE of two spellings — one object in `args` is the frame itself, or the named entries (`args` as an object, and `vars`) merge into the frame key for key; they do not combine — because there the table is not an argument list waiting to be named, it is the request. Anywhere else a value nothing names is refused before anything runs, because a dropped argument is invisible in the reply. A name may appear in `args`, `vars` or `secrets` but never twice. **These values ARE recorded in the server log** — as is anything typed literally into `cmd`. A password or a token belongs in `secrets` |
| `vars` | Named values for `$NAME` in `cmd`. The same mechanism as `args` under another spelling — the position decides the insertion, never which table named the value — so a `$NAME` that is the whole payload and a `$1` that is the whole payload behave identically, INCLUDING the value rule: **a string is sent verbatim, every other JSON value as its compact JSON text**, so a frame can be `vars: {"F": {"jsonrpc":"2.0"}}` as well as `args: {"F": {…}}`. Prefer `args` for a frame when the call is a peer call: that is the spelling the pages and the practice list use, and one shape for one job is easier to get right than two. Every name must be referenced by cmd: an unused entry is refused before anything runs, and so is a `$NAME` this table does not define — EXCEPT in a `call` that writes no `$` at all, where the table IS the frame and merges key for key (the two spellings do not combine: one object in `args` is the frame itself, `help call`). **These values ARE recorded in the server log**, which is what makes the log a faithful record of the call: a value that must not be written down belongs in `secrets` instead |
| `secrets` | Named values for `$NAME` in `cmd`, expanded exactly like `vars` and refused on the same rules (unused names, undefined names, one name in both tables). The ONE difference is the record: the server log names which secrets were passed and never writes their values, and a reply echoes the reference `$NAME` rather than the value — while `vars` is logged and echoed verbatim. That is the whole mechanism — there is no pattern matching and no guessing, because a redactor that recognises `-p` and misses `--password` is worse than none: it reports safety it does not have. So a caller that does not want a value on disk says so by where it puts it. Note that a secret expanded into a command line is still echoed back by the remote shell, and that echo is the channel's own transcript — the terminal cannot be asked to hide what it printed |
<!-- END termdoc: args -->

Numeric arguments inside `cmd` use inclusive integer ranges. Omit an optional
argument for its default. Out-of-range values return `400`.

| Directive | Argument | Range | Default |
| --- | --- | --- | --- |
| Directory read | `--limit` | 1-10000 | 200 entries |
| Directory read | `--depth` | 1-10 | 1 level for listings, 5 for searches |
| File search | `--grep-limit` | 1-5000 | 200 matches |
| File search | `--context` | 0-20 | 0 lines per side |
| `notify` | `--for` (`duration_seconds`) | 1-86400 | 10 seconds, or `--sticky` until dismissed |
| PTY creation and `resize` | `rows`, `cols` | 1-4096 each | 24 by 80 on creation. `resize` requires both |
| Host creation and edits | `--port`, `--jump-port` | 1-65535 | 22 on creation |
| Host creation and edits | `--dial-timeout-seconds` | 1-600 | 30 seconds on creation. The handler applies the same range to `jump_dial_timeout_seconds` |
| `open` forward | `--local-port`, `--remote-port` | 1-65535 | Omit `--local-port` for a free local or dynamic listener. Remote forwarding requires both ports |

The window parameters are identical to the tool's, with the same names and the
same defaults — they bound what comes back, never what the command does.

`content` and `structured_content` are two switches over the same rule: a reply has
two projections, and each one is sent only if asked for. `content` is on by default
(rendered text) and `structured_content` is off by default (its JSON twin), so a
normal call sends one projection. A program consumer that parses the JSON declines
the duplicate with `content:false`; combined with `structured_content:true` it gets
the JSON alone. Asking for NEITHER is a 400, because a reply that carries no bytes
is a mistake spelled as a request.

REST always returns the JSON envelope as its body — the text is the optional extra
there — so on that entrance `content:false` omits the `X-Termcp-Text` header and
never empties the reply. One rule, two entrances.

**Statements.** `;` separates statements and each gets its own slot: `help; ls`
answers twice. `&&` and `|` stay inside one statement (that is one command).

**Status codes and slots.** The status code answers for the REQUEST. A command
that failed is a 2xx with a failing slot, so a batch keeps the slots that
succeeded:

```
$ curl -sS -X POST localhost:18765/api/term -d '{"cmd":"ps; help"}'
{ "slots": [ { "code": 200, … }, { "code": 200, … } ] }
```

A reply where every slot failed reports the first slot's code instead, so `curl
-f` still distinguishes a typo from a working call. A single-slot reply is a bare
object; several arrive wrapped in `{"slots": [...]}` — the same two shapes the
tool's `structuredContent` uses.

The rendered form (what the MCP text projection shows the model) rides along as
`X-Termcp-Text`, newlines escaped. It is a convenience for a human reading a
`curl` call. The preview is limited to 4096 bytes after escaping. For longer
values, `X-Termcp-Truncated: true` marks the preview and `X-Termcp-Text-Length`
gives the full escaped byte count. The JSON body stays complete.

**Admission.** This entrance asks the same capability table as the tool surface:
a session whose template does not grant an operation is refused with `403` and
the same text, and review mode holds the same operations. The one thing the
entrance changes is what the record says — the review queue `source` and the
transcript's input status report `rest` instead of `mcp`, so a reviewer reads who
actually asked.

```bash
curl -sS -X POST localhost:18765/api/term \
  -H 'X-Termcp-Namespace: my-agent' \
  -d '{"cmd":"ps; read a1f3:1 --tail 20"}'
```

`X-Termcp-Namespace` is read here exactly as the MCP transports read it. Without
it a caller is the operator.

### Caller namespace

Several agents on one instance share one session registry by default, so two of
them easily reach each other's terminals. The header namespaces a caller:

```
X-Termcp-Namespace: alice
```

| Behaviour | Not declared | Declared `alice` |
|-----------|--------------|------------------|
| `ls` | every non-infrastructure session | only sessions `alice` opened |
| `pipe` / `pty` (new session) | an ordinary session | the session is tagged `ns:alice`, persisted in its manifest |
| Operating by channel | any session (including an extension's, when the channel is in hand) | only `ns:alice`, otherwise `forbidden` |
| Extension / infrastructure sessions | reachable with a channel | refused |

A caller that declares nothing is the **owner** — the browser, the stdio bridge,
an agent that set no header — not a tenant: it keeps the ordinary behaviour. The
feature exists to stop two agents colliding, not to hide an agent from the owner.

Names are letters/digits/`-_.`, at most 64 characters. An invalid value is
**refused** rather than silently treated as "no namespace": degrading to the
shared view is the opposite of what the caller asked for, so a bad claim
isolates instead. The `ns:` prefix is internal — send the bare name.

**Errors.** A malformed body is a `400` carrying the same envelope, so a caller
reads one format whether it mistyped JSON or a directive. An unknown directive
answers `400` with `Error-Code: unknown_directive` and the whole directive table
in `Usage` — the same reply the tool gives, because it is the same parser.
