# dsc-agent — VERIFY items

Every assumption that only a Windows lab can confirm is marked in code with a
`// VERIFY(WP-n): <what to check>` comment and recorded here, one line each.
The **result** column stays empty until the maintainer confirms it on a real
machine.

| ID | Work package | Assumption / what to check | How to check | Result |
|---|---|---|---|---|
| V-001 | 0 | Baseline: the `v2.1-agent` branch builds (`go build ./...`, `GOOS=windows go build ./cmd/dsc-agent`) and CI (Linux + Windows) is green. | Maintainer runs the two CI jobs. | |
| V-002 | 1 | LCM defaults used by the config `Default()` (ConfigurationMode, StatusRetentionTimeInDays) match the real LCM defaults. | On a node, run `Get-DscLocalConfigurationManager` and compare to `internal/agent/config.Default()`. | |
| V-003 | 1 | The relation between the LCM refresh and consistency intervals (both required to be ≥ 15 min, no imposed ratio). | Confirm the LCM interval semantics and that enforcing a 15-min floor is safe. | |
| V-004 | 1 | Machine-scope DPAPI (`CRYPTPROTECT_LOCAL_MACHINE`) is honoured and the blob cannot be opened by a non-privileged user. | Enrol with the service, then attempt to read the pending key as a non-privileged user. | |
| V-005 | 2 | The `DscAgent` service installs, runs, stops cleanly and uninstalls; running install twice is harmless (idempotency). | Lab: install twice, start/stop the service, uninstall. | |
| V-006 | 2 | The `DscAgent` Application event-log source is registered and renders event messages (message file = dsc-agent.exe). | Lab: trigger an event and inspect the Application log with `eventvwr`. | |
| V-007 | 2 | The restrictive ACL (SYSTEM + Administrators, non-inherited) is applied to config/state/log/work dirs and the effective ACL is verified. WP11 refines configs\ to Administrators read-only. | Lab: inspect effective DACL with `icacls`. | |
| V-008 | 3 | The agent's interpretation of the proxy bypass `<local>` and `*` wildcards matches what the LCM/WinHTTP honours. | Lab: compare against `netsh winhttp show proxy` and an LCM pull through a local IIS. | |
| V-009 | 4 | The MS-DSCPM client speaks an interoperable wire format against a real pull server: registration signature (`Authorization: Shared <sig>`), URL segment shapes (`Nodes(...)`, `Configurations(...)`, `Modules(...)`, `Reports(...)`), and the `x-ms-date` header format. | Lab: enrol a node and pull against the pull server; watch server logs for acceptance and cross-check `raw_json` reports. | |
| V-010 | 4 | The `DSC-certificateRotation` response header (value `True`) is emitted/interpreted correctly so the agent starts a `CertificateRotation` of its own (§2.2.2.8 / §3.12). | Lab: force a rotation (`force_cert_rotation=1`) and confirm the agent posts `RotationInformation`. | |
| V-011 | 4 | The `Content-Length`/`Checksum` response headers on `ConfigurationContent`/`ModuleContent` are validated by the agent (checksum match, size limit) before the MOF/zip is applied. | Lab: alter a checksum to confirm the agent refuses and does not apply a corrupt MOF. | |
| V-012 | 5 | The agent certificate (RSA, Client Auth + Server Auth EKUs) is accepted by the pull server for mTLS and by the LCM. | Lab: enrol with the generated cert and confirm the server binds the thumbprint and the LCM completes the handshake. | |
| V-013 | 5 | The certstore produces a non-exportable private key (legacy CSP / CNG) on Windows, not an exportable software key. | Lab: generate a cert and inspect the key container with `certutil -store My`; confirm `PrivateKeyExportable=False`. | |
| V-014 | 5 | The scheduler's refresh/consistency cadence and single-run lock behave correctly against real LCM timings (no overlapping pulls, a hung run is bounded by the timeout and does not block the next cycle). | Lab: run the service with a deliberately slow run and confirm the next cycle still fires. | |
| V-015 | 6 | The embedded PowerShell scripts run under `-ExecutionPolicy Bypass` and produce JSON-only stdout that parses, and their embedded SHA-256 hashes match (any edit to a `.ps1` must update `scripts.hashes`). | Lab: run `dsc-agent` on a node, confirm `lcm.ps1` prints LCM status JSON and `report.ps1` prints a report JSON. | |
| V-016 | 6 | PowerShell's rejection of non-allow-listed arguments and non-JSON stdout is honoured during a real run (a malicious/errant script cannot be invoked and stdout is never parsed as JSON). | Lab: attempt `dsc-agent run` with a script arg outside the allow-list; confirm it is refused before any process starts. | |
| V-017 | 7 | The engine pulls, applies and reports end-to-end against the pull server: GetDscAction → ConfigurationContent → apply → GetLcmStatus → SendReport, with the checksum/ACL on the applied MOF verified. | Lab: enrol a node, force a config change, confirm the agent applies it and the report appears in the server UI. | |
| V-018 | 7 | A module zip is downloaded, checksum-verified, installed with zip-slip protection and visible to the LCM via `$env:PSModulePath`. | Lab: publish a module on the server and confirm the agent installs it under the modules root and the LCM resolves it. | |
| V-019 | 7 | The scheduled refresh/consistency cycle drives the engine (not just a placeholder loop) and records `last_run` in state. | Lab: start the service, wait a cycle, and confirm `dsc-agent status` shows a recent run and the server receives reports. | |
| V-020 | 8 | Neutralising the LCM (RefreshMode=Push, ConfigurationMode=ApplyOnly) stops it pulling/auto-applying and is restored to the original settings on service stop. | Lab: start/stop the service and compare `Get-DscLocalConfigurationManager` before/after. | |
| V-021 | 8 | The LCM read script parses real `Get-DscLocalConfigurationManager` output (PascalCase fields) into the Settings model, including `RefreshFrequencyMins`/`ConfigurationModeFrequencyMins`. | Lab: run the read script and inspect the parsed `Settings` via `dsc-agent diagnose`. | |
| V-022 | 9 | Reboot detection reads the Windows pending-reboot markers (WindowsUpdate\RebootRequired, CBS\RebootPending, Session Manager\PendingFileRenameOperations) correctly and does not false-positive on a clean system. | Lab: set/clear a marker and confirm `dsc-agent` detects/ignores it. | |
| V-023 | 9 | A configuration that requests a reboot triggers a reboot when `reboot_if_needed` is true, and the run is recorded as `reboot` and resumed (re-applied) after the reboot. | Lab: apply a config that requests a reboot with the policy enabled; confirm the node reboots and the pending config is applied again. | |

> Add one line per `VERIFY` comment as it is introduced. Do not silently choose
> an answer for a `VERIFY` item.
