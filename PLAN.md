# PLAN: functional parity with `cisco-pxgrid/python-advanced-examples`

Branch: `python-parity`. Reference: `cisco-pxgrid/python-advanced-examples` at HEAD
(`pxgrid_util` package plus 14 scripts in `bin/`).

Goal: match what the Python package can *do*, written as idiomatic Go. The CLI
does not have to match flag for flag. Target Go 1.27 (latest stable is
go1.27.5). CI gates every push and PR.

---

## 1. Gap analysis

### 1.1 Library (`pxgrid_util` vs `pxgrid/` + `stomp/`)

| Python capability | Go today | Action |
|---|---|---|
| `AccountActivate` (+ poll until `ENABLED`) | missing | add `AccountActivate`, `WaitForActivation(ctx, interval)` |
| `ServiceLookup` | ✅ | keep, add ctx/errors |
| `ServiceRegister` / `Reregister` / `Unregister` | missing | add |
| `AccessSecret` | ✅ (hidden in `NewApiControlForPeerNode`) | expose, cache per peer node |
| Generic REST `query()` to a service's `restBaseUrl` | ✅ `RestRequest` | rework: `Client.Query(ctx, svc, api, req, resp)` |
| `AccountCreate` + `AccountActivate` + ERS approve (`create_account_config`) | missing | add `account` helpers (ERS on **:443** by default, `--ers-port` to override; Python uses :9060) |
| Multiple controller hostnames, `--port` | hardcoded `:8910`, single host | `Config.Hosts []string`, `Config.Port`, try hosts in order on connection failure |
| Client cert/key (+ key password), server CA file, `--insecure` | **always `InsecureSkipVerify: true`** | proper `tls.Config` builder; verify by default |
| `--discovery-override` (rewrite discovered URL host) | missing | add `Config.DiscoveryOverride`, applied to REST + WS URLs |
| `--timeout` | none (no HTTP timeout at all) | `Config.Timeout`, default 10s |
| WebSocket + STOMP: CONNECT, SUBSCRIBE (+ extra headers e.g. `filter`), SEND (+ `content-length`), read loop handling `CONNECTED`/`RECEIPT`/`ERROR`, DISCONNECT with receipt | CONNECT/SUBSCRIBE/DISCONNECT only, no SEND, no extra headers, no frame dispatch | new `pubsub` package on `github.com/coder/websocket` |
| WS ping interval (default 20s) | none (`Endpoint.Ticker` declared, unused) | ping loop, `Config.PingInterval` |
| JMESPath filter validation + payload builder | missing | `ValidateFilter`, payload helpers |
| STOMP frame encode/parse | ✅ (buggy, see §2) | rewrite with tests |

### 1.2 Utilities (Python scripts → `pxgridctl` subcommands)

Command tree for `pxgridctl` (see D1).

| Python script | Service / API | Proposed Go command |
|---|---|---|
| `create-new-pxgrid-account` | control `AccountCreate`/`AccountActivate`, ERS approve | `account create` |
| `px-subscribe --services` (offline list / full lookup) | `ServiceLookup` × N | `services list [--lookup]` |
| `px-subscribe --service-details` | `ServiceLookup` | `services lookup NAME` |
| `px-subscribe --service --topic [--filter] [--subscribe-all] [--connect-only] [--session-dedup]` | pubsub | `subscribe --service --topic [--filter] [--all] [--connect-only] [--dedup]` |
| `px-publish` | `ServiceRegister`, reregister loop, pubsub SEND | `publish --service --topic [--interval] [--reregister-interval]` (also unregisters on exit, which Python doesn't do) |
| `session-query-all` | `com.cisco.ise.session/getSessions` (+`startTimestamp`, `filter`) | `session list` |
| `session-query-by-ip` | `getSessionByIpAddress` | `session by-ip IP` |
| `user-groups-query` | `getUserGroups` | `session user-groups` |
| `endpoint-query-all` | `com.cisco.ise.endpoint/getEndpoints` | `endpoint list` |
| `sgts-query-all` / `sgacls-query-all` / `matrix-query-all` | `config.trustsec` `getSecurityGroups` / `getSecurityGroupAcls` / `getEgressPolicies` | `trustsec sgts` / `sgacls` / `matrix` |
| `profiles-query-all` | `config.profiler/getProfiles` | `profiler profiles` |
| `sxp-query-bindings` | `com.cisco.ise.sxp/getBindings` (+`filter`) | `sxp bindings` |
| `system-query-all` | `com.cisco.ise.system` `getHealths` / `getPerformances` | `system health` / `system performance` |
| `anc-policy` (11 modes incl. bulk apply from file with 20 workers) | `com.cisco.ise.config.anc/*` | `anc policies`, `anc endpoints`, `anc get --mac`, `anc apply --mac\|--ip`, `anc apply-bulk --file [--workers 20]`, `anc clear --mac\|--ip`, `anc create-policy NAME --action`, `anc delete-policy NAME` |
| (none) | any service/API | `call --service S --api A [--data JSON\|@file]`, the generic escape hatch that replaces `callPxApi` and `fetchSessions` |

Shared CLI behaviour, matching Python:
- JSON on stdout, pretty-printed with sorted keys so `jq` pipelines keep
  working. Numbers decode via `UseNumber()` so large integers don't lose
  precision through float64.
- Logs go to stderr through `log/slog`. `-v` turns on debug. **Secrets are never logged.**
- Account activation is awaited before each operation, as the Python scripts do.

Not ported on purpose:
- Python's unused `--anc-nas-ip-address`.
- Python bugs: `StompFrame.parse` crashes on header values containing `:`
  because it uses `split(':')` with no maxsplit. The bulk-MAC reader chops the
  last character of a file with no trailing newline (`m[:-1]`). The dedup map
  has no eviction and grows forever.

---

## 2. Bugs found in the current Go code (fixed by this work)

Security:
1. **TLS verification is hard-disabled** (`InsecureSkipVerify: true`) in every
   command, with no way to turn it on.
2. **Secrets are logged in plain text**: `sendRestRequest` logs the auth struct,
   `RestRequest` logs the access secret, `connectWs` logs the access secret, and
   the commands log `--secret`. `callPxApi` also logs the whole config, secret included.

Correctness:
3. HTTP status is never checked. A 401/403/5xx gets fed to `json.Unmarshal`
   and surfaces as a misleading decode error.
4. An empty 2xx body (ISE returns these for some ANC operations) fails with
   `unexpected end of JSON input`.
5. `http.Client` has no timeout, so a stalled ISE hangs the CLI forever.
6. `services[0]` is indexed with no length check (`fetchSessions`, `callPxApi`),
   so an unknown or unauthorised service panics.
7. `rand.Intn(len(wsUrls_and_peers))` panics when the pubsub lookup returns no nodes.
8. The websocket read limit is the library default of **32 KiB**. Larger
   pxGrid messages (busy `sessionTopic` batches) kill the subscription with
   "read limited at 32769 bytes".
9. When the websocket drops, the listener goroutine exits but `main` keeps
   waiting for Ctrl-C, so the CLI hangs silently.
10. The library calls `log.Fatal*` (`connectWs`, `connectStomp`,
    `SubscribeTopic`, `Disconnect`), which kills the host process. A library
    must return errors.
11. `AccountActivate` is never called. Newly created or pending accounts never
    reach `ENABLED`, and the CLI fails with an opaque error.
12. `stomp.Parse`:
    - a header line with no `:` causes an index-out-of-range panic.
    - repeated headers keep the *last* value; STOMP 1.2 says the first wins.
    - STOMP 1.2 header escaping (`\c \n \r \\`) is not handled in either
      direction. That matters for `filter` headers containing MAC addresses
      (`:`). See risk R1.
    - `content-length` is ignored.
13. The `viper` config is non-functional. `PersistentPreRun` binds only
    persistent flags, the commands read `cmd.Flags()` directly, and the
    required-flag checks fire before any config is consulted, so
    `~/.go-sync-app.yaml` and env vars never take effect.
14. `listServices` is a stub that prints an empty line. `callPxApi` prints
    "Not yet implemented!" even though it does run.
15. Copy-paste leftovers in root: `Use: "go-sync-app"`, the Redis/session-replay
    description, the boilerplate `--toggle` flag, and `NAME HERE` copyright headers.
16. The websocket dial asks for the `echo` subprotocol for no apparent reason.
    It will be removed and verified against live ISE (R2).

Hygiene:
- `nhooyr.io/websocket` is deprecated and has moved to `github.com/coder/websocket`.
- `pxgrid/pxgrid.go.old` is dead code in the tree. Delete it (git history keeps it).
- `go 1.25` → `go 1.27`. Dependencies are stale (`x/sys v0.29` → current etc.).
- `interface{}` → `any`. `snake_case` locals → Go naming.

---

## 3. Target design

```
pxgrid/            control-plane client
  config.go        Config{Hosts, Port, NodeName, Password, Description,
                   TLS *tls.Config, Timeout, DiscoveryOverride, Logger *slog.Logger}
  tls.go           TLSConfig(TLSOptions{CAFile, CertFile, KeyFile, KeyPassword, Insecure})
  client.go        NewClient; AccountActivate; WaitForActivation; ServiceLookup;
                   ServiceRegister/Reregister/Unregister; AccessSecret (cached);
                   Query(ctx, Service, api, req, resp) — status-checked, empty-body tolerant
  account.go       CreateAccount(ctx, ...) — AccountCreate → AccountActivate → ERS approve (port 443 default)
  filter.go        ValidateFilter(string) error; QueryPayload helpers
  errors.go        *HTTPError{StatusCode, Body} usable with errors.As
stomp/             STOMP 1.2 frame Marshal/Unmarshal w/ escaping, ordered headers
pubsub/            Dial(ctx, wsURL, node, secret, tls, opts) → *Conn
                   Connect(ctx, host); Subscribe(ctx, dest, headers); Send(ctx, dest, body);
                   ReadMessage(ctx) → *stomp.Frame (skips CONNECTED/RECEIPT, ERROR → error);
                   Disconnect(ctx, receipt); ping loop; raised read limit
                   Helper: pxgrid.Client.SubscribeTopic(ctx, service, topic, opts) wiring
                   lookup → pubsub lookup → access secret → dial (one node or all).
cmd/pxgridctl/     cobra, RunE everywhere, errors returned not log.Fatal'd
internal/fakeise/  test-only fake pxGrid controller + REST + WS/STOMP broker (httptest TLS)
```

Rules: every network call takes a `context.Context`, there is no global state,
and there is no logging at Info or above inside the library (debug only,
through the injected `*slog.Logger`).

---

## 4. Execution steps

Each step lands as its own commit on `python-parity`. A step is done only when
its check passes.

1. **Toolchain + deps**: `go 1.27`, swap to `coder/websocket`, `go get -u`,
   `go mod tidy`, delete `pxgrid.go.old`.
   → check: `go build ./... && go vet ./...`
2. **CI first**, so every later step is gated (see §5).
   → check: workflow green on the branch.
3. **`stomp` rewrite + table tests**: round trip, escaping, malformed frames,
   NUL-in-body with `content-length`, duplicate headers, CRLF. Add fuzz test `FuzzUnmarshal`.
   → check: `go test -race ./stomp/...`
4. **`internal/fakeise`**: TLS httptest server implementing the control
   endpoints, a few service REST APIs, and a minimal STOMP broker over websocket.
   → check: used by the step 5–6 tests
5. **`pxgrid` client**: Config, TLS builder, activation, lookup, register
   family, access secret, Query, HTTP error type, discovery override, host
   failover, account creation. Tests against fakeise cover 401, empty body,
   timeouts, and override URL rewriting.
   → check: `go test -race ./pxgrid/...`, coverage ≥ 80%
6. **`pubsub`**: dial, CONNECT/SUBSCRIBE/SEND/DISCONNECT, ERROR handling, ping,
   large (>32 KiB) message, clean shutdown on ctx cancel, broker drop surfaces
   as an error.
   → check: `go test -race ./pubsub/...`
7. **CLI rework**: root, common flags/env, output helper, then the commands in
   §1.2. Each command gets a test executing the cobra command against fakeise
   and asserting stdout JSON.
   → check: `go test -race ./cmd/...`
8. **Docs**: README (install, auth modes, every command with an example, cert
   generation notes ported from the Python README), Taskfile targets (`build`,
   `test`, `lint`, `vuln`).
   → check: README commands copy-paste-run against fakeise or manually
9. **Live ISE smoke test** against the lab ISE (D7): a checklist in
   `docs/SMOKE.md` covering activate, lookup, session list, ANC
   apply/clear, subscribe sessionTopic with and without filter, publish custom
   topic, and subscribe-all with dedup.
   → check: all checklist items pass on the lab ISE

---

## 5. CI (`.github/workflows/ci.yml`)

Triggers: push to any branch, pull_request.

- `actions/setup-go` with `go-version-file: go.mod`, module cache enabled
- `go mod tidy -diff` (fails if go.mod/go.sum are stale)
- `gofmt -l` must be empty
- `go vet ./...`
- `golangci-lint` via `golangci/golangci-lint-action`, pinned version, with
  `.golangci.yml` enabling the defaults plus `gosec`, `errorlint`, `bodyclose`,
  `noctx`, `revive`, `misspell`
- `go test -race -shuffle=on -coverprofile=… ./...`
- `govulncheck ./...`
- Cross-compile smoke: `GOOS={linux,darwin,windows} GOARCH={amd64,arm64} go build ./cmd/...`
  (this avoids paying for macOS/Windows runners on a private repo)
- Short fuzz run on `stomp` (`-fuzztime=30s`)

Plus `.github/dependabot.yml` for `gomod` and `github-actions`, weekly.

---

## 6. Risks / unknowns

- **R1: STOMP header escaping vs ISE.** Spec-correct escaping of `:` in a
  `filter` header (e.g. a MAC address) has not been verified against ISE's
  broker. The Python client sends it unescaped, and its own parser would crash
  on such a frame. Needs a live check. Fallback: an option to send headers raw.
  *Resolved 2026-12-31:* the risk was real. ISE does **not** unescape headers, so
  `\c` broke any filter containing `:`. Outgoing frames now use
  `stomp.MarshalVerbatim` (raw values; CR/LF rejected). Verified live with
  generated sessions; see docs/SMOKE.md R14.
- **R2: dropping the `echo` subprotocol.** *Resolved 2026-12-30:* subscribe and
  publish work on all 3 lab brokers without it.
- **R3: JMESPath dialect.** We validate locally with
  `github.com/jmespath/go-jmespath` (strict spec, frozen but stable). If ISE
  accepts extensions, local validation could reject valid filters. Mitigation:
  `--no-validate-filter`.
- **R4: no live ISE in CI.** All automated coverage runs against a fake. The
  fake is only as accurate as my reading of the pxGrid wiki and the Python
  code; step 9 against the lab ISE closes that gap.

---

## 7. Decisions (2026-12-30)

- **D1 CLI:** single binary, renamed **`pxgridctl`** (`cmd/pxgridctl`), noun/verb
  tree per §1.2. Old camelCase commands removed, no aliases.
- **D2 TLS:** verify server certs by default; `--insecure` to skip.
- **D3 Keys:** encrypted PKCS#8 client keys supported via `github.com/youmark/pkcs8`
  (unencrypted PKCS#1/PKCS#8/EC via stdlib). The module has no tagged releases;
  pinned to `9cfb1fd311db` (2026-12-29), reviewed: adds IV/ciphertext length
  checks that turn malformed-key panics into errors, plus CI-only changes.
- **D8 ERS:** ERS API calls (account approval) use port **443** by default.
- **D4 Config:** `viper` dropped; flags with `PXGRID_*` env var defaults.
- **D5 API:** replaced outright, no backwards compatibility.
- **D6 Releases:** not now (later: GoReleaser on tags).
- **D7 Live ISE:** lab ISE at `192.168.1.8`, password auth (no certs). Step 9
  smoke test runs against it. Read-only calls are run freely; anything that
  mutates ISE state (ANC apply/clear on a dummy MAC, custom service
  register/publish) is confirmed with the owner first.

---

## 8. Status (2026-12-30)

| Step | State |
|---|---|
| 1 Toolchain + deps | ✅ |
| 2 CI | ✅ pushed; see run on `python-parity` |
| 3 stomp | ✅ 98.9% coverage, fuzzed |
| 4 fakeise | ✅ |
| 5 pxgrid | ✅ 83% coverage |
| 6 pubsub | ✅ 84% coverage |
| 7 pxgridctl | ✅ 90% coverage |
| 8 Docs | ✅ README, Taskfile, docs/SMOKE.md |
| 9 Live smoke | ✅ mostly; see docs/SMOKE.md "Last run". Open: R14 (needs live session events), real ANC apply (needs a known endpoint) |

Lab notes from an unauthenticated probe of 192.168.1.8:
- The ISE system cert is issued by ISE's internal CA, with SAN `DNS:ise-01.hareshaw.net`
  only. Verified TLS works with `-a ise-01.hareshaw.net -s <ISE CA chain>`, but not
  by IP. `--insecure` is not needed.
- ISE replies 401 with an empty reason phrase and a Tomcat HTML page. HTTPError
  now formats the status itself and drops HTML bodies.
