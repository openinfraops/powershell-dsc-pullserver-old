# dsc-agent documentation

This directory holds the working documentation for `dsc-agent` on the
`v2.1-agent` branch. The agent is a Windows service that replaces the LCM's pull
behaviour on a node while reusing the LCM's execution engine, with functional
parity with the LCM at minimum and diagnostics for the cases where the LCM
misbehaves (proxy, encryption certificate, stuck state, pending reboot).

| File | Contents |
|---|---|
| `VERIFY.md` | Assumptions that only a Windows lab can confirm. Each entry: id, assumption, how to check, result (left empty until confirmed). |
| `SERVER-NEEDS.md` | Anything that would require a change to a server package. Server changes are out of scope; workarounds go behind an interface and are recorded here. |
| `LAB-TESTS.md` | The Windows lab test plan (install, certificate, mTLS, re-registration, pull/apply, reboot, proxy, quarantine/gate, rotation, no-listener). |

## Scope

**Platform: Windows only.** The agent drives the Windows LCM, which does not
exist on Linux. The shipped binary is `GOOS=windows` (amd64). The non-Windows
stubs (`_other.go`) exist only so unit tests and the Linux CI job compile and
run; they are **not** a Linux port. No code, documentation, packaging or test
promises Linux support.

Supported node operating systems are **server editions only**: Windows Server
2016, 2019, 2022, 2025. Windows 10/11 client is not supported.

## Build brief

The authoritative brief for this branch is `doc/agent/SPEC-dsc-agent.md` and
`doc/agent/TASKS-agent-phase0-1.md` if present. They are not yet in the repo; in
their absence the build brief supplied by the maintainer is authoritative. If
this README and those files disagree, the build brief wins.

## Related

- Wire protocol reference the agent must speak: `doc/dsc-protocol-spec/`.
- Server behaviour the agent meets: `internal/routes/dsc_routes.go` and
  `internal/dsc/*.go` (read-only reference).
- Certificate requirements for credential encryption:
  `doc/dscpull/configuration-repo.md`, `doc/dscpull/security.md`.
