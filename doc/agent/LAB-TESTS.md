# dsc-agent — Windows lab test plan

The tests here can only be run on a real Windows node against a real server
(usually a local IIS instance). Each row: unique id, Windows version, scenario,
expected result, and a result column left empty until the maintainer records the
outcome. Lab results also feed `VERIFY.md` for the assumptions they confirm.

> Lab results and assumptions must never be claimed as confirmed by an agent
> that cannot run on Windows; they are recorded here for the maintainer to fill.

## Matrix

| ID | Windows version | Scenario | Expected result | Result |
|---|---|---|---|---|

> WP12 expands this table covering, at minimum: install and uninstall, ACL
> verification, certificate creation, mTLS handshake, registration as a
> re-registration (deny, window, approval modes), pull and apply, consistency
> check per mode, reboot required/performed with resume, module install, report
> visible in the console, LCM neutralisation and restore, proxy configured and
> not configured with a local IIS, quarantined and gated node, offline server,
> certificate rotation, no listening socket. Matrix: Windows Server 2016, 2019,
> 2022, 2025 (server editions only).
