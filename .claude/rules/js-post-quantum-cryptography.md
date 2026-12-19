---
paths:
  - "portals/api-portal/**/*.js"
---

# Rule: JavaScript (Node.js) Post-Quantum Cryptography

`portals/api-portal` code doing key exchange, signatures, encryption, or anything relying on factoring or discrete-log hardness (`crypto.createECDH`, `generateKeyPair('rsa')`, `'RSA-SHA256'` signing). Counterpart of `post-quantum-cryptography.md`: the same optional-but-supported posture, directives and sizes apply. PQC is the default when config enables it and the peer supports it. Classical algorithms are a config-gated fallback. Never hard-fail against a classical-only peer.

1. **Classical algorithms are a configurable fallback, not a ban.** As in the Go rule's directive 1, including the X25519-only-as-hybrid-leg exception, a tracked issue for existing classical-only paths, and AES-256-GCM, ChaCha20-Poly1305 and SHA-3 as quantum-safe.
2. **Approved algorithms** (Level 3 minimum, `-1024` / ML-DSA-87 for long-lived keys):

   | Purpose | Standard | Node.js |
   |---|---|---|
   | KEM | ML-KEM-768 | `node:crypto` (`generateKeyPair('ml-kem-768')`, `crypto.encapsulate`), Node 24+ / OpenSSL 3.5+ (the portal image is `node:24`); or `@noble/post-quantum/ml-kem` `ml_kem768` |
   | Signatures | ML-DSA-65 | `node:crypto` `'ml-dsa-65'`, or `@noble/post-quantum/ml-dsa` `ml_dsa65` |
   | Hash-based signatures | SLH-DSA-SHA2-128s | `node:crypto` `'slh-dsa-sha2-128s'` |
   | Symmetric / hash | — | `node:crypto` AES-256-GCM, ChaCha20-Poly1305, SHA3-256/512 |

   `@noble/post-quantum` is pre-1.0 (0.8.x). Use it only inside the hybrid, never standalone.
3. **Hybrid X25519 + ML-KEM-768 when enabled.** Derive with SHA3-256 over `classicalShared ‖ pqcShared ‖ ephemeralPub ‖ pqcCiphertext`, and fall back to classical when PQC is off or the peer has no PQC key. For TLS use `ecdhCurve: 'X25519MLKEM768:X25519'` (hybrid first, classical after), and surface the negotiated group.
4. **Sizes.** ML-KEM-768 public key 1184 B, ciphertext 1088 B. ML-DSA-65 signature 3309 B. Store as `BLOB`/`BYTEA` or base64 `TEXT`, never `VARCHAR(512)`. Keep PQC signatures out of size-limited headers. Never truncate.
5. **Randomness.** `crypto.randomBytes` only, never `Math.random` or `Date.now`. A fresh 12-byte GCM nonce per encryption, and rotate the key after 2³² encryptions.
6. **No algorithm negotiation.** Never take the algorithm from a JWT header or payload. `jose` verification passes an explicit `algorithms` allowlist (`['ML-DSA-65']`), never `none` or legacy `RS256`, and rejects with a generic `401`.
