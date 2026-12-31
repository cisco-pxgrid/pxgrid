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
| R4 | `bin/pxgridctl session list --filter "state == 'STARTED'"` | only STARTED sessions (ISE 3.3+) |
| R5 | `bin/pxgridctl session by-ip <ip of an active session>` | that session |
| R6 | `bin/pxgridctl session user-groups` | `{"userGroups": ...}` |
| R7 | `bin/pxgridctl endpoint list --updated-since 2020-01-01T00:00:00.000+00:00 --count 5` | up to 5 endpoints |
| R8 | `bin/pxgridctl trustsec sgts`, `sgacls`, `matrix` | JSON from each |
| R9 | `bin/pxgridctl profiler profiles` | profiles |
| R10 | `bin/pxgridctl sxp bindings` | `{"bindings": ...}` |
| R11 | `bin/pxgridctl system health`, `system performance` | metrics |
| R12 | `bin/pxgridctl anc policies`, `anc endpoints` | JSON |
| R13 | `bin/pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic` and trigger an auth | event printed; Ctrl-C exits 0 |
| R14 | as R13 with `--filter "starts_with(callingStationId, '<first 5 chars of a MAC>')"` | only matching events; checks that the `:` in the header reaches ISE (PLAN R1) |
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

## Last run: 2026-12-30, lab ISE (3 nodes: ise-01/03/04, 3 pubsub brokers)

Connection: `-a ise-01.hareshaw.net -s <ISE internal CA chain + Admin cert>`. TLS is fully
verified, with no `--insecure`.

| # | Result |
|---|---|
| R1–R3, R6–R12 | ✅ All return JSON. The lab is idle (0 sessions, 0 endpoints). |
| R4 | ✅ REST filter accepted. |
| R5 | ✅ (2026-12-31, generated sessions) `session by-ip` returns the session for an IP taken from a live session. |
| R13, R16 | ✅ Subscribe and connect-only work; Ctrl-C exits 0. |
| R14 | ✅ (after fix) on 2026-12-31 with generated sessions. **ISE does not unescape STOMP 1.2 headers**: with `\c` escaping, `contains(callingStationId, ':')` matched 0 events while colon-free controls matched every event. With headers sent verbatim, it matched 284/284, and `starts_with(callingStationId, '0C:06')` matched exactly the 99 expected events with no false positives. ISE evaluates filters **per item**: `sessions[?…]` matches nothing (REST and pubsub alike). ISE ignores `filter` on custom topics. |
| R15 | ✅ `--all --dedup` subscribes on all 3 brokers. |
| R15b | ✅ (after fix) With a CA file that trusts only ise-01's leaf, `--all` fails TLS on ise-03/04. It used to exit 0 on Ctrl-C regardless; it now exits 1 and names each failed broker. Trust the ISE internal CA chain, not one node's leaf. |
| R17 | ✅ 0 password occurrences in `-v` output; `AccessSecret` appears only as a URL. |
| M1/M2 | ✅ Policy create/list/delete work. On 2026-12-31, on a random MAC from a session query, apply-by-MAC returned SUCCESS (1 endpoint); `anc get` and `anc endpoints` showed the policy; clear returned SUCCESS and the endpoint list went back to empty. Unknown MACs return ISE's 404 "No existing association" as a clean error, and apply-bulk reports per-MAC failures and exits 1. Apply/clear **by IP** on a random active session: ISE mapped the IP to its MAC and answered `RUNNING` (asynchronous, unlike by-MAC `SUCCESS`); `anc endpoints` showed the policy, then empty after the clear. `apply-bulk` on 5 random known endpoints: 5/5 succeeded, `anc endpoints` matched the input exactly, then all 5 were cleared (SUCCESS) and the list was empty. A file with no MACs used to report success with `total: 0`; it now fails. |
| M3 | ✅ Register, publish 6, subscriber receives every message sent after it subscribed; service unregistered on exit. |
| M4 | ✅ Create, activate, ERS approve on 443; the new node queries immediately. First attempt failed TLS on 443, because ERS presents the self-signed **Admin** cert, not the pxGrid one, so the `-s` bundle must contain both. That failure orphaned a node whose password had been discarded, which is now fixed: credentials are printed even if approval fails. |

Parity with Python `pxgrid-util` 0.8.0 on the same ISE, after `jq -S` normalisation:
these were identical: sgts, sgacls, matrix, profiles (156 KB), user-groups, sessions
(with and without filter), anc policies/endpoints, endpoints, and service details
(Python wraps the result in `{"services": …}`). SXP bindings were identical as a set;
ISE varies the order of duplicate-prefix bindings between calls.
