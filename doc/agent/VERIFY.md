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

> Add one line per `VERIFY` comment as it is introduced. Do not silently choose
> an answer for a `VERIFY` item.
