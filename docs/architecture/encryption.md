# Encryption and authenticated reads

TDrive encrypts personal-drive file contents with a password-unlocked master key.
The security boundary includes the stream format, channel-scoped key access,
and teardown of consumers when the vault locks. See [media playback](media-streaming.md)
for the consumer pipeline and [mounting](transfers-and-mounts.md) for filesystem ownership.

## Key hierarchy and ownership

The [vault primitives](../../backend/crypto/vault.go) treat Telegram and local
Telegram caches as untrusted storage for content confidentiality. The password
stays on the device; the master key is stored wrapped and loaded into process
memory after unlocking.

```mermaid
flowchart LR
    P[Password] --> K[Argon2id KEK]
    S[Stored salt and bounded KDF parameters] --> K
    K --> U[Unwrap with XChaCha20-Poly1305]
    W[Wrapped random 32-byte master key] --> U
    U --> M[Unlocked master key]
    M --> C[Verify encrypted key-check marker]
    M --> H[HKDF-SHA256]
    F[Random 16-byte file salt] --> H
    H --> D[32-byte file key]
    D --> A[Authenticate and decrypt chunks]
```

Default Argon2id parameters are 64 MiB, three iterations and four lanes. The
parser bounds incoming parameters before the expensive derivation: memory is
16–256 MiB, iterations 1–10, lanes 1–16, salt length 16–64 bytes, and key length
exactly 32 bytes. JSON is limited to 1,024 bytes; unknown fields and trailing
values are rejected. Legacy records without a KDF field select Argon2id.

The wrapped master-key envelope is `24-byte nonce | 32-byte ciphertext | 16-byte tag`.
A separate encrypted `tdrive-key-check-v1` marker verifies the unwrapped key.
Authentication failures can mean a wrong password **or tampered key material**;
the exposed `ErrWrongPassword` does not distinguish those causes.

The [encryption service](../../backend/services/encryption/service.go) publishes
vault configuration and owns the unlocked session key. Changing the password
rewraps the **same master key** with new password-derived material; it does not
rewrite every encrypted file or rotate the underlying content key.

`LoadedMasterKey` returns an owned copy, and
[`MasterKeyLease`](../../backend/services/encryption/key_lease.go) owns an
independent copy. `Key()` makes another defensive copy. Consumers must clear
copies and close leases; clearing the service alone does not revoke already
issued copies. Buffer clearing is best effort, not a promise to erase every
runtime, operating-system or consumer copy of plaintext.

The personal encryption drive is distinct from the currently browsed drive.
`RequireMasterKeyForChannel` rejects encrypted shared-drive reads before cache
access; a cached rendition must not bypass this check.

## Copying between drives

**Copy to** asks for an encryption choice for every copy:

| Choice | What happens |
| --- | --- |
| Keep | Telegram resends the stored body to the destination. Nothing is downloaded, and an encrypted body stays encrypted under the same key. |
| Encrypt | The app downloads the plain body, encrypts it with the unlocked vault and uploads the result. |
| Decrypt | The app downloads the encrypted body, decrypts and authenticates it with the vault and uploads plaintext. The user must confirm storing vault files as plaintext. |

The destination is My Drive or any Shared Drive the account has joined, in a
folder the user picks. Folder copies apply one choice to every file. Progress
for each stage (downloading, encrypting or decrypting, uploading, verifying)
appears live in Activity. A missing or locked vault key leaves the job pending
so it can be retried after unlocking.

The vault only covers My Drive. Encrypting into a Shared Drive, or reading an
encrypted Shared Drive source through the transform path, goes through the
[`SharedDriveEncryption`](../../backend/services/file/shared_drive_encryption.go)
hook (upstream issue #189). The hook is nil by default, and every call then
fails with `ErrSharedDriveEncryptionUnavailable` before any Telegram write. Its
registration point is a commented placeholder in the file service literal in
the [engine](../../backend/core/engine.go). The frontend reads the same limit
from `sharedDriveEncryptionAvailable` in
[encryption capabilities](../../frontend/src/modules/encryption-capabilities.ts),
which is `false`, so Shared Drive encryption options stay disabled with
"Shared drive encryption is not available yet".

## Uploads and imports

**Settings > Imports** holds the default "Encrypt new uploads and imports by
default". Each upload or import review also has an **Encrypt** checkbox that
overrides the default for that batch. My Drive uploads use the vault. For a
Shared Drive both controls are disabled while `sharedDriveEncryptionAvailable`
is `false`. The backend guards the same case: an encrypted upload or import
into a Shared Drive checks the `SharedDriveEncryption` hook before anything is
sent and fails with `ErrSharedDriveEncryptionUnavailable` (operation error code
`shared_drive_encryption_unavailable`) while no hook is registered. Every
upload path that will encrypt asks for the vault password before queueing,
including dropped files and link imports that skip the review window, so a
locked vault never turns into a batch of failed items.

Files saved through a mounted encrypted drive follow **Settings > Mount >
Encrypt new files saved to the mounted drive** instead (on by default). When
it is off, new files are stored as plaintext while an encrypted file is never
overwritten by an unencrypted copy. See [mounted writes](transfers-and-mounts.md#the-mounted-write-transaction).

## Temporary password reset with a Saved Messages code

A forgotten vault password can be reset with a one-time code sent to the
signed-in account's Telegram Saved Messages. This flow is **TEMPORARY** and will
be replaced by a native recovery design. The code only proves control of the
signed-in Telegram session. It adds **no cryptographic protection**: anyone who
controls that session can reset the password.

The [encryption service](../../backend/services/encryption/password_reset.go)
issues a six-digit code that expires after 10 minutes. Only a salted HMAC of
the code stays in memory. A new code replaces the previous one, a new code
cannot be requested within 60 seconds of the last one, and five wrong entries
discard the code. The [app layer](../../internal/app/password_reset.go) maps
these cases to stable operation error codes, holds the mount lifecycle gate
during the reset and removes biometric enrollment before the new config is
published.

`PasswordResetMode` reports which outcome a reset would have:

| Mode | When | Effect |
| --- | --- | --- |
| `rewrap` | The vault is unlocked and the in-memory master key matches the current config | The same master key is rewrapped under the new password, as a password change does. All encrypted files stay readable. |
| `new_vault` | The master key is not in memory | The user must confirm data loss. The current config is copied into the local `encryption_archived_configs` table, a new random master key is created and a new vault config is published. Files encrypted under the old key stay unreadable. A mount is closed first. |

An archived config still unwraps with the forgotten password, so files
encrypted before a `new_vault` reset can be recovered if that password is
remembered. The same configs also remain as earlier control messages in the
personal channel history.

## Device-local biometric unlock

The GUI can enroll a device-local alternative to typing the encryption password.
Enrollment requires fresh password verification and native authentication. Both
password and biometric unlock load the same random master key for the current
session; file encryption and the synced password-wrapped vault configuration
keep their existing formats. The password remains mandatory for setup, recovery,
password changes and enrollment on another device. The CLI and daemon use the
password flow.

The encrypted photo lightbox uses the same session unlock through its inline
card. It offers a native biometric action only after fresh capability discovery
reports an available, enrolled device, and always keeps password fallback.
Browsing onto a locked photo does not launch authentication. Hiding the card on
close, navigation or scope reset cancels pending native work and ignores late
capability and authentication results.

[`backend/biometric`](../../backend/biometric/biometric.go) owns the native provider
contract. Each enrollment is scoped to the authenticated Telegram account, its
personal channel and a canonical digest of the cryptographic vault configuration.
The stable native item identifier excludes that digest so an outdated binding
can still be removed. A protected 64-byte payload contains a digest of the complete
scope and the 32-byte master key. Passwords, keys and native signatures never enter
the frontend bindings or runtime events.

| Platform | Protected storage and authentication |
| --- | --- |
| Android 6+ | AES-256-GCM wrapping with a non-exportable Android Keystore key requiring strong biometric authentication for each wrapping/unwrapping operation through `BiometricPrompt.CryptoObject`. Native enrollment ciphertext lives in `noBackupFilesDir`; it is excluded from backup and device transfer. |
| macOS and iOS | Device-only, non-synchronizing data protection Keychain items restricted with `biometryCurrentSet`. Touch ID/Face ID authorizes item access; changes to enrolled biometrics invalidate access. macOS requires provisioned Keychain signing entitlements; ad-hoc builds report unavailable. |
| Windows | A dedicated Windows Hello RSA-2048 credential signs a domain-separated, random enrollment challenge after a fresh native user gesture. The private, deterministic RSA/SHA256/PKCS1v1.5 signature is verified, used as HKDF input for AES-256-GCM wrapping, then cleared. Only challenge, salt, nonce and ciphertext are persisted locally. Windows Hello can offer its OS PIN; hardware backing follows OS policy. |
| Other platforms or unavailable native support | Password unlock remains available; native enrollment fails closed. |

The Windows signing credential is exclusively for local key wrapping. Its
signature must never be published as a login signature, logged, cached or exposed
to JavaScript: disclosure would disclose the derived wrapping key. Windows API
availability can depend on Hello enrollment and package identity; unsupported
desktop configurations report unavailable. Apple provisioning and platform build
details are in the [build guide](../../build/README.md).

Android prepares the cipher before showing the native prompt. After successful
authentication and ownership checks, it supplies the account/configuration AAD
and finishes encryption or decryption using that exact authenticated cipher.
Supplying AAD before authentication can cache a Keystore failure that persists
even after the fingerprint is accepted. The native crypto regression tests model
this failure and verify authenticated completion and scope/configuration binding.

[`internal/app/biometric.go`](../../internal/app/biometric.go) snapshots account,
engine, scope and a cancellation epoch under the mount lifecycle gate. It releases
the gate while native authentication is displayed. Before accepting the returned
key, it reacquires the gate, checks the request and scope again, and verifies the
existing key-check marker through the encryption service. Lock, logout, shutdown,
password unlock/change, disable and mobile backgrounding cancel pending prompts.
Late callbacks cannot reopen a locked or logged-out vault. New prompts wait for
the preceding request's cleanup; the frontend also waits for cancellation to be
acknowledged before dispatching another native request.

Locking clears the session key and retains device enrollment. Disabling biometric
unlock or logging out removes the native enrollment. Failed deletion prevents
logout from discarding the account state, leaving cleanup retryable and the vault
locked. Password changes validate both passwords before deleting enrollment;
native deletion must succeed before the password change proceeds. A changed
configuration or invalidated native key requires password fallback and re-enrollment.
Changing the password does not rotate the content master key and cannot immediately
revoke a device that remains offline with its old configuration.

Tests cover scope/payload ownership, existing-file decryption, wrong and stale
keys, native-provider failures, cancellation races, deletion retry, frontend
enrollment and password fallback. Cross-compilation, native mocks and browser
journeys do not prove physical biometric authentication or signed-package behavior;
those need real devices and the appropriate signing identity.

## Exact TDE1 layout

[`stream.go`](../../backend/crypto/stream.go) is the format authority. Offsets
below are zero based; the fixed header is 50 bytes.

| Offset | Bytes | Meaning |
| --- | ---: | --- |
| 0 | 4 | ASCII `TDE1` |
| 4 | 1 | Reserved flags; must be zero |
| 5 | 1 | Plaintext chunk size exponent; must be 16 |
| 6 | 16 | Random file salt for HKDF-SHA256 |
| 22 | 20 | Random nonce prefix |
| 42 | 8 | Plaintext size, unsigned little endian |
| 50 onward | Variable | Chunk ciphertext followed by a 16-byte tag per chunk |

The file subkey uses HKDF info `tdrive/file/v1`. Each nonce is the 20-byte prefix
followed by a big-endian 32-bit chunk counter. **Bit 31**, the high bit, marks the
final chunk; normal counters stay below that bit. AEAD calls use no additional
authenticated data. The header is validated structurally, and its salt, nonce
prefix and length determine the authenticated chunk layout.

For valid plaintext length `L`, chunk size `C = 65,536`:

```text
chunk count     = floor(L / C) + 1
ciphertext size = 50 + L + 16 * chunk count
chunk i offset  = 50 + i * (65,536 + 16)
final index     = floor(L / C)
final length    = L mod C
```

A partial last chunk carries the final marker. Empty files and exact multiples
of 64 KiB instead require an **empty final chunk with a tag**. Thus a zero-byte
file occupies 66 bytes and a 65,536-byte file occupies 65,618 bytes.
`ValidatePlaintextSize` accepts at most `2^47 - 1` plaintext bytes. Call
`CiphertextSize` and the validator in implementation code rather than copying
this arithmetic; nonce layout and final-marker changes require format versioning.

## Authentication during open and range reads

[`RandomAccessDecryptor`](../../backend/crypto/random_access.go) accepts a
cancellable ciphertext reader plus the stored object's size. Opening it checks
the header, exact ciphertext length and final chunk before returning a usable
reader. This detects a wrong key or truncated tail before a handle is published.

```mermaid
sequenceDiagram
    participant Caller
    participant Reader as RandomAccessDecryptor
    participant Store as Ciphertext source
    Caller->>Reader: Open with master key and stored size
    Reader->>Store: Read 50-byte header
    Reader->>Reader: Validate layout and derive file key
    Reader->>Store: Read final ciphertext chunk and tag
    Reader->>Reader: Authenticate final chunk
    Reader-->>Caller: Reader with authenticated length
    Caller->>Reader: ReadAt plaintext range
    loop Each touched chunk
        Reader->>Store: Read complete chunk and tag
        Reader->>Reader: Authenticate, then copy requested bytes
    end
    Reader-->>Caller: Bytes read and possible error
```

Open does not authenticate untouched interior chunks. Each range authenticates
whole touched chunks before copying bytes from that chunk. A multi-chunk read
may return earlier authenticated bytes plus an error on a later chunk; callers
must honor the returned count and error. Similarly, `DecryptStream` may have
written authenticated earlier chunks before discovering truncation or a final
length mismatch. Successful completion is required to accept the whole stream.

The random-access reader retains a derived file key, not the master key, and
uses at most one chunk-sized ciphertext buffer per read. `Close` cancels linked
reads, waits for them, clears the retained key and rejects future reads. `Clone`
copies authenticated metadata and the file key for another source without
re-reading the header or tail; it is for the same stream, not arbitrary objects.

The random-access reader reserves its exact final-chunk scratch before open
authentication. Each `ReadAt` reserves one maximum TDE1 ciphertext chunk before
storage I/O and releases it on success, error or cancellation. Clones share the
same process budget, so concurrent readers cannot multiply unaccounted chunk
buffers.

## Vault transitions and publication races

The [engine](../../backend/core/engine.go) combines a generation counter with a
publication gate. Encrypted [media setup](../../backend/media/service.go) records
an even generation, then performs potentially slow setup outside the gate.
Before publishing, it acquires the read gate and requires the generation to
remain unchanged and even. A stale prepared session is closed and rejected.

`ClearEncryptionSession` takes the write gate, increments to an odd generation,
closes encrypted media sessions, clears the service key, then increments back to
even before releasing the gate. Both checks are necessary: key clearing alone
cannot stop a request that already copied the old key from publishing afterward.

The [GUI vault lifecycle](../../internal/app/vault_session.go) and
[daemon vault lifecycle](../../backend/daemon/server_session.go) hold the mount
lifecycle gate through mount closure and key clearing. This prevents a concurrent
mount start from acquiring a lease in between. GUI lock allows up to 55 seconds
for the transition. After detachment, GUI teardown closes encrypted native media,
revokes gallery images and stops photo backup before clearing the engine session.
If detachment fails, the key remains available to the existing mount.

## Failure boundaries and threat limits

| Condition | Behavior or boundary |
| --- | --- |
| Unsupported KDF or malformed vault material | Reject before Argon2 derivation/decryption |
| Wrong key, missing final tag or stored-size mismatch | Random-access open fails |
| Corrupted interior chunk | Read fails when that chunk is touched |
| Lock races with media setup | Generation check rejects stale publication |
| Mount cannot detach | Lock fails; retain key rather than break active filesystem I/O |
| Caller retained a copied key or plaintext | Lifecycle cleanup must own its release; service clear alone is insufficient |
| Namespace metadata, replay, deletion, whole-stream substitution | Outside TDE1 v1 guarantees |

TDE1 protects encrypted contents and stream length. It does not authenticate the
plaintext namespace/control metadata or bind a complete valid stream to one file
identity. Substituting another valid ciphertext within the same encrypted drive
is outside the [documented threat model](../../backend/crypto/vault.go).

Encrypted rendition caches store ciphertext. Their
[rendition envelope](../../backend/services/file/rendition_envelope.go) binds
parent, channel, class and dimensions; local encrypted thumbnails also have cache
identity checks. These separate protections do not add identity binding to TDE1.

## Existing regression coverage

| Concern | Source tests |
| --- | --- |
| KDF validation and wrapping | [vault tests](../../backend/crypto/vault_test.go) |
| Framing, final marker and size arithmetic | [stream tests](../../backend/crypto/stream_test.go), [size tests](../../backend/crypto/ciphertext_size_test.go) |
| Boundary reads, tampering, cancellation, clones and close | [random-access tests](../../backend/crypto/random_access_test.go) |
| Key ownership and policy refresh | [lease tests](../../backend/services/encryption/key_lease_test.go), [policy tests](../../backend/services/encryption/policy_test.go) |
| Publication after a generation change | [encrypted media tests](../../backend/media/service_encrypted_test.go) |
| Mount/key ordering and failed eject | [GUI lifecycle tests](../../internal/app/mount_lifecycle_test.go), [GUI mount tests](../../internal/app/mount_test.go), [daemon lifecycle tests](../../backend/daemon/mount_lifecycle_test.go) |
