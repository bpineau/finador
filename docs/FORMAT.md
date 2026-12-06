# The finador file format (v3)

This is the open, implementation-grade specification of the encrypted file finador
reads and writes. It is precise enough to build an independent reader/writer (for
example a native Android client) without looking at finador's source. Every detail
below was checked against the reference implementation in
`internal/store/{header,record,log,store,merge,cache}.go` and `internal/domain/id.go`.

The format uses only universal primitives - **AES-256-GCM**, **Argon2id**,
**HKDF-SHA256**, **base64**, **gzip**, **UTF-8 JSON** - so it is implementable on
any platform (Android/Kotlin, iOS/Swift, web/WASM, …).

If anything below disagrees with the code, the code wins; please report it.

---

## 1. Overview

A finador ledger is an **append-only, encrypted, line-oriented text journal**:

- **Line 1** is a clear (unencrypted) JSON header carrying the format version, the
  Argon2id parameters, the salt and a random file id. It is authenticated (its
  bytes feed every record's AAD) but not secret.
- **Lines 2 … N+1** are records, one per line, each a base64 string of
  `nonce ‖ AES-256-GCM(plaintext, AAD)`. Records are **chained**: each record's AAD
  includes the previous record's authentication tag, so reordering, dropping or
  splicing records breaks decryption.
- **The last line** is an authenticated head/trailer that commits the record count
  and the final tag, so truncating the file (dropping trailing records) is detected.

The file is **git-sync-friendly**: a writer re-emits unchanged record lines
byte-for-byte and only appends new records, so a small logical change is a small
diff on disk (see §6). Copies of the same ledger that diverged on two machines
reconcile losslessly with the merge algorithm of §6.5.

The **market quote cache** is **not** part of this file. It lives in a separate,
regenerable local sidecar (§7) and must never be written into the synced ledger.

The reference default path is `~/.local/share/finador/finador.fin`
(`$XDG_DATA_HOME/finador/finador.fin` when set), but the format is independent of the
filename. (finador's own tooling gitignores `*.fin`; the committed sample in this
spec is named `sample.ledger` for that reason.)

### 1.1 Reading a file, end to end (pseudocode)

Everything a reader does, in order; each step is specified in the section cited:

```
lines    = split(trim_trailing_newlines(file_bytes), "\n")   # §3.4
header   = parse_json(lines[0]); validate bounds             # §3.1, §2.2
hdrHash  = SHA256(raw bytes of lines[0])                     # §3.1
master   = Argon2id(password, header.salt, t, m, p, 32)      # §2.1
keyLog   = HKDF-SHA256(master, salt=nil, "finador-ledger-v2", 32)

prevTag  = 16 zero bytes
records  = []
for seq in 1 .. len(lines)-2:                                # lines[1..N] are records
    raw   = base64_decode(lines[seq])
    nonce, ctAndTag = raw[0:12], raw[12:]
    aad   = hdrHash ‖ uint64_be(seq) ‖ prevTag               # §3.2
    plain = AES-256-GCM-open(keyLog, nonce, ctAndTag, aad)   # failure ⇒ bad password/corrupt
    records.append(parse_json(plain))                        # envelope {"k","ts","d"}, §4
    prevTag = last 16 bytes of ctAndTag

head = open last line with AAD = hdrHash ‖ "finador-head" ‖ uint64_be(N)   # §3.3
verify head.count == N and head.head == prevTag (or zeros when N == 0)

book = fold(records)                                         # replay, §5
```

Any base64, GCM or count/tag failure must surface as the single indistinguishable
"bad password or corrupt file" error (§2.3). An unknown header `v` or record `k`
is a distinct "unsupported format" error (§8).

**Storage location is out of scope.** finador can keep this exact file in a local path
or in a private GitHub repository (synced via the Contents API, one commit per save).
Either way the bytes and the format are identical - the remote is only a transport. A
reimplementation needs only to read/write these bytes; how they are stored or synced is
not part of this format.

---

## 2. Cryptography

### 2.1 Key derivation - Argon2id + HKDF-SHA256

A single master key is derived from the passphrase with **Argon2id**, then split
into two independent 32-byte subkeys with **HKDF-SHA256**.

```
master   = Argon2id(password, salt, t, m, p, keyLen=32)
keyLog   = HKDF-SHA256(ikm=master, salt=nil, info="finador-ledger-v2", L=32)
keyCache = HKDF-SHA256(ikm=master, salt=nil, info="finador-cache-v2",  L=32)
```

- `password` is the UTF-8 bytes of the passphrase.
- `salt` is the 16-byte `salt` field from the header.
- `t`, `m` (in **KiB**), `p` are the header's `t`, `m`, `p` fields.
- Argon2id output length is **32 bytes**.
- HKDF uses **SHA-256**, an **empty (nil) salt**, and the literal info strings
  exactly as shown - bytes of the ASCII strings **`finador-ledger-v2`** and
  **`finador-cache-v2`** (note: the `-v2` suffix is historical and did not change
  with the v3 record schema). Output length **32 bytes** each.

`keyLog` encrypts/decrypts the ledger records and head. `keyCache` encrypts the
sidecar cache only (§7).

### 2.2 Argon2id parameters and bounds

The default parameters a fresh file is created with:

| Param | Header field | Default | Meaning |
|---|---|---|---|
| time / iterations | `t` | `3` | Argon2 passes |
| memory | `m` | `65536` | KiB (= 64 MiB) |
| parallelism | `p` | `min(4, NumCPU)` | lanes |

The parameters **travel inside the header** of every file, so any file is
self-describing and decryptable with only the passphrase.

A reader **must enforce these bounds before deriving the key** (the parameters are
read from an unauthenticated header; strict bounds stop a forged header from causing
a panic or a memory bomb):

```
kdf  == "argon2id"
1     <= t <= 16
8     <= m <= 1048576        (m in KiB, i.e. <= 1 GiB)
1     <= p <= 16
len(salt) == 16
len(id)   == 16
```

A file whose parameters fall outside these bounds must be rejected without
attempting key derivation.

### 2.3 Symmetric cipher

**AES-256-GCM** (96-bit nonce, 128-bit tag). Each sealed line is
`base64( nonce[12] ‖ ciphertext ‖ tag[16] )` where the Go GCM convention appends the
16-byte tag to the ciphertext (so the trailing 16 bytes of the GCM output are the
tag). Nonces are fresh random 12 bytes per record.

A wrong passphrase and a tampered file are **indistinguishable by design**: both
surface as the same "bad password / corrupt file" error.

---

## 3. File layout & framing

### 3.1 Header (line 1, clear JSON)

```json
{"fmt":"finador-ledger","v":3,"kdf":"argon2id","t":3,"m":65536,"p":4,"salt":"<base64 16 bytes>","id":"<base64 16 bytes>"}
```

| Field | Type | Notes |
|---|---|---|
| `fmt` | string | always `"finador-ledger"`; a file whose `fmt` differs is not a finador file |
| `v` | int | format version, currently **3**; a reader MUST refuse an unknown `v` (§8) |
| `kdf` | string | always `"argon2id"` |
| `t` | int | Argon2id time/iterations |
| `m` | int | Argon2id memory in **KiB** |
| `p` | int | Argon2id parallelism |
| `salt` | string | base64 (standard, padded) of 16 random bytes |
| `id` | string | base64 (standard, padded) of 16 random bytes - the file's stable identity, used only to name the sidecar cache |

`salt` and `id` are standard base64 (the default of Go's `encoding/json` for
`[]byte`): standard alphabet, **with** `=` padding.

The **exact bytes of this line** (the UTF-8 JSON, no trailing newline) are hashed
with SHA-256 to produce `hdrHash`, the 32-byte AAD prefix used by every record and
the head. Editing any byte of the header therefore breaks decryption of the whole
file.

> Implementation note: the reference writer emits the header keys in the order
> above. Readers must not rely on key order - parse it as JSON. The `hdrHash` is
> computed over the **literal on-disk line bytes**, so a reader must hash the raw
> first line rather than a re-serialized form.

### 3.2 Record lines (lines 2 … N+1)

Each record line is:

```
base64_std( nonce[12] ‖ AES-256-GCM(plaintext, AAD) )
```

- `nonce` - 12 random bytes.
- The GCM output is `ciphertext ‖ tag[16]`.
- `plaintext` - the UTF-8 JSON of one record envelope (§4).
- base64 is **standard alphabet, padded**.

**Record AAD** (these are the *exact bytes*, concatenated, no separators):

```
AAD_record(seq) = hdrHash[32] ‖ uint64_big_endian(seq) ‖ prevTag[16]
```

where:

- `hdrHash` = `SHA-256(header-line-bytes)` (32 bytes).
- `seq` = the record's 1-based position (the first record is `seq = 1`), encoded as
  an 8-byte big-endian unsigned integer.
- `prevTag` = the 16-byte GCM tag of the **previous** record. For the **first**
  record (`seq = 1`), `prevTag` is **16 zero bytes**.

The "tag" used for chaining is the trailing 16 bytes of the previous record's GCM
output (i.e. the last 16 bytes of its `ciphertext ‖ tag`).

### 3.3 Head / trailer (last line)

The last line is an authenticated trailer:

```
base64_std( nonce[12] ‖ AES-256-GCM(headPlaintext, AAD_head) )
```

**Head plaintext** (JSON):

```json
{"count":N,"head":"<base64 of tag of record N>"}
```

- `count` = the number of records `N`.
- `head` = the 16-byte GCM tag of the **last** record (`seq = N`), base64-encoded
  (standard, padded). When the file has **zero** records, `head` is the 16 zero
  bytes (`lastTagOrZero`).

**Head AAD** (exact bytes):

```
AAD_head = hdrHash[32] ‖ "finador-head" ‖ uint64_big_endian(count)
```

where `"finador-head"` is the 12 ASCII bytes `66 69 6e 61 64 6f 72 2d 68 65 61 64`,
and `count` is the same `N` as in the plaintext, big-endian uint64.

On read, a reader recomputes everything and verifies all three of:
the head decrypts under `AAD_head`, its `count` equals the number of records it
actually read, and its `head` equals the tag of the last record. Any mismatch ⇒
reject (truncation / tampering detected).

### 3.4 Whitespace

Lines are separated by a single `\n`. The reference reader trims trailing newlines
before splitting. There is no BOM. The whole file is UTF-8.

---

## 4. Record envelope & kinds

### 4.1 Envelope

Every decrypted record plaintext is a JSON object:

```json
{"k":"<kind>","ts":"<RFC3339Nano>","d":{ … }}
```

| Field | Type | Notes |
|---|---|---|
| `k` | string | record kind (enumerated below) |
| `ts` | string | creation timestamp, RFC 3339 with nanoseconds, UTC (e.g. `2026-06-13T13:36:03.896575Z`). Stamped when the record is first written; part of the sealed plaintext. Used as the ordering / last-writer-wins key for merge. **Compare it as a parsed instant, not as a string**: RFC 3339 renders a whole second without a fractional part (`…03Z`), which sorts *after* a later fractional instant of the same second under a byte compare (`'Z' > '.'`). A merge that ordered lexically could elect the older write. |
| `d` | object | the payload, schema depends on `k` |

The entity's own `id` lives **inside `d`**, not in the envelope.

`k` is one of: **`acct`**, **`acct-del`**, **`asset`**, **`asset-del`**,
**`config`**, **`tx`**, **`tx-edit`**, **`tx-del`**, **`label`**, **`label-del`**.

### 4.2 Identifiers (`id`)

Every entity (account, asset, transaction, label) carries an `id`: an **opaque,
non-empty string, unique within its entity class** for the whole life of the
ledger, never reused (a tombstoned id stays burned). A reader must treat ids as
opaque - compare them byte-for-byte, never parse meaning out of them.

The canonical generator is `domain.NewID`:

```
raw[14] = uint48_big_endian(unixMillis)  ‖  rand[8]
id      = crockfordBase32_lowercase_nopad(raw)
```

- `unixMillis` is the current Unix time in **milliseconds**; only its **low 6 bytes**
  are kept (a 48-bit big-endian prefix). Concretely: take the 8-byte big-endian
  encoding of the uint64 millis, drop the top 2 bytes, keep the next 6.
- `rand[8]` is 8 bytes that a reader must treat as unpredictable. They are
  cryptographically random for the first id a process mints in a given
  millisecond; see the monotonic rule below for the ones that follow.
- The 14-byte buffer is encoded with **Crockford base32**, **lowercase**, **no
  padding**, using the alphabet:

  ```
  0123456789abcdefghjkmnpqrstvwxyz
  ```

  (Crockford base32 excludes `i`, `l`, `o`, `u`.)
- 14 bytes → **23 characters** (`ceil(112 / 5)`).
- The time prefix makes ids **lexicographically sortable by creation time**; the 64
  random bits make them collision-free across machines, with no shared sequence to
  reimplement.

Example real id: `06fc2cjx2bvtjjxmtmcj2wg`.

**Monotonic within one process (ULID-style).** The millisecond clock is far too
coarse for a burst: a broker-statement import, an `export --script` replay or a
bulk entry mints hundreds of records inside one tick. With a fresh random tail
each time, their relative order would be drawn at random - and then frozen in
the ledger, because transactions are replayed in `(date, id)` order (§5). A
statement holding a same-day buy and a same-day sell would then be replayed
either way round, which moves the average-cost basis and everything computed
from it.

So a writer that mints several ids in sequence **should** make them increase in
minting order:

1. Read the clock. If its millisecond is **strictly greater** than the last id
   minted by this process, emit `uint48(millis) ‖ rand[8]` as above.
2. Otherwise (same millisecond, or a clock that stepped backwards), **reuse the
   last id's 14-byte buffer and increment its 8-byte tail by one**, as a
   big-endian unsigned integer. An all-ones tail carries into the timestamp
   prefix: the next millisecond, with a fresh random tail (it takes 2^64 ids
   inside one tick to reach).

The generator is thread-safe: the read-modify-write of that last value is
serialized.

What this does and does not promise:

- Ids keep **exactly** the same length, alphabet, timestamp prefix and wire
  form. Nothing about the format changes, and ledgers written before this rule
  stay valid.
- The guarantee is **local to one writing process**, and nothing records it.
  Two devices, two runs of the same binary or a merge of both interleave as
  they always did.
- A reader **must not** assume monotonicity, must not assume the tail is
  uniformly random, and must not derive a sequence number, a count or an
  ordering promise from an id. Ids stay **opaque**: the only ordering a reader
  may rely on is the one §5 states, `(date, id)` compared byte-for-byte, and
  the only identity test is byte equality.

A writer may exceptionally use another scheme when determinism is the point: the
reference CSV importer and the IBKR importer (`--create-missing`) give an
auto-created asset the lowercase slug of its imported reference (e.g. ticker
`CW8.PA` → id `cw8-pa`), so the same import run on two machines converges on
**one** asset instead of two random ids that merge would keep as duplicates.
Random `NewID` remains the default everywhere else.

References (a transaction's `account` / `asset`) store the **id**. Display resolves
id → human name; input accepts a name, alias, ticker, ISIN or **id prefix**. That
short-reference convenience is a UI affordance, not a format rule, and the
monotonic rule above narrows it: records minted back to back differ in their last
character alone, so a prefix short enough to type only discriminates records that
are not neighbours. An ambiguous prefix must be reported, never resolved.

### 4.3 Payload (`d`) schemas

These reflect the actual JSON produced by the Go domain types (custom
`MarshalText` means several enums and the tax rule serialize as **strings**, and
decimals serialize as **strings**).

#### `acct` - create/update an account (folds an upsert by `id`)

```json
{"id":"<id>","name":"PEA Zephyr","ccy":"EUR","tax":"gains:18.6%","aliases":["pea"]}
```

| Key | Type | Notes |
|---|---|---|
| `id` | string | account id |
| `name` | string | free-form display name |
| `ccy` | string | 3-letter currency code |
| `tax` | string | tax rule (see below); always present |
| `aliases` | string[] | optional; omitted when empty |

**`tax`** is a **string**, one of: `"none"`, `"gains:N%"`, `"value:N%"` (e.g.
`"gains:18.6%"`, `"value:20%"`). `gains` taxes `max(0, value − contribution basis)`;
`value` taxes the whole value; `none` taxes nothing. The percentage is the rate
times 100 (the stored rate is a fraction, rendered back as a percentage; e.g. a
18.6% rule round-trips as `"gains:18.6%"`).

#### `acct-del` - delete an account

```json
{"id":"<account-id>"}
```

#### `asset` - create/update an asset (upsert by `id`)

```json
{"id":"<id>","kind":"security","name":"CW8.PA","ticker":"CW8.PA","isin":"LU…","aliases":["cw8"],"ccy":"EUR","group":"equities/world","withholding":0.15}
```

| Key | Type | Notes |
|---|---|---|
| `id` | string | asset id |
| `kind` | string | **`"security"`** or **`"property"`** |
| `name` | string | display name |
| `ticker` | string | optional; Yahoo symbol for a security (e.g. `CW8.PA`) |
| `isin` | string | optional |
| `aliases` | string[] | optional |
| `ccy` | string | quote/value currency |
| `group` | string | optional hierarchical path, e.g. `equities/us/tech` |
| `withholding` | number | optional float in `[0,1]`; source-tax rate applied to **automatic** dividends |

`kind` is a **string**, not a number. (Internally `security = 1`, `property = 2`,
but the wire form is the text via `MarshalText`.)

#### `asset-del` - delete an asset

```json
{"id":"<asset-id>"}
```

#### `config` - set a config key (folds into a key→value map)

```json
{"key":"default-account","value":"pea-zephyr"}
```

Both `key` and `value` are strings. Known keys include `currency`, `risk-free`,
`keychain-ttl`, `default-account`, but the map is open.

#### `tx` - create a transaction · `tx-edit` - replace it (both upsert by `id`)

`tx` and `tx-edit` carry the **same payload schema**; the kind only signals to a
reader whether this is a first write or a correction. The fold treats both as an
upsert by `id`.

```json
{"id":"<id>","date":"2024-01-20","account":"<account-id>","asset":"<asset-id>","kind":"buy","qty":"20","amount":{"amount":"9000","ccy":"EUR"},"note":"…","importHash":"…"}
```

| Key | Type | Notes |
|---|---|---|
| `id` | string | transaction id |
| `date` | string | civil day `YYYY-MM-DD` (no time, no zone). This is the **business** date; ordering for display uses it. |
| `account` | string | account **id** |
| `asset` | string | asset **id**; optional - **omitted for pure cash** (deposit/withdraw/cash statement) |
| `kind` | string | one of **`buy`, `sell`, `dividend`, `fee`, `deposit`, `withdraw`, `statement`** |
| `qty` | string | decimal as string; `"0"` when not applicable (cash, statement). Always non-negative - `kind` carries direction. |
| `amount` | object | `{"amount":"<decimal string>","ccy":"<3-letter>"}` - always non-negative |
| `note` | string | optional |
| `importHash` | string | optional; external-import idempotency fingerprint (§4.5) |

`kind` is a **string**. The CLI's `cash deposit/withdraw` map to `deposit/withdraw`;
`cash set` and `asset set` both record a `statement` (a `statement` with an `asset`
is a property/holding valuation; without an `asset` it is an account cash balance).

#### `tx-del` - delete a transaction

```json
{"id":"<tx-id>"}
```

#### `label` - tag a position (upsert by `id`)

A label tags a **position** - a specific (account, asset) couple - with a
free-form name. Each assignment is its **own random-id entity**, so a pair can
carry any number of labels, and two machines tagging the same pair union with no
conflict (each adds a distinct id).

```json
{"id":"<id>","account":"<account-id>","asset":"<asset-id>","name":"retraite"}
```

| Key | Type | Notes |
|---|---|---|
| `id` | string | label id (its own `domain.NewID`) |
| `account` | string | account **id**; currently required |
| `asset` | string | asset **id**; currently required |
| `name` | string | free-form label name |

`account` and `asset` are **both required** today. An empty value is **reserved
for a future "wildcard"** (empty `account` = all accounts, empty `asset` = all
assets); adding that meaning later is additive and needs no new kind. The fold
treats `label` as an upsert by `id`.

#### `label-del` - remove a label

```json
{"id":"<label-id>"}
```

### 4.4 Decimal & money encoding

Monetary amounts and quantities are exact decimals serialized as **JSON strings**
(`shopspring/decimal`): `"9000"`, `"20"`, `"42.50"`. A reader should parse them as
arbitrary-precision decimals, not floats. `Money` is the object
`{"amount":"<decimal>","ccy":"<currency>"}`.

### 4.5 External references: `importHash`

`importHash` is the transaction's **external reference**: an opaque,
writer-chosen string that fingerprints the outside-world event a transaction was
imported from, so replaying the same source never duplicates it.

- **Dedup rule**: before creating a transaction from an external source, skip it
  if any live transaction already carries the same `importHash`. This is the only
  meaning of the field; it is never displayed and never parsed.
- **Choosing a value**: anything stable per source event. The reference CSV
  importer uses a content hash (first 8 bytes of the SHA-256 of
  `date|kind|account|asset|qty|amount|ccy|note`, hex). A broker-statement
  importer should prefer the broker's own transaction id, namespaced to avoid
  cross-broker collisions - e.g. `meridia:8451327`. Namespacing matters because
  the dedup scan is global across all transactions. A broker's own id is often
  unique only inside one section of its statement (trades and cash transactions
  are numbered from separate sequences), so the section belongs in the
  namespace too - e.g. `meridia:trades:8451327` next to
  `meridia:deposits-withdrawals:8451327`.
- **Edits preserve it**: correcting an imported transaction (a `tx-edit`) must
  carry the `importHash` through unchanged - an edit is not a re-import, and
  dropping the fingerprint would resurrect the transaction on the next replay of
  the same statement.
- **Deletes burn it only while the tombstone folds**: the dedup rule only sees
  *live* transactions, so a deleted import reappears if its statement is replayed.
  The reference implementation accepts this (deleting an imported line and
  re-importing the same file is explicitly "start over").
- Hand-entered transactions simply omit the field.

---

## 5. Replay (fold) semantics

A reader reconstructs the materialized portfolio ("Book") by folding the records
**in file order** (= append order = the `seq` order from §3). State is three
id-keyed collections (accounts, assets, transactions) plus a config map:

| `k` | effect |
|---|---|
| `acct` | upsert account by `id` (replace if present, else append) |
| `acct-del` | remove account with that `id` |
| `asset` | upsert asset by `id` |
| `asset-del` | remove asset with that `id` |
| `config` | set `config[key] = value` |
| `tx` | upsert transaction by `id` |
| `tx-edit` | upsert transaction by `id` (same as `tx`) |
| `tx-del` | remove transaction with that `id` |
| `label` | upsert label by `id` |
| `label-del` | remove label with that `id` |

There is **no derived numbering**: ids are self-assigned at creation, so nothing
else is reconstructed during the fold. All higher-level state (positions, cost
bases, tax bases, value series) is recomputed afterward from the folded
transactions - it is never stored.

That recomputation walks the folded transactions in **`(date, id)` order**, the
`id` compared byte-for-byte as the opaque string it is (§4.2). Two records of
the same day are therefore separated by their ids alone, and the order decides
average-cost bases and everything drawn from them - which is why a writer
minting a burst of ids keeps them increasing (§4.2, "Monotonic within one
process").

Because every correction is just another record that supersedes or tombstones an
earlier one, history is never rewritten in place; editing or deleting an old entry
appends a small record.

An unknown `k` must be treated as a hard error (§8) - never silently skipped.

---

## 6. Writing

### 6.1 Diff-on-save (append-only, byte-stable prefix)

A writer keeps the verbatim base64 line of every record it has already persisted.
On save it:

1. Computes the **diff** between the last-persisted snapshot and the current Book,
   producing the minimal set of new records (a created/changed entity ⇒ a fresh
   record; a removed entity ⇒ a `*-del` record). Order within a save: `config`,
   then accounts (and account deletes), then assets (and asset deletes), then
   transactions (`tx` for new, `tx-edit` for changed) and transaction deletes,
   then labels (and label deletes) - definitions before references. (A reader
   never depends on this order: the fold is by id and every record carries its
   own `ts`; the order only keeps a single save's diff tidy.)
2. **Re-emits all existing record lines byte-for-byte**, then appends the new
   sealed lines continuing the hash chain (each new record's `seq` continues from
   the existing count; its `prevTag` is the running last tag).
3. Each **new** record is stamped with the current UTC time in `ts` at save time.
4. Re-seals the head/trailer for the new total count. The Go writer skips
   the write when an existing ledger has no changes, preserving its trailer
   and the preceding backup.

This is what makes the on-disk file an append-only journal: unchanged lines are
identical across saves, so syncing (e.g. git) sees a minimal diff.

### 6.2 Atomic write

The writer creates a private temporary file in the same directory, writes and
syncs it, then closes it. It keeps the
existing file as `<path>.bak` (a hard link, so `path` never goes missing; a rename
where links are unsupported), then `rename(tmp, path)` and `fsync` the directory.
The `.bak` is the previous full version.

### 6.3 Optimistic concurrency + lock

- A short **advisory file lock** (`flock(LOCK_EX)` on `<path>.lock`) serializes the
  critical section of a save across processes (no-op on platforms without flock).
- **Optimistic concurrency** in the Go writer uses a SHA-256 digest of the
  exact ledger bytes read at open. Under the lock each save or reseal
  checks that the current bytes match. A deleted or replaced file raises a
  conflict. A new ledger requires an absent destination under the same lock.

### 6.4 Compaction

A writer may **compact**: keep only the latest record of every entity (the one the
fold ends on), **with its original `ts` and payload**, ordered by `ts` instant and
re-sealed as a fresh chain. A deleted entity keeps its tombstone. Both rules
matter to §6.5: a fresh `ts` would let compacted old content win over a newer
edit made on another copy, and a dropped tombstone would let a stale copy
resurrect the entity. This is a full-file rewrite and is rarely needed; it
discards superseded history only.

### 6.5 Merging diverged copies

Two copies of the **same ledger** (same header `id` - refuse to merge otherwise)
can diverge when edited on two machines. Merge reconciles them losslessly; both
reference implementations (Go and Android) follow exactly this algorithm, and any
other implementation must too, or the same pair of files would merge differently
on different devices:

1. **Group** every record from both files by entity key `(class, entity-id)`,
   where the class unifies a kind with its edit/tombstone forms -
   `acct`/`acct-del` → `acct`, `asset`/`asset-del` → `asset`,
   `tx`/`tx-edit`/`tx-del` → `tx`, `label`/`label-del` → `label` - and the
   entity id is `d.id` (`d.key` for `config`).
2. **Elect a winner per entity: the record with the latest `ts`, compared as
   parsed instants** (§4.1 - never as strings). Records with identical `(k, d)`
   payloads count as one write. If genuinely different payloads share the exact
   latest instant, that is a true conflict: surface it to the user, who picks the
   survivor. (With nanosecond stamps from two machines this is vanishingly rare.)
3. **Emit every winner with its original `ts` and payload bytes preserved**, a
   tombstone included: it keeps the entity deleted, and it keeps the delete
   known to the next merge with a copy that still holds the entity (dropping
   it would resurrect the entity there). Readers already fold a tombstone
   whose entity has no earlier record as a no-op.
4. **Re-seal** the winners, ordered by their `ts` instants (a stable sort), as a
   fresh chain (new nonces, new head) - the merged file is a normal ledger again.

Distinct entities never conflict because ids are random per machine (§4.2): two
concurrent `tx` adds are two different ids, and the union keeps both. The merge
is idempotent (merging the same pair again changes nothing) and symmetric up to
tie-breaking.

---

## 7. Sidecar cache

The market quote cache is **never** stored in the ledger. It is a separate local
file:

- **Directory**: `~/.cache/finador/` on every platform
  (`$XDG_CACHE_HOME/finador/` when that variable is set). The environment
  variable **`FINADOR_CACHE_DIR`** names that directory outright (used by
  tests). Ledgers written before v0.2 may still find it at
  `~/Library/Caches/finador/` on macOS; finador moves it on its next run.
- **Filename**: `<id>.cache`, where `<id>` is the header `id` (16 bytes) encoded as
  **base64 RawURL** (URL-safe alphabet, **no padding**). This makes the path
  deterministic and stable across machines for the same ledger.

**File format** (binary, not line-oriented):

```
"FINCACHE4"  ‖  nonce[12]  ‖  AES-256-GCM( gzip( JSON(MarketData) ), AAD="FINCACHE4" )
```

- Magic prefix is the 9 ASCII bytes `FINCACHE4`.
- The cipher is AES-256-GCM under **`keyCache`** (§2.1).
- The AAD is exactly the 9 magic bytes `FINCACHE4`.
- The plaintext is `gzip(UTF-8 JSON of MarketData)`.
- The magic is also the **cache version**. A reader ignores a sidecar under any
  other magic, exactly as if it were missing, and the next refresh rebuilds
  every series from its history floor; bumping it is how a correction to
  already-fetched quotes reaches a cache that incremental refreshes would
  never rewrite. `FINCACHE3` sidecars can contain historical prices in the wrong
  unit. Earlier versions can also contain misdated currency crosses. The sidecar never leaves the
  device, so each implementation versions its own.

`MarketData` JSON shape (all maps keyed by id/currency; everything refetchable):

```json
{
  "prices":    {"<asset-id>": {"points":[{"d":"2024-01-20","c":450.0}], "fetchedAt":"2024-01-21",
                              "histFrom":"2014-01-21", "quote":"CW8.PA|LU1681043599|EUR"}},
  "fx":        {"USD":        {"points":[{"d":"…","c":1.08}],            "fetchedAt":"…", "histFrom":"…"}},
  "dividends": {"<asset-id>": [{"exDate":"2024-03-10","amount":1.25}]},
  "spotAt":    "2024-01-21T16:14:00+01:00",
  "proxies":   {"<asset-id>": {"symbol":"URTH", "ccy":"USD", "onOpen":false,
                                "closes": {"points":[…], "fetchedAt":"…", "histFrom":"…"},
                                "opens":  {"points":[{"d":"…","c":0.98}], "fetchedAt":"…", "histFrom":"…"}}}
}
```

`histFrom` (optional) records the earliest date a series has ever been requested
from (not the earliest point returned, since a young instrument starts later).
It lets incremental refreshes back-fill deep history once without re-fetching it
on every run.

`quote` (optional) names the instrument a price series was fetched for:
`ticker|isin|currency` of the asset at fetch time. When the asset's current
key differs (its ticker, ISIN or currency was edited, on any device), the
price series, dividends and proxy quotes belong to another instrument. Readers
discard them on open, including offline, and refresh fetches the new instrument. A series without it predates the field and adopts
the current key at its next fetch.

`proxies` holds, for a fund priced once a day and published with a lag, the
raw quotes of the listed instrument that carries it past its last published
price: its daily closes in `ccy` (adjusted for distributions) and, when the
fund's NAV is struck on that instrument's opening print (`onOpen`), each
session's open-to-close factor. The estimate derived from them is never
stored, here or anywhere.

The cache is fully **regenerable**: a missing, unreadable or stale sidecar is not an
error - a quote refresh rebuilds it. An alternate implementation can ignore the
cache entirely and refetch quotes itself.

---

## 8. Versioning & extensibility policy

The header `v` is the format version (**currently 3**). The rules, in order of
importance for financial safety:

1. **A reader MUST refuse an unknown `v`.** A file with a version the reader does
   not implement is rejected outright - never partially read.
2. **Within a known `v`, a reader MUST ignore unknown fields of a known `k`.** New
   optional fields may be added to an existing record kind **without** a version
   bump (additive, forward/backward-compatible evolution). Implementations should
   therefore tolerate, and round-trip when re-emitting verbatim, fields they do not
   recognize. Be aware of the limit of that tolerance: a client that *edits* an
   entity re-serializes only the fields it knows, so the superseding record drops
   the field a newer client had written (the fold keeps only the latest record per
   id). Unknown fields survive on disk, not across a concurrent editor - a field
   whose loss would be unsafe needs a version bump, not just rule 2.
3. **A new `k` (or a changed meaning of an existing `k`) REQUIRES a version bump.**
   A reader MUST treat an unknown `k` as a hard error. A new value of an enumerated
   field (`tx.kind`, `asset.kind`, `acct.tax` mode) counts as a new `k` under this
   rule and MUST be refused the same way. A financial ledger must never
   silently skip a record it does not understand - doing so could hide money.
   (Exception while v3 is **pre-release and unfrozen**: kinds may still be *added*
   to v3 without a bump. The `label` / `label-del` kinds were added this way. Once
   v3 is frozen, rule 3 applies strictly.)

The primitives are deliberately universal (AES-256-GCM, Argon2id, HKDF-SHA256,
base64, gzip, UTF-8 JSON), so a conforming reader/writer can be built on Android,
iOS or the web without finador-specific dependencies.

---

## 9. Test vectors

Real, computed values - use them to validate an independent implementation.

### 9.1 KDF vector

Fixed inputs:

```
password (UTF-8)   = correct horse battery staple
salt (hex)         = 000102030405060708090a0b0c0d0e0f
t = 3   m = 65536 (KiB)   p = 4
```

Expected outputs (hex):

```
master   = 853b272a44db1421c02962669a55eb0994f3cab385ed1c4c79253eee19bab49e
keyLog   = 156457f5a4060765068beda9f37d0fa8257deb767190905231e1fc1e4327167b
keyCache = 7c39ddca718165d3a72ccd023957c2af4814c198ce871c0dda490d54e1b00b3a
```

where `master = Argon2id(password, salt, t=3, m=65536, p=4, 32)`,
`keyLog = HKDF-SHA256(master, nil, "finador-ledger-v2", 32)` and
`keyCache = HKDF-SHA256(master, nil, "finador-cache-v2", 32)`.

> Note: these subkeys depend only on the master and the info strings - they are
> independent of `p` beyond its effect on the master. An alternate implementation
> should recompute all three and match exactly.

### 9.2 Sample ledger

A complete, decryptable sample ledger is committed at
**`docs/format-testdata/sample.ledger`**, with its passphrase and expected decoded
contents documented in **`docs/format-testdata/README.md`**. An independent reader
should be able to decrypt it end-to-end (header → records → head) and reproduce the
listed accounts, assets and transactions.
