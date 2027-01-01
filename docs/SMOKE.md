# Live ISE smoke test

Run these against a real ISE after changes that touch the wire protocol. CI
only exercises `internal/fakeise`. See the README's "Known ISE behaviour" for
what earlier runs found.

Setup (password auth). Connect by the DNS name in ISE's certificate, and trust
ISE's internal CA chain with `-s`; for M6 the file must also hold ISE's Admin
certificate. Use `--insecure` only if you have neither.

```
export PXGRID_HOSTS=<ise fqdn> PXGRID_NODE=<node> PXGRID_PASSWORD=<secret>
export PXGRID_SERVER_CERT=/path/to/ise-ca.pem    # or PXGRID_INSECURE=true
task build
```

Most items need live sessions (a session generator or real authentications).

## Read-only

| # | Command | Pass if |
|---|---|---|
| R1 | `bin/pxgridctl services list --lookup` | JSON array of services, including `com.cisco.ise.pubsub` with a `wsUrl` |
| R2 | `bin/pxgridctl services lookup com.cisco.ise.session` | `sessionTopic` and `restBaseUrl` present |
| R3 | `bin/pxgridctl session list` | `{"sessions": [...]}` |
| R4 | `bin/pxgridctl session list --filter "state == 'STARTED'"` | only STARTED sessions (ISE 3.3+) |
| R5 | `bin/pxgridctl session by-ip <ip of an active session>` | that session |
| R6 | `bin/pxgridctl session user-groups` | `{"userGroups": ...}` |
| R7 | `bin/pxgridctl endpoint list --updated-since 2020-01-01T00:00:00.000+00:00 --count 5` | up to 5 endpoints |
| R8 | `bin/pxgridctl trustsec sgts`, `sgacls`, `matrix` | JSON from each |
| R9 | `bin/pxgridctl profiler profiles` | profiles |
| R10 | `bin/pxgridctl sxp bindings`, and with ``--filter "tag == `N`"`` | `{"bindings": ...}`; filtered count equals `jq` count of tag N |
| R11 | `bin/pxgridctl system health`, `system performance` | metrics |
| R12 | `bin/pxgridctl anc policies`, `anc endpoints` | JSON |
| R13 | `bin/pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic` | events printed; Ctrl-C exits 0 |
| R14 | as R13 with `--filter "starts_with(callingStationId, '<first 5 chars of a MAC>')"` | only matching events, and some arrive (checks the `:` in the header reaches ISE unescaped) |
| R15 | as R13 with `--all --dedup` | subscribed on every broker; duplicates logged to stderr |
| R16 | `bin/pxgridctl subscribe ... --connect-only` | "connected" logged, no errors |
| R17 | `bin/pxgridctl -v session list 2>&1 \| grep -c "$PXGRID_PASSWORD"` | `0` |
| R18 | `go run ./examples/X` for each example except `anc` apply/clear | output matches the equivalent `pxgridctl` command; subscribers exit 0 on Ctrl-C |

## Mutating (needs owner approval first)

ANC needs an endpoint ISE already knows: take a MAC and IP from `session list`.

| # | Command | Pass if |
|---|---|---|
| M1 | `bin/pxgridctl anc apply --mac <known MAC> --policy <existing policy>` | `SUCCESS`, then `anc get --mac <MAC>` and `anc endpoints` show the policy |
| M2 | `bin/pxgridctl anc clear --mac <MAC>` | `SUCCESS`; `anc endpoints` no longer lists it |
| M3 | as M1/M2 with `--ip <ip of an active session>` | `RUNNING`; the policy appears, then disappears after the clear |
| M4 | `bin/pxgridctl anc apply-bulk --file <a few known MACs> --policy <policy>`, then clear each | all succeed; `anc endpoints` matches the file, then is empty |
| M5 | `bin/pxgridctl publish --service com.example.pxgridctl --topic testTopic --count 3` and a parallel `subscribe --service com.example.pxgridctl --topic testTopic` | subscriber prints the messages; service gone from `services lookup` afterwards |
| M6 | `PXGRID_ERS_PASSWORD=... bin/pxgridctl -n smoke-test-node account create --ers-user <admin>` | node name and password printed; node approved and able to query (delete it afterwards) |

## Last run

2026-12-30 and 31 on a 3-node ISE with 3 pubsub brokers: every item passed, with TLS
fully verified. Examples (R18) and ANC via `examples/anc` passed 2027-01-01.
Read-only output matched Python `pxgrid-util` 0.8.0 on the same ISE.
