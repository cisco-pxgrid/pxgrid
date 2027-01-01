module github.com/cisco-pxgrid/pxgrid

go 1.27

require (
	github.com/coder/websocket v1.8.17
	github.com/jmespath/go-jmespath v0.4.0
	github.com/spf13/cobra v1.10.2
	github.com/spf13/pflag v1.1.0
	// pkcs8 has no tagged releases. This commit (2026-12-29) was reviewed: it adds
	// IV/ciphertext length checks (malformed keys error instead of panicking) plus
	// CI-only changes. Review the upstream diff before bumping.
	github.com/youmark/pkcs8 v0.0.0-20261229062344-9cfb1fd311db
)

require (
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	golang.org/x/crypto v0.62.0 // indirect
)

// Tags from before the move to cisco-pxgrid/pxgrid; they declare the old
// module path (github.com/einarnn/pxgrid-util-go) and cannot be used.
retract [v0.1.0, v0.3.0]
