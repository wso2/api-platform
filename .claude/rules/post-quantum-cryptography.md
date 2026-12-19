---
paths:
  - "**/*.go"
---

# Rule: Go Post-Quantum Cryptography

Go code doing key exchange, signatures, encryption, or anything relying on factoring or discrete-log hardness (RSA, ECDH, ECDSA, DH). Follows FIPS 203/204/205.

**PQC is optional but supported, not mandated.** Many peers (Envoy, third parties, older gateway data planes) don't negotiate PQC yet. Make enabling PQC/hybrid easy and default to it where the peer supports it, but never hard-fail, refuse to start or drop interoperability with a classical-only peer. Directive numbers are cited from code; keep them stable.

1. **Classical algorithms are a configurable fallback, not a ban.** New key-exchange or signing code offers ML-KEM/ML-DSA (hybrid) as the default when config enables PQC and the peer supports it. RSA, ECDH, ECDSA, Ed25519/Ed448, X448 and DH are allowed only as an explicit, config-gated fallback, never the silent default for new code. The config surface (enable flag or capability negotiation) must actually exist. X25519 is allowed only as the classical leg of the X25519+ML-KEM-768/1024 hybrid. An existing classical-only path gets a tracked issue (owner, deadline) and gains the config option the next time it's touched. Symmetric primitives are fine: AES-256-GCM, ChaCha20-Poly1305, SHA-3/BLAKE3. Prefer 256-bit for new long-lived keys. SHA-256 for credential hashing (API keys, secrets, tokens) is an accepted performance decision. Don't re-flag it.
2. **Approved algorithms** (Level 3 minimum, Level 5 / `-1024` / `mldsa87` for long-lived or high-assurance keys):

   | Purpose | Standard | Go |
   |---|---|---|
   | KEM | FIPS 203 ML-KEM-768 | std `crypto/mlkem` (Go 1.24+) |
   | Signatures | FIPS 204 ML-DSA-65 | `github.com/cloudflare/circl/sign/mldsa/mldsa65` (not `sign/dilithium`, which is pre-standard) |
   | Hash-based signatures | FIPS 205 SLH-DSA-SHA2-128s | `github.com/cloudflare/circl/sign/slhdsa` |
   | Symmetric / hash | — | `crypto/aes` GCM, `x/crypto/chacha20poly1305`, `x/crypto/sha3` |
3. **Hybrid when enabled, documented classical fallback otherwise.** Combine X25519 + ML-KEM-768 and derive the key with SHA3-256 over `classicalShared ‖ pqcShared ‖ ephemeralPub ‖ pqcCiphertext`, binding both legs against downgrade. Never PQC standalone. For TLS (Go 1.24+), put `tls.X25519MLKEM768` first in `CurvePreferences` and keep X25519/P-256/P-384 after it, so a classical-only peer still connects. Surface the negotiated curve or suite (log, status field) so operators can see whether PQC actually ran.
4. **Size awareness.** ML-KEM-768 public key 1184 B, ciphertext 1088 B. ML-DSA-65 signature 3309 B, public key 1952 B. Use `BYTEA`/`BLOB` columns, never RSA-sized `VARCHAR`, and budget JWT/HTTP payloads. Never truncate.
5. **Randomness.** Only `crypto/rand`, never `math/rand` or time seeds. A fresh 96-bit GCM nonce per encryption, never reused under a key, and rotate the key after 2³² encryptions. ML-KEM encapsulation draws its own randomness, so don't supply it.
6. **No algorithm negotiation in sensitive paths.** Never take the algorithm from a peer or token header. Allowlist exact identifiers and reject others with a generic error. For JWS/JWT use an explicit allowlist (`ML-DSA-65`), never `none` or legacy `RS256`. (Operator-configured PQC enablement is fine.)
