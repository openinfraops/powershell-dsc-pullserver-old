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

> Add one line per `VERIFY` comment as it is introduced. Do not silently choose
> an answer for a `VERIFY` item.
