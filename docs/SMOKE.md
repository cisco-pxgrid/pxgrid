# Live ISE smoke test

Run these against a real ISE after changes that touch the wire protocol. CI
only exercises `internal/fakeise`.

Setup (password auth). Use `--insecure` only if you don't have the ISE CA
chain to pass with `-s`.

```
export PXGRID_HOSTS=<ise> PXGRID_NODE=<node> PXGRID_PASSWORD=<secret>
export PXGRID_INSECURE=true    # or PXGRID_SERVER_CERT=/path/to/ise-ca.pem
task build
```

## Read-only

| # | Command | Pass if |
|---|---|---|
| R1 | `bin/pxgridctl services list --lookup` | JSON array of services, including `com.cisco.ise.pubsub` with a `wsUrl` |
| R2 | `bin/pxgridctl services lookup com.cisco.ise.session` | `sessionTopic` and `restBaseUrl` present |
| R3 | `bin/pxgridctl session list` | `{"sessions": [...]}` |
| R4 | `bin/pxgridctl session list --filter "sessions[?state == 'STARTED']"` | only STARTED sessions (ISE 3.3+) |
| R5 | `bin/pxgridctl session by-ip <ip of an active session>` | that session |
| R6 | `bin/pxgridctl session user-groups` | `{"userGroups": ...}` |
| R7 | `bin/pxgridctl endpoint list --updated-since 2020-01-01T00:00:00.000+00:00 --count 5` | up to 5 endpoints |
| R8 | `bin/pxgridctl trustsec sgts`, `sgacls`, `matrix` | JSON from each |
| R9 | `bin/pxgridctl profiler profiles` | profiles |
| R10 | `bin/pxgridctl sxp bindings` | `{"bindings": ...}` |
| R11 | `bin/pxgridctl system health`, `system performance` | metrics |
| R12 | `bin/pxgridctl anc policies`, `anc endpoints` | JSON |
| R13 | `bin/pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic` and trigger an auth | event printed; Ctrl-C exits 0 |
| R14 | as R13 with `--filter "sessions[?callingStationId == '<MAC>']"` | only that MAC's events, which checks STOMP escaping of `:` in headers (PLAN R1) |
| R15 | as R13 with `--all --dedup` | events from all brokers, duplicates logged to stderr |
| R16 | `bin/pxgridctl subscribe ... --connect-only` | "connected" logged, no errors |
| R17 | `bin/pxgridctl -v session list 2>&1 \| grep -c "$PXGRID_PASSWORD"` | `0` |

## Mutating (needs owner approval first)

| # | Command | Pass if |
|---|---|---|
| M1 | `bin/pxgridctl anc apply --mac 02:00:00:00:00:01 --policy <existing policy>` | success, then `anc get --mac 02:00:00:00:00:01` shows the policy |
| M2 | `bin/pxgridctl anc clear --mac 02:00:00:00:00:01` | policy removed |
| M3 | `bin/pxgridctl publish --service com.example.pxgridctl --topic testTopic --count 3` and a parallel `subscribe --service com.example.pxgridctl --topic testTopic` | subscriber prints 3 messages; service gone from `services lookup` afterwards |
| M4 | `PXGRID_ERS_PASSWORD=... bin/pxgridctl -n smoke-test-node account create --ers-user <admin>` | node name and password printed; node shows as approved in ISE (delete it afterwards) |
