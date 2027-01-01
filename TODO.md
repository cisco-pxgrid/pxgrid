# TODO

- [ ] **Reconnecting subscriber in `pubsub`.** Every subscriber has to handle a
  broker dropping, and today each one writes that itself (the examples say
  "real code would reconnect"). Add reconnect with backoff, failover to the
  other brokers, and resubscribe with the same headers.
- [ ] **Release binaries with GoReleaser.** `go install` needs a Go toolchain.
  Build `pxgridctl` for linux/darwin/windows on amd64/arm64 and attach the
  builds to GitHub releases from a job triggered by tags.
- [ ] **Runnable `Example` functions** (`example_test.go`) for `pxgrid` and
  `pubsub`, so usage appears on pkg.go.dev; the `examples/` programs don't
  show there.
