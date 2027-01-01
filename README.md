# pxgrid

Go library and CLI (`pxgridctl`) for Cisco ISE pxGrid 2.0, with functional parity with
[cisco-pxgrid/python-advanced-examples](https://github.com/cisco-pxgrid/python-advanced-examples).

pxGrid docs:

- https://developer.cisco.com/site/pxgrid/
- https://github.com/cisco-pxgrid/pxgrid-rest-ws/wiki

API reference: [pkg.go.dev/github.com/cisco-pxgrid/pxgrid](https://pkg.go.dev/github.com/cisco-pxgrid/pxgrid).

## Quick start

You need an ISE node with pxGrid enabled and a pxGrid client account, plus
Go 1.27+ for the library or `go install` (older Go fetches 1.27
automatically). There are two ways to get an account:

- **Password-based:** enable password-based accounts in ISE (Administration →
  pxGrid Services → Settings), then run `pxgridctl account create` with an ISE
  admin that has ERS rights (see [below](#examples)). It prints the node name
  and password.
- **Certificate-based:** generate a client certificate in ISE (see
  [below](#generating-a-pxgrid-client-certificate-in-ise)), and pass it with
  `-c`/`-k`/`-p` instead of a password.

Use the ISE node's DNS name (the one in its certificate), and pass ISE's CA
chain with `PXGRID_SERVER_CERT` unless a system-trusted CA signed it.

### `pxgridctl`

Download a binary for Linux, macOS or Windows (amd64 or arm64) from
[Releases](https://github.com/cisco-pxgrid/pxgrid/releases) and check it
against `checksums.txt`, or install it with Go:

```sh
go install github.com/cisco-pxgrid/pxgrid/cmd/pxgridctl@latest

export PXGRID_HOSTS=ise.example.com PXGRID_NODE=my-client PXGRID_PASSWORD=...
export PXGRID_SERVER_CERT=~/ise-ca.pem

pxgridctl services list --lookup      # check the connection
pxgridctl session list                # active sessions
pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic
```

The first call activates the account. If ISE is waiting for an admin to
approve it, `pxgridctl` retries until it is approved. `pxgridctl --help` and
`pxgridctl <command> --help` list everything.

### Library

```sh
go get github.com/cisco-pxgrid/pxgrid@latest
```

```go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/cisco-pxgrid/pxgrid"
)

func main() {
	ctx := context.Background()

	tc, err := pxgrid.NewTLSConfig(pxgrid.TLSOptions{CAFile: os.Getenv("PXGRID_SERVER_CERT")})
	if err != nil {
		log.Fatal(err)
	}
	c, err := pxgrid.NewClient(pxgrid.Config{
		Hosts:     []string{"ise.example.com"},
		NodeName:  "my-client",
		Password:  os.Getenv("PXGRID_PASSWORD"),
		TLSConfig: tc,
	})
	if err != nil {
		log.Fatal(err)
	}
	// Waits while the account is pending approval in ISE.
	if err := c.WaitForActivation(ctx, 30*time.Second); err != nil {
		log.Fatal(err)
	}

	svc, err := c.LookupFirst(ctx, "com.cisco.ise.session")
	if err != nil {
		log.Fatal(err)
	}
	var resp struct {
		Sessions []json.RawMessage `json:"sessions"`
	}
	if err := c.Query(ctx, svc, "getSessions", pxgrid.QueryRequest{}, &resp); err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(resp.Sessions), "sessions")
}
```

For subscriptions, see the snippet under [Packages](#packages) and the
complete programs in [`examples/`](examples/).

## Packages

| Package | Purpose |
|---|---|
| `github.com/cisco-pxgrid/pxgrid` | Control-plane client: account activation/creation, service lookup/registration, access secrets, service REST queries, pubsub topic/broker discovery, reconnecting topic subscriptions, TLS config (incl. encrypted PKCS#8 client keys), JMESPath filter validation |
| `github.com/cisco-pxgrid/pxgrid/pubsub` | STOMP-over-websocket client for pxGrid pubsub: connect, subscribe (with filter), send, keepalive |
| `github.com/cisco-pxgrid/pxgrid/stomp` | STOMP 1.2 frame codec |

```go
c, err := pxgrid.NewClient(pxgrid.Config{
	Hosts:    []string{"ise.example.com"},
	NodeName: "my-client",
	Password: os.Getenv("PXGRID_PASSWORD"),
})
if err != nil { ... }
if err := c.WaitForActivation(ctx, time.Minute); err != nil { ... }

svc, err := c.LookupFirst(ctx, "com.cisco.ise.session")
var sessions json.RawMessage
err = c.Query(ctx, svc, "getSessions", pxgrid.QueryRequest{}, &sessions)

topic, err := c.LookupTopic(ctx, "com.cisco.ise.session", "sessionTopic")
sub, err := c.Subscribe(ctx, topic, pxgrid.SubscribeOptions{
	Headers:     map[string]string{"filter": "state == 'STARTED'"},
	OnReconnect: func(b pxgrid.Broker) { /* events were missed; re-sync */ },
})
defer func() {
	// Bound the wait for the broker's DISCONNECT receipt.
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = sub.Close(dctx)
}()
for {
	msg, err := sub.Read(ctx)
	if err != nil { break }
	fmt.Println(string(msg.Body))
}
```

`Client.Subscribe` reconnects by itself. If the broker connection fails,
`Read` tries the brokers in turn with backoff, fetches a fresh access secret
and subscribes again. pxGrid doesn't replay events, so anything published
while disconnected is lost; `OnReconnect` tells you when to re-sync (for
example with a REST query). A broker ERROR frame, such as a rejected filter,
is not retried. For a single connection without reconnects, use
`Client.DialBroker` and the `pubsub` package directly.

Complete programs for sessions, TrustSec, SXP bindings, subscriptions and
ANC are in [`examples/`](examples/).

## Building

Requires Go 1.27+ and, optionally, [Task](https://taskfile.dev).

```
task            # build bin/pxgridctl
task test       # race-enabled tests
task lint       # golangci-lint
task vuln       # govulncheck
task check      # everything CI runs (except cross-builds)
```

Without Task: `go build -o bin/pxgridctl ./cmd/pxgridctl`, or
`go install github.com/cisco-pxgrid/pxgrid/cmd/pxgridctl@latest`.

## `pxgridctl`

JSON goes to stdout (pretty-printed, sorted keys), so you can pipe it into `jq`.
Logs go to stderr, and `-v` turns on debug logging. Secrets are never logged.

### Connection options

Every global flag has an environment variable. Use the variables for secrets,
because command-line flags are visible in `ps` and in shell history.

| Flag | Env | |
|---|---|---|
| `-a, --host` | `PXGRID_HOSTS` | controller host(s); repeat or comma-separate for failover |
| `--port` | `PXGRID_PORT` | default 8910 |
| `-n, --node` | `PXGRID_NODE` | client node name |
| `-w, --password` | `PXGRID_PASSWORD` | node password (password auth) |
| `-d, --description` | `PXGRID_DESCRIPTION` | sent on activation |
| `-c, --client-cert` | `PXGRID_CLIENT_CERT` | client cert chain PEM (cert auth) |
| `-k, --client-key` | `PXGRID_CLIENT_KEY` | client key PEM; PKCS#1, SEC 1, PKCS#8, encrypted PKCS#8 |
| `-p, --client-key-password` | `PXGRID_CLIENT_KEY_PASSWORD` | for encrypted keys |
| `-s, --server-cert` | `PXGRID_SERVER_CERT` | extra CA/server certs to trust |
| `--insecure` | `PXGRID_INSECURE` | skip server cert verification (labs only) |
| `--discovery-override` | `PXGRID_DISCOVERY_OVERRIDE` | replace host in discovered URLs (labs without DNS) |
| `--timeout` | `PXGRID_TIMEOUT` | per-request timeout, default 10s |
| `--activation-retry` | `PXGRID_ACTIVATION_RETRY` | poll interval while awaiting approval, default 1m |

Server certificates are **verified by default**. If ISE uses a private CA,
pass that CA with `-s`. `--insecure` turns verification off.

Before every operation the account is activated. If the account is waiting for
approval in ISE, `pxgridctl` logs that and retries until an admin approves it
or you press Ctrl-C.

```
export PXGRID_HOSTS=ise.example.com PXGRID_NODE=my-client PXGRID_PASSWORD=...
export PXGRID_SERVER_CERT=~/ise-ca.pem
```

### Commands

| Command | pxGrid service / API | Python equivalent |
|---|---|---|
| `account create --ers-user U` (`$PXGRID_ERS_PASSWORD`, `--ers-port`, default 443) | `AccountCreate`, `AccountActivate`, ERS approve | `create-new-pxgrid-account` |
| `services list [--lookup]` | `ServiceLookup` | `px-subscribe --services` |
| `services lookup NAME` | `ServiceLookup` | `px-subscribe --service-details` |
| `call --service S --api A [--data JSON\|@file\|-]` | any | — |
| `session list [--start-timestamp T] [--filter F]` | `session/getSessions` | `session-query-all` |
| `session by-ip IP` | `session/getSessionByIpAddress` | `session-query-by-ip` |
| `session user-groups` | `session/getUserGroups` | `user-groups-query` |
| `endpoint list --created-since T \| --updated-since T` | `endpoint/getEndpoints` | `endpoint-query-all` |
| `trustsec sgts \| sgacls \| matrix` | `config.trustsec/getSecurityGroups` … | `sgts-` / `sgacls-` / `matrix-query-all` |
| `profiler profiles` | `config.profiler/getProfiles` | `profiles-query-all` |
| `sxp bindings [--filter F]` | `sxp/getBindings` | `sxp-query-bindings` |
| `system health \| performance` | `system/getHealths`, `getPerformances` | `system-query-all` |
| `anc policies \| endpoints \| get \| apply \| clear \| create-policy \| delete-policy` | `config.anc/*` | `anc-policy` |
| `anc apply-bulk --file F --policy P [--workers 20]` | `config.anc/applyEndpointByMacAddress` | `anc-policy --apply-anc-policy-by-mac-bulk` |
| `subscribe --service S --topic T [--filter F] [--all] [--connect-only] [--dedup]` (reconnects if a broker fails) | pubsub | `px-subscribe` |
| `publish --service S --topic T [--interval] [--count]` | `ServiceRegister` + pubsub | `px-publish` |

`--filter` takes a JMESPath expression, which ISE (3.3+) evaluates against
**each item**: each session or binding, on queries and on subscriptions. It
returns the items for which the expression is true, so write
`state == 'STARTED'`, not `sessions[?state == 'STARTED']`. The array form
matches nothing, and so do the examples in the Python README
([cisco-pxgrid/python-advanced-examples#5](https://github.com/cisco-pxgrid/python-advanced-examples/issues/5)).
Number fields need JMESPath literals, e.g. ``tag == `10` ``. The expression is
syntax-checked locally first with `go-jmespath`, which follows the spec
strictly; if ISE accepts an extension that it rejects, `--no-validate-filter`
skips the check. ISE appeared to cap filtered REST results at 2048 items in
testing.

### Examples

```
# MACs of started sessions
pxgridctl session list | jq '[.sessions[] | select(.state == "STARTED") | .macAddress]'

# Only started sessions, filtered by ISE
pxgridctl session list --filter "state == 'STARTED'"

# Session events for one MAC
pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic \
  --filter "callingStationId == '02:42:0A:14:04:23'"

# Follow session events from every broker, printing each event once
pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic --all --dedup

# Quarantine an endpoint, then clear it
pxgridctl anc apply --mac 02:42:0A:14:04:23 --policy QUARANTINE_POLICY
pxgridctl anc clear --mac 02:42:0A:14:04:23

# Create a password-based node (needs ISE admin with ERS rights)
PXGRID_ERS_PASSWORD=... pxgridctl -a ise.example.com -n my-client account create --ers-user admin
```

Password-based accounts must be enabled in ISE under Administration → pxGrid
Services → Settings. `account create` calls ERS on port 443, which presents ISE's
**Admin** certificate. That is often a different certificate (for example, the
default self-signed one) from the pxGrid certificate on 8910, so the `-s`
file must contain both. Concatenating the PEM files works.

## Known ISE behaviour

Observed against a 3-node ISE deployment while testing this code. None of it
is in the pxGrid docs; the library and CLI already handle the parts they can.

- **TLS: connect by DNS name.** ISE's pxGrid certificate usually has DNS SANs
  only, so connecting by IP fails verification. Trust ISE's internal CA chain
  (`-s`), not one node's leaf certificate, or connections to other nodes fail,
  such as the pubsub broker `subscribe` picks at random.
- **STOMP headers are taken verbatim.** ISE's broker does not undo STOMP 1.2
  header escaping, so an escaped `:` (`\c`) in a `filter` never matches.
  `pubsub` therefore sends header values raw and rejects values containing
  CR or LF.
- **Filters only work on ISE's own topics.** On a custom topic (see
  `publish`) ISE ignores the `filter` header and delivers everything.
- **Activation is slow.** `AccountActivate` took about 4 s per call, so every
  `pxgridctl` run and example starts with that delay.
- **ANC.** Apply by MAC needs an endpoint ISE already knows; otherwise ISE
  replies 404 "No existing association". By MAC, apply/clear answer `SUCCESS`
  at once; by IP, ISE maps the IP to the session's MAC and answers `RUNNING`,
  finishing asynchronously. The reply is
  `{operationId, status, affectedEndpoints, uniqueId}`, where `uniqueId` is the MAC.
- **SXP binding events arrive once per ISE node.** Every node running SXP
  publishes its own copy of each change; the top-level `source` names the
  node. De-duplicate on the binding if you need each change once.
- **Session `ipAddresses` can contain empty strings**, e.g.
  `["1.2.0.1", "", "2003:3002::2"]`.

## Generating a pxGrid client certificate in ISE

1. Administration → pxGrid Services → Client Management → Certificates.
2. Choose **Generate a single certificate (without a certificate signing request)**.
3. Fill in a Common Name. For the format, choose **PEM, key in PKCS8 PEM format
   (including certificate chain)**, and set a password.
4. Unzip the download. Then:

```
pxgridctl -a ise.example.com -n CN \
  -c CN_.cer -k CN_.key -p 'key password' -s ise-ca-chain.cer \
  services list --lookup
```

## Development

CI (`.github/workflows/ci.yml`) runs on every push and pull request. It runs
`go mod tidy -diff`, gofmt, vet, golangci-lint, race tests with coverage, a
STOMP fuzz pass, govulncheck, and cross-builds for linux/darwin/windows on
amd64 and arm64.

Library rules: every network call takes a `context.Context`; there is no
mutable package state; the library logs only through `Config.Logger`
(discarded by default), at Debug except for the Info notice while an account
awaits approval; and it returns errors instead of exiting. The one panic is
`stomp.New` with an odd number of header arguments, a programming error.

All tests run against `internal/fakeise`, an in-process fake of the pxGrid
control plane, the REST APIs, ERS, and the STOMP broker. See
[docs/SMOKE.md](docs/SMOKE.md) for the manual checklist against a real ISE.
