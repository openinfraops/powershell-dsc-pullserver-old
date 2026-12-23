# dsc-agent Windows spike

`spike.ps1` answers the Windows-only questions that a Linux build cannot: the
certificate key provider and exportability, the LCM defaults, the
meta-configuration that makes the LCM inert while `Start-DscConfiguration` still
works, and the LCM configuration file layout. It is **safe by default** (reads
only); the mutating probes are behind explicit switches.

## Run it

Run it **once per Windows version** on a Server 2016 / 2019 / 2022 / 2025 node
(server editions only) as an administrator, saving the results under the OS:

```powershell
# read-only baseline (LCM settings + environment)
powershell -ExecutionPolicy Bypass -File .\spike.ps1 -ResultsPath spike-results-2019.json

# also create + inspect a throwaway certificate, then delete it
powershell -ExecutionPolicy Bypass -File .\spike.ps1 -CertProbe -ResultsPath spike-results-2019.json

# also apply the neutralise meta-configuration and restore the original settings
powershell -ExecutionPolicy Bypass -File .\spike.ps1 -CertProbe -LcmProbe -ResultsPath spike-results-2019.json
```

Commit each result as `doc/agent/spike/spike-results-<os>.json`, and copy the
answers into the corresponding `VERIFY.md` rows.

## What it collects

| Key | VERIFY | What |
|---|---|---|
| `os`, `powershell_version`, `dotnet_version` | — | environment facts |
| `lcm` | V-002, V-021, V-031 | `Get-DscLocalConfigurationManager` values (RefreshMode, ConfigurationMode, intervals, RebootNodeIfNeeded, CertificateID, LCMVersion, StatusRetentionTimeInDays, download/report manager namespaces) |
| `certificate` | V-012, V-013 | a throwaway cert's key provider (CSP vs CNG), exportability, algorithm, key size, EKUs (`-CertProbe`) |
| `lcm_neutral_probe` | V-031, V-032 | the before/after LCM settings around a `RefreshMode=Push` + `ConfigurationMode=ApplyOnly` + `RebootNodeIfNeeded=false` meta-configuration, and whether the original settings were restored (`-LcmProbe`) |
| `mof_target_name` | V-030 | the LCM's own `Configuration\*.mof` layout (the exact file name `Start-DscConfiguration -Path` needs is confirmed by a real apply in the lab) |
| `probes` | — | one `{id,status,summary}` entry per check |

The `notes` array records any probe that failed and why.
