# dsc-agent — VERIFY items

Every assumption that only a Windows lab can confirm is marked in code with a
`// VERIFY(WP-n): <what to check>` comment and recorded here, one line each.
The **result** column stays empty until the maintainer confirms it on a real
machine.

| ID | Work package | Assumption / what to check | How to check | Result |
|---|---|---|---|---|
| V-001 | 0 | Baseline: the `v2.1-agent` branch builds (`go build ./...`, `GOOS=windows go build ./cmd/dsc-agent`) and CI (Linux + Windows) is green. | Maintainer runs the two CI jobs. | |

> Add one line per `VERIFY` comment as it is introduced. Do not silently choose
> an answer for a `VERIFY` item.
