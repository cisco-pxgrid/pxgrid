# TODO

- [x] **Reconnecting subscriber** (`Client.Subscribe` in package `pxgrid`,
  which has the discovery and credentials it needs). Reconnect with backoff,
  failover to the other brokers, and resubscribe with the same headers.
- [x] **Release binaries with GoReleaser.** `go install` needs a Go toolchain.
  Build `pxgridctl` for linux/darwin/windows on amd64/arm64 and attach the
  builds to GitHub releases from a job triggered by tags.
- [ ] **Runnable `Example` functions** (`example_test.go`) for `pxgrid` and
  `pubsub`, so usage appears on pkg.go.dev; the `examples/` programs don't
  show there.
