# ADR 0008: Response cache backend

Status: Accepted — 2026-10-06. Source: architecture review of M0 + M1 wave 1.

## Context
The cache index was one JSON file rewritten on every write, with O(N squared) eviction and disk I/O under a global lock.

## Decision
- Index in SQLite (pure Go `modernc.org/sqlite`, same as the ledger), content in a content-addressed store `cas/<2 hex>/<sha256>`.
- CAS writes happen outside locks (temp file + rename); the index records access time in batches; eviction by indexed access time with reference counts.
- Only an allowlist of response headers is stored (no Set-Cookie, no X-VSS-UserData). Directories 0700, files 0600.
- Plain caches use `dir/index.sqlite` and `dir/cas`; encrypted caches use `dir/encrypted/index.sqlite` and `dir/encrypted/cas`. Opening a cache removes the other mode's owned files (`index.sqlite`, SQLite `-wal`/`-shm`, and `cas`). Processes sharing a cache directory must use the same mode: a still-running process in the other mode can recreate its files.
- Amendment (2026-12-29): when `output.encryptCache` is true, `TRASLOCO_CACHE_KEY` is required and must be base64 of exactly 32 random bytes. Bodies and stored headers are sealed with stdlib AES-256-GCM using a fresh nonce per write and entry identity as additional data. The key is never stored, logged, or echoed. HMAC-SHA-256 content addresses prevent plaintext confirmation; wrong-key, tampered, and cross-mode entries are cache misses.

## Consequences
Implemented before M3. Scales to millions of entries; safe across processes.
