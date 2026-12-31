// Package cli implements the pxgridctl command tree.
package cli

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const envAnnotation = "pxgridctl_env"

// app holds global options and shared state for one invocation.
type app struct {
	stdout, stderr io.Writer
	outMu          sync.Mutex
	log            *slog.Logger

	hosts             []string
	port              int
	node              string
	password          string
	description       string
	clientCert        string
	clientKey         string
	clientKeyPassword string
	serverCert        string
	insecure          bool
	discoveryOverride string
	timeout           time.Duration
	activationRetry   time.Duration
	verbose           bool
}

// NewRootCmd builds the pxgridctl command tree writing to stdout/stderr.
func NewRootCmd(stdout, stderr io.Writer) *cobra.Command {
	a := &app{stdout: stdout, stderr: stderr}
	root := &cobra.Command{
		Use:   "pxgridctl",
		Short: "Query, subscribe and publish on Cisco ISE pxGrid 2.0",
		Long: `pxgridctl talks to Cisco ISE pxGrid 2.0: service discovery, service REST
APIs (sessions, ANC, TrustSec, SXP, profiler, system), pubsub subscribe and
publish, and pxGrid account creation.

JSON results go to stdout; logs go to stderr. Every global flag can also be
set through the environment variable shown in its help text.`,
		Version:      version(),
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			if err := applyEnv(cmd.Flags()); err != nil {
				return err
			}
			level := slog.LevelInfo
			if a.verbose {
				level = slog.LevelDebug
			}
			a.log = slog.New(slog.NewTextHandler(a.stderr, &slog.HandlerOptions{Level: level}))
			return nil
		},
	}
	root.SetOut(stdout)
	root.SetErr(stderr)

	pf := root.PersistentFlags()
	envFlag(pf, "host", "PXGRID_HOSTS", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringSliceVarP(&a.hosts, name, "a", nil, usage)
	}, "pxGrid controller host name or IP (repeat or comma-separate for failover)")
	envFlag(pf, "port", "PXGRID_PORT", func(fs *pflag.FlagSet, name, usage string) {
		fs.IntVar(&a.port, name, pxgrid.DefaultPort, usage)
	}, "pxGrid controller port")
	envFlag(pf, "node", "PXGRID_NODE", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.node, name, "n", "", usage)
	}, "pxGrid client node name")
	envFlag(pf, "password", "PXGRID_PASSWORD", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.password, name, "w", "", usage)
	}, "pxGrid node password (prefer the env var; flags show up in ps)")
	envFlag(pf, "description", "PXGRID_DESCRIPTION", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.description, name, "d", "", usage)
	}, "pxGrid node description sent on activation")
	envFlag(pf, "client-cert", "PXGRID_CLIENT_CERT", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.clientCert, name, "c", "", usage)
	}, "client certificate chain PEM file")
	envFlag(pf, "client-key", "PXGRID_CLIENT_KEY", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.clientKey, name, "k", "", usage)
	}, "client private key PEM file (default: read from --client-cert)")
	envFlag(pf, "client-key-password", "PXGRID_CLIENT_KEY_PASSWORD", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.clientKeyPassword, name, "p", "", usage)
	}, "password for an encrypted PKCS#8 client key")
	envFlag(pf, "server-cert", "PXGRID_SERVER_CERT", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVarP(&a.serverCert, name, "s", "", usage)
	}, "PEM file of CA/server certificates to trust (added to system roots)")
	envFlag(pf, "insecure", "PXGRID_INSECURE", func(fs *pflag.FlagSet, name, usage string) {
		fs.BoolVar(&a.insecure, name, false, usage)
	}, "skip server certificate verification (unsafe; labs only)")
	envFlag(pf, "discovery-override", "PXGRID_DISCOVERY_OVERRIDE", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVar(&a.discoveryOverride, name, "", usage)
	}, "replace the host in discovered service URLs (labs without DNS)")
	envFlag(pf, "timeout", "PXGRID_TIMEOUT", func(fs *pflag.FlagSet, name, usage string) {
		fs.DurationVar(&a.timeout, name, pxgrid.DefaultTimeout, usage)
	}, "timeout for each REST request")
	envFlag(pf, "activation-retry", "PXGRID_ACTIVATION_RETRY", func(fs *pflag.FlagSet, name, usage string) {
		fs.DurationVar(&a.activationRetry, name, time.Minute, usage)
	}, "retry interval while the account awaits approval in ISE")
	pf.BoolVarP(&a.verbose, "verbose", "v", false, "debug logging to stderr")

	root.AddCommand(
		a.accountCmd(),
		a.servicesCmd(),
		a.callCmd(),
		a.sessionCmd(),
		a.endpointCmd(),
		a.trustsecCmd(),
		a.profilerCmd(),
		a.sxpCmd(),
		a.systemCmd(),
		a.ancCmd(),
		a.subscribeCmd(),
		a.publishCmd(),
	)
	return root
}

func version() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "(devel)"
}

// envFlag defines a flag via def and records its environment variable.
func envFlag(fs *pflag.FlagSet, name, env string, def func(*pflag.FlagSet, string, string), usage string) {
	def(fs, name, usage+" [$"+env+"]")
	_ = fs.SetAnnotation(name, envAnnotation, []string{env})
}

// applyEnv sets flags that were not given on the command line from their
// environment variables.
func applyEnv(fs *pflag.FlagSet) error {
	var err error
	fs.VisitAll(func(f *pflag.Flag) {
		envs := f.Annotations[envAnnotation]
		if err != nil || f.Changed || len(envs) == 0 {
			return
		}
		v, ok := os.LookupEnv(envs[0])
		if !ok {
			return
		}
		if serr := fs.Set(f.Name, v); serr != nil {
			err = fmt.Errorf("invalid $%s: %w", envs[0], serr)
		}
	})
	return err
}

// tlsConfig builds the TLS config from global flags.
func (a *app) tlsConfig() (*tls.Config, error) {
	return pxgrid.NewTLSConfig(pxgrid.TLSOptions{
		CAFile:      a.serverCert,
		CertFile:    a.clientCert,
		KeyFile:     a.clientKey,
		KeyPassword: a.clientKeyPassword,
		Insecure:    a.insecure,
	})
}

// client builds a pxGrid client from global flags and waits for the
// account to be enabled.
func (a *app) client(ctx context.Context) (*pxgrid.Client, error) {
	if len(a.hosts) == 0 {
		return nil, fmt.Errorf("--host (or $PXGRID_HOSTS) is required")
	}
	if a.node == "" {
		return nil, fmt.Errorf("--node (or $PXGRID_NODE) is required")
	}
	tc, err := a.tlsConfig()
	if err != nil {
		return nil, err
	}
	c, err := pxgrid.NewClient(pxgrid.Config{
		Hosts:             a.hosts,
		Port:              a.port,
		NodeName:          a.node,
		Password:          a.password,
		Description:       a.description,
		TLSConfig:         tc,
		Timeout:           a.timeout,
		DiscoveryOverride: a.discoveryOverride,
		Logger:            a.log,
	})
	if err != nil {
		return nil, err
	}
	if err := c.WaitForActivation(ctx, a.activationRetry); err != nil {
		return nil, err
	}
	return c, nil
}

// printJSON pretty-prints a JSON document to stdout with sorted keys.
// Numbers keep their exact text. An empty document prints as {}.
func (a *app) printJSON(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		data = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return fmt.Errorf("reply is not JSON: %w", err)
	}
	return a.printValue(v)
}

// printValue pretty-prints v as JSON to stdout.
func (a *app) printValue(v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	a.outMu.Lock()
	defer a.outMu.Unlock()
	_, err := a.stdout.Write(buf.Bytes())
	return err
}

// readArg returns s, or the contents of the file when s is "@path", or
// stdin when s is "-".
func readArg(cmd *cobra.Command, s string) ([]byte, error) {
	switch {
	case s == "-":
		return io.ReadAll(cmd.InOrStdin())
	case strings.HasPrefix(s, "@"):
		return os.ReadFile(s[1:])
	default:
		return []byte(s), nil
	}
}
