# dsc-agent — STATUS

Honest status of each task of the phase plan (the "instructions for the coding
assistant"). A task is **done** only when its acceptance line passes; **partial**
means some of it works but part is stubbed or pending a Windows lab; **stubbed**
means it is a placeholder. Nothing is marked done on a stub.

| Task | Status | What was done | Tests added | What remains |
|---|---|---|---|---|
| T1 — names/URL safety | done | Created `internal/agent/names` (single source of truth for identifier shapes): `AgentID` (GUID), `ConfigName` (`^[A-Za-z0-9._-]{1,128}$`, no reserved device name, no trailing dot), `ModuleName`, `ModuleVersion`, `Checksum` (hex or base64), `JobID`, plus the typed `*names.Error`. dscpm validates every identifier at the request boundary (Register, GetDscAction, ConfigurationContent, ModuleContent, SendReport, CertificateRotation, GetReports). `names` is imported by `dscpm` and `paths`. | `names/names_test.go`: hostile table (`'`, `..`, `CON`, over-length, unicode/bidi tricks) for agent id, config name, module name/version, checksum, job id; typed-error assertion. | None. |
| T2 — downloads | done | dscpm `ConfigurationContent`/`ModuleContent`/`GetReports` now read through `netclient.ReadBody(ctx, resp)` (bounded by `MaxResponseBytes`) instead of `io.LimitReader(body, ContentLength)`; a chunked body (`ContentLength == -1`) is read in full; an empty body is an error; over-size is an error. `netclient` splits timeouts: `ResponseHeaderTimeout` for headers, a separate `BodyTimeout` (scales with allowed size, min 60s) applied by `ReadBody`, and the blanket `http.Client.Timeout` was removed so a large module/MOF is not killed. `url.QueryEscape` the `Checksum` query param. The engine adapter returns the response headers (checksum) instead of dropping them. | `netclient/netclient_test.go`: chunked body, oversize body, lying `Content-Length`, body deadline (fake blocking body). `dscpm/dscpm_test.go`: chunked MOF body, oversize body, checksum query escaping. | None. |
| T3 — checksums | done | Added `dscpm.VerifyChecksum` (fail closed): requires a `Checksum` header and `ChecksumAlgorithm == SHA-256`, verifies the SHA-256 of the bytes against the header (base16 case-insensitive, base64 fallback for legacy modules), returns the canonical checksum. The engine adapter calls it for MOF and module downloads and returns the verified checksum; a failure returns an error and the MOF is never written to `configs\`/`run\`. The engine writes the MOF atomically (temp+rename) under the layout. | `dscpm/dscpm_test.go`: `TestVerifyChecksum` (match hex upper/lower, base64, mismatch, missing header, wrong algorithm). `engine/engine_test.go`: `TestRunDownloadErrorDoesNotReachWorkDir` (checksum failure => no apply, no file in work dir, applied checksum not advanced). | None. |
| T4 — HTTP client construction | done | Added `server_ca_file` to config (validated: a configured but unreadable file is an error; empty means system roots). `engine_builder` passes `CAFile: cfg.ServerCAFile` (default empty) instead of an always-present `<dir>/ca.pem`, so `newEngine` succeeds with no `ca.pem`. Header timeout set to 30s. | `config/config_test.go`: CA file present/ok and missing cases in the validation table. | None. |
| T5 — names, paths, work dir | done | Created `internal/agent/paths` as the single source of the §7.4 layout: `TmpDir`, `ConfigDir`, `VersionDir` (`configs\<name>\<checksum>`), `MOFPath`, `RunDir`, `RunMOF` (`run\<jobId>\<target>.mof`), `ModuleCacheDir`, `TargetMOFName`. Names/checksums are validated as path components (rejects `..`, separators, reserved names). A `Guard` interface provides ACL-on-create on Windows (`guard_windows.go`, using `restrict`) and a no-op elsewhere; the engine uses the no-op guard for per-run writes (inherited ACL), the hardening guard is for the installer. `engine.writeMof` and the engine `Work`/`Guard` fields use the layout. | `paths/paths_test.go`: path resolution, rejection of unsafe components/checksums, `New` validation, no-op guard creates dirs. | VERIFY(T9) target MOF file name (`V-030`); the run\<jobId> apply flow is wired in T9. |

## New VERIFY items introduced

- `V-030` (T5/T9): the MOF target file name `Start-DscConfiguration -Path` needs (`<computername>.mof` vs `localhost.mof`).

## Decisions taken that this plan did not cover

- The agent ID is validated as a strict GUID (the LCM `AgentId` is a GUID). This
  required updating the dscpm tests to use a GUID constant instead of the old
  `node-1`/`n` placeholder ids.
- The engine's per-run directory writes use a no-op `paths.Guard` (directory
  creation only) rather than hardening each directory: the install-time ACL on
  `C:\ProgramData\DscAgent` is inherited by children (OICI), so hardening each
  leaf directory per write is redundant and, crucially, would fail for a
  non-elevated service account. The hardening guard (SYSTEM+Administrators,
  read-back verified) is used by the installer, not per-run writes.
- The `Checksum` verification accepts both base16 (hex) and base64 because the
  server stores module checksums in either encoding (see
  `internal/dsc/module_download.go`); the MOF path always uses the canonical
  lowercase hex checksum.

## Phase B (T6–T8)

| Task | Status | What was done | Tests added | What remains |
|---|---|---|---|---|
| T6 — certstore (Windows store) | partial | Added the embedded `new-agent-certificate.ps1` creation script (non-exportable legacy-CSP key, Document Encryption + Client Auth EKUs, `LocalMachine\My`) and registered it with an integrity hash. Corrected the misleading package/`Store` doc comments (they claimed a non-exportable legacy-CSP key and a CSP-backed signer the code did not implement). | `scripts`: hash/load cover `new-agent-certificate`; a no-arg script rejects any switch argument. | The production Windows store — a certificate in `LocalMachine\My` with the non-exportable legacy-CSP key, and a CAPI-backed `crypto.Signer` — is gated on the Windows spike (review S1, brief §5 and stop point A). The software key is still the active identity, so the LCM cannot yet decrypt credentials with it. |
| T7 — LCM neutralise/restore (F6) | done (logic) | `lcm` now runs embedded scripts via `psrun` (`-File`) instead of `-Command`/`fmt.Sprintf`. `Neutralise(certID)` is idempotent (`IsNeutral`); `Restore(prev)` re-applies a compiled meta-configuration; `NeutralMode`/`IsNeutral` are platform-neutral. Previous LCM settings are persisted in `state.json` (`LCMPrevious`) before neutralising. `dsc-agent lcm restore` reads them from state, re-applies, and clears them (works offline). The service no longer neutralises on every start or restores on every stop (F6). | `lcm`: `TestNeutralMode`, `TestIsNeutral` (table), `TestSettingsFromJSON` (PascalCase + snake_case). `lcm_windows_test.go`: read parse, idempotent neutralise, apply-neutral args, restore passes previous settings, read-failure is fail-closed. `cli`: `TestCompleteEnrolmentPersistsThenNeutralises`, `TestLcmRestoreAppliesPersistedSettings`, `TestLcmRestoreNoPrevious`. | The exact meta-configuration that is inert while `Start-DscConfiguration` still works, and restoring the pull/report repository managers, are spike-gated (VERIFY V-031, V-032). The scripts still write the meta-config to a temp dir (S2, Phase D). |
| T8 — enrolment flow (F1) | done | New `enrol` package: `Flow.Register` builds the payload exactly as the LCM does (AgentId from the LCM, empty `ConfigurationNames`, certificate from the store) and classifies the outcome (enrolled/refused/pending/backoff/failed) from the server answer — never hard-coded success. `enroll` attempts registration immediately and only stores the key as a protected DPAPI blob when it does not succeed yet. The service retries while a pending key exists (exponential backoff + jitter), clears the key and records `enrolled` + the LCM AgentId on success, deletes the file and records `expired` on expiry, and never re-registers after success or expiry. The key is never written to config/state/logs/args. | `enrol`: success, node-name fallback, missing/invalid AgentId, refused/pending/backoff/network outcomes, assigned-id fallback, GUID validator. `cli`: already-enrolled, no pending key, expired clears+marks expired, success clears the key + persists previous LCM + neutralises, refusal keeps the key. `enrolment`: `SetClock` for expiry tests. | Real registrations against the server (`test/agent-e2e/`, T16) and the Windows specifics (LCM `AgentId` present, `LCMVersion` field name) are spike/lab-gated (VERIFY V-031). |

## Not yet addressed (later phases)

- F5 apply directory + `run\<jobId>` copy (Phase C, T9).
- F3/F4 report built from real run data (Phase C, T13).
- F7 one scheduler/one lock/modes (Phase C, T14).
- F8 `AppliedChecksum` written after a successful apply (Phase C, T12).
- F9 second half: module parse/download/install (Phase C, T10) and MOF integrity
  signature/retention (T11).
- S1 Windows-store certificate (script ready; the store + CAPI signer are gated on
  the spike), S2 scripts written to the protected directory, S5 reboot policy,
  S6 proxy wildcard dot-boundary (Phase D, T17–T19).
