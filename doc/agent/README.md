# dsc-agent

`dsc-agent` is a Windows service that **replaces the LCM's pull behaviour** on a
node while reusing the LCM's execution engine. It pulls configurations and
modules from an **unmodified** pull server, applies them, runs consistency checks
per policy, handles reboots per policy, and reports in the existing report
format. It neutralises the LCM so there is a single actor, and can restore it.

- **Platform: Windows only.** The shipped binary is `GOOS=windows` (amd64). The
  non-Windows stubs (`_other.go`) exist only so unit tests and the Linux CI job
  compile and run; they are **not** a Linux port. No code, documentation,
  packaging or test promises Linux support.
- **Supported node OS: server editions only** — Windows Server 2016, 2019, 2022,
  2025. Windows 10/11 client is not supported.
- The agent listens on **nothing** (no socket, no named pipe, no local HTTP).

## Install

The first-version install is scripted:

```powershell
# From a release package (install.ps1 sits next to dsc-agent.exe):
powershell -ExecutionPolicy Bypass -File install.ps1 -KeyFile .\registration.key
```

`install.ps1` lays down the binary and scripts into
`C:\Program Files\DscAgent`, writes the **default config template** if none exists
(never overwriting an operator's `config.json`), calls
`dsc-agent install` (which creates/reconfigures the `DscAgent` service, applies
the data-directory ACLs and writes a default config when none exists) and starts
the service. It is idempotent.

To **upgrade**: stop the service, copy the new `dsc-agent.exe` over the old one,
run `install.ps1` again, then start the service. The agent never replaces its own
binary.

### Manual install

```
dsc-agent install            # create/update the service + ACLs
dsc-agent enroll             # attempt registration (retries in the background)
```

`uninstall` stops and removes the service and the Event Log source, keeps data
unless `--purge`, **restores the LCM** to its previous settings unless
`--keep-lcm-neutral` is given, and removes the agent certificate only with
`--remove-cert`.

## Configuration

The config file is `C:\ProgramData\DscAgent\config.json` (overridable with
`--config`). Unknown keys are rejected; invalid values are rejected (see
`dsc-agent config validate`).

```json
{
  "server_url": "https://dsc.contoso.local:8080",
  "log_level": "info",
  "log_max_mb": 10,
  "log_files": 5,
  "mof_retention": 3,
  "enrolment_timeout_hours": 72,
  "proxy": { "url": "", "bypass": ["<local>"], "credential_ref": "" },
  "policy": {
    "configuration_mode": "ApplyAndMonitor",
    "refresh_interval_minutes": 30,
    "consistency_interval_minutes": 15,
    "reboot_if_needed": false,
    "action_after_reboot": "ContinueConfiguration",
    "allow_module_overwrite": false,
    "max_download_mb": 500,
    "status_retention_days": 10
  }
}
```

- `server_url` must be HTTPS.
- `proxy.url` empty means **no proxy**. The proxy comes only from this config,
  never from WinHTTP or the per-user proxy.
- The registration key is **never** stored in the config, the state file or the
  logs. It is held only as a machine-DPAPI-protected pending file until
  enrolment succeeds, then destroyed.

## CLI

```
dsc-agent version
dsc-agent config show|set <key> <value>|validate
dsc-agent enroll [--key-file <path>] [--cancel]
dsc-agent status
dsc-agent diagnose
dsc-agent lcm show|neutralise|restore
dsc-agent logs --tail <n>
dsc-agent install [--purge]
dsc-agent uninstall [--purge] [--keep-lcm-neutral] [--remove-cert]
dsc-agent run                 # the service entrypoint (not run by hand)
```

- `status` reads the state file (enrolment state, last run, run history).
- `diagnose` runs the read-only D1–D7 checks (LCM state, proxy sources,
  connectivity, encryption certificate, pending reboot, DSC event log, agent
  self-check) and prints one JSON document with `{ id, status ok|warn|fail|unknown,
  summary, details, duration_ms }` per check.
- `logs --tail N` prints the last N JSON log lines.
- `lcm neutralise` records the previous LCM settings in the state file first;
  `lcm restore` re-applies them (works offline), and `uninstall` does the same
  unless `--keep-lcm-neutral`.

## Logging

Structured JSON lines to `C:\ProgramData\DscAgent\logs\agent.log`, size-rotated
(default 10 MB × 5). Secrets (registration key, proxy credentials, MOF/module
content, certificate private data) are never logged; strings from the server or
scripts are sanitised and capped.

### Event Log IDs

Source `DscAgent`, log `Application`. Only warnings, errors and lifecycle events
go there.

| ID | Meaning |
|---|---|
| 1000 | service started |
| 1001 | service stopped |
| 1100 | enrolment success |
| 1101 | enrolment refused/failed |
| 1200 | configuration applied |
| 1201 | apply failed |
| 1202 | drift detected |
| 1300 | reboot requested |
| 1301 | reboot performed |
| 1400 | LCM no longer neutral |
| 1500 | certificate rotated |
| 1501 | certificate problem |
| 1600 | server unreachable (rate limited) |
| 1700 | stored MOF integrity mismatch |

## MOF integrity and its limit

The applied configuration is stored under
`C:\ProgramData\DscAgent\work\configs\<name>\<checksum>\` and the hash is recorded
in the state file. Before each apply the MOF is copied into a per-run directory
(`run\<jobId>\`) and the copy is verified. At each cycle the stored MOF is
re-hashed; a mismatch raises Event ID 1700 and a report entry
(`AdditionalData` key `DscAgentIntegrity`). Retention keeps the last
`mof_retention` versions (default 3).

The applied checksum is also **signed with the agent certificate key** and the
signature is stored in the state file; at each cycle it is re-verified, so a
**substituted state file** (a checksum swapped out to match a tampered MOF) is
also an integrity failure and triggers the re-download repair. The signer uses
the agent's private key (the portable software key today; the Windows
non-exportable `LocalMachine\My` key is a spike-gated item).

**Documented limit:** these protections detect accidents and naive tampering.
A local administrator, or code running as SYSTEM, can still alter the MOF, the
state file, the LCM's own copies, or use the certificate key to sign. Real
protection is MOF **signing by the server** (a later release). The agent's copy
is for audit, comparison and retry, not a replacement for the LCM's own copies.

## Distribution (unsigned pre-release)

First releases are **unsigned**. Distribute the `.exe` (and `install.ps1`) with
their SHA-256 checksums. Verify before running:

```powershell
Get-FileHash .\dsc-agent.exe -Algorithm SHA256
# compare against the published checksum
```

Notes:

- **SmartScreen** may warn about an unsigned binary; the operator can "More
  info → Run anyway". This is expected for an unsigned pre-release.
- **AppLocker / WDAC** may block an unsigned binary; allow the
  `C:\Program Files\DscAgent\dsc-agent.exe` path or sign the binary in a later
  release.
- The binary sets version/commit via `-ldflags`; `dsc-agent version` prints it.

## Troubleshooting

- **Enrolment stuck in `pending`:** the server may be in `deny` mode or the node
  `pending_reregistration`. Open a registration window or change the mode; the
  service retries with backoff and does not fall back to anything unsafe.
- **`status` shows no run:** confirm the service is running and the intervals
  have elapsed; check `logs --tail`.
- **Apply failures:** check the report (`Status` is never fabricated) and the
  Event Log IDs 1201/1202. The agent keeps the previous applied configuration.
- **Diagnostics:** run `dsc-agent diagnose`; it reports connectivity, certificate,
  LCM and pending-reboot verdicts without mutating anything.

## Reference docs

- Wire protocol: `doc/dsc-protocol-spec/`.
- Server behaviour the agent meets: `internal/routes/dsc_routes.go`,
  `internal/dsc/*.go` (read-only reference).
- Certificate requirements for credential encryption:
  `doc/dscpull/configuration-repo.md`, `doc/dscpull/security.md`.
- Assumptions only a Windows lab can confirm: `doc/agent/VERIFY.md`.
- Lab test plan: `doc/agent/LAB-TESTS.md`.
- Anything needing a server change: `doc/agent/SERVER-NEEDS.md`.
