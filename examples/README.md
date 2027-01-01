# Examples

Small, self-contained programs that use the `pxgrid` and `pubsub` packages.
Each is one `main.go` you can copy and adapt. They share a `connect`
function (repeated in each, so every file stands alone) that reads the same
environment variables as `pxgridctl`:

| Variable | |
|---|---|
| `PXGRID_HOSTS` | ISE pxGrid node(s), comma separated; use names that match the certificate |
| `PXGRID_NODE` | pxGrid client account name |
| `PXGRID_PASSWORD` | its password (see `pxgridctl account create`) |
| `PXGRID_SERVER_CERT` | PEM CA bundle for ISE's pxGrid certificate, unless a system-trusted CA signed it |

| Example | Shows |
|---|---|
| [`session-query`](session-query/main.go) | `getSessions` with a JMESPath filter, `getSessionByIpAddress` |
| [`trustsec-config`](trustsec-config/main.go) | security groups, SGACLs and the egress matrix, joined by ID |
| [`sxp-bindings`](sxp-bindings/main.go) | IP-SGT bindings, filtered by SGT |
| [`subscribe-sessions`](subscribe-sessions/main.go) | reconnecting subscription with broker failover, filter, clean disconnect |
| [`subscribe-bindings`](subscribe-bindings/main.go) | IP-SGT binding change events |
| [`anc`](anc/main.go) | ANC policies, endpoint status, apply and clear by MAC |

```sh
export PXGRID_HOSTS=ise.example.com PXGRID_NODE=my-client PXGRID_PASSWORD=...
go run ./examples/session-query -filter "state == 'STARTED'"
```

Filters are evaluated by ISE against each item (session, binding), not the
whole reply: write `state == 'STARTED'`, not `sessions[?state == 'STARTED']`.
Numbers need JMESPath literals: ``tag == `10` ``.
