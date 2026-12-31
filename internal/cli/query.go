package cli

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

// Well-known ISE pxGrid 2.0 services.
var knownServices = []string{
	"com.cisco.endpoint.asset",
	"com.cisco.ise.config.anc",
	"com.cisco.ise.config.deployment.node",
	"com.cisco.ise.config.profiler",
	"com.cisco.ise.config.trustsec",
	"com.cisco.ise.endpoint",
	"com.cisco.ise.mdm",
	"com.cisco.ise.pubsub",
	"com.cisco.ise.radius",
	"com.cisco.ise.session",
	"com.cisco.ise.sxp",
	"com.cisco.ise.system",
	"com.cisco.ise.trustsec",
}

// query looks up service, calls api with body and prints the reply.
func (a *app) query(cmd *cobra.Command, service, api string, body any) error {
	ctx := cmd.Context()
	c, err := a.client(ctx)
	if err != nil {
		return err
	}
	svc, err := c.LookupFirst(ctx, service)
	if err != nil {
		return err
	}
	var raw json.RawMessage
	if err := c.Query(ctx, svc, api, body, &raw); err != nil {
		return err
	}
	return a.printJSON(raw)
}

// simpleCmd is a subcommand that calls one API with a fixed body.
func (a *app) simpleCmd(use, short, service, api string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.query(cmd, service, api, struct{}{})
		},
	}
}

// filteredCmd is a subcommand taking --start-timestamp and optionally a
// JMESPath --filter.
func (a *app) filteredCmd(use, short, service, api string, withFilter bool) *cobra.Command {
	var req pxgrid.QueryRequest
	var noValidate bool
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if req.Filter != "" && !noValidate {
				if err := pxgrid.ValidateFilter(req.Filter); err != nil {
					return err
				}
			}
			return a.query(cmd, service, api, req)
		},
	}
	cmd.Flags().StringVar(&req.StartTimestamp, "start-timestamp", "",
		"only return items changed since this time (e.g. 2026-01-01T00:00:00.000Z)")
	if withFilter {
		addFilterFlags(cmd, &req.Filter, &noValidate)
	}
	return cmd
}

func addFilterFlags(cmd *cobra.Command, filter *string, noValidate *bool) {
	cmd.Flags().StringVar(filter, "filter", "",
		"JMESPath expression ISE evaluates against each item (session, binding); items where it is true are returned, e.g. \"state == 'STARTED'\"")
	cmd.Flags().BoolVar(noValidate, "no-validate-filter", false, "send --filter without local JMESPath syntax validation")
}

func (a *app) servicesCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "services", Short: "Discover pxGrid services"}

	var lookup bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List well-known ISE services, or with --lookup, every instance of them",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !lookup {
				return a.printValue(knownServices)
			}
			ctx := cmd.Context()
			c, err := a.client(ctx)
			if err != nil {
				return err
			}
			all := []pxgrid.Service{}
			for _, name := range knownServices {
				svcs, err := c.ServiceLookup(ctx, name)
				if err != nil {
					return err
				}
				all = append(all, svcs...)
			}
			return a.printValue(all)
		},
	}
	list.Flags().BoolVar(&lookup, "lookup", false, "look up each service on the controller")

	get := &cobra.Command{
		Use:   "lookup SERVICE",
		Short: "Show all instances of a service and their properties",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			c, err := a.client(ctx)
			if err != nil {
				return err
			}
			svcs, err := c.ServiceLookup(ctx, args[0])
			if err != nil {
				return err
			}
			slices.SortFunc(svcs, func(x, y pxgrid.Service) int {
				if x.NodeName < y.NodeName {
					return -1
				}
				if x.NodeName > y.NodeName {
					return 1
				}
				return 0
			})
			return a.printValue(svcs)
		},
	}
	cmd.AddCommand(list, get)
	return cmd
}

func (a *app) callCmd() *cobra.Command {
	var service, api, data string
	cmd := &cobra.Command{
		Use:   "call",
		Short: "Call any service REST API",
		Long: `Call any pxGrid service REST API. The request body is --data: a JSON
document, @FILE to read it from a file, or - for stdin.`,
		Example: `  pxgridctl call --service com.cisco.ise.session --api getSessionByMacAddress \
    --data '{"macAddress":"00:11:22:33:44:55"}'`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := readArg(cmd, data)
			if err != nil {
				return err
			}
			if !json.Valid(body) {
				return fmt.Errorf("--data is not valid JSON")
			}
			return a.query(cmd, service, api, json.RawMessage(body))
		},
	}
	cmd.Flags().StringVar(&service, "service", "", "service name, e.g. com.cisco.ise.session")
	cmd.Flags().StringVar(&api, "api", "", "API name, e.g. getSessions")
	cmd.Flags().StringVar(&data, "data", "{}", "request body: JSON, @FILE or -")
	_ = cmd.MarkFlagRequired("service")
	_ = cmd.MarkFlagRequired("api")
	return cmd
}

func (a *app) sessionCmd() *cobra.Command {
	const svc = "com.cisco.ise.session"
	cmd := &cobra.Command{Use: "session", Short: "Session directory queries"}
	byIP := &cobra.Command{
		Use:   "by-ip IP",
		Short: "Get the active session for an IP address",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ip, err := netip.ParseAddr(args[0])
			if err != nil {
				return fmt.Errorf("invalid IP address %q", args[0])
			}
			return a.query(cmd, svc, "getSessionByIpAddress", map[string]string{"ipAddress": ip.String()})
		},
	}
	cmd.AddCommand(
		a.filteredCmd("list", "Get all sessions", svc, "getSessions", true),
		byIP,
		a.filteredCmd("user-groups", "Get groups of authenticated users", svc, "getUserGroups", false),
	)
	return cmd
}

func (a *app) endpointCmd() *cobra.Command {
	var (
		created, updated string
		startIndex       int
		count            int
		order            string
	)
	list := &cobra.Command{
		Use:   "list",
		Short: "Get endpoints created or updated since a timestamp",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if order != "ASC" && order != "DESC" {
				return fmt.Errorf("--order must be ASC or DESC")
			}
			req := map[string]any{
				"startIndex":      startIndex,
				"count":           count,
				"order":           order,
				"skipConfigCheck": true,
			}
			if updated != "" {
				req["startUpdateTimestamp"] = updated
			} else {
				req["startCreateTimestamp"] = created
			}
			return a.query(cmd, "com.cisco.ise.endpoint", "getEndpoints", req)
		},
	}
	f := list.Flags()
	f.StringVar(&created, "created-since", "", "start create timestamp (e.g. 2026-01-01T00:00:00.000+00:00)")
	f.StringVar(&updated, "updated-since", "", "start update timestamp")
	f.IntVar(&startIndex, "start-index", 0, "index of the first result")
	f.IntVar(&count, "count", 1000, "maximum number of results")
	f.StringVar(&order, "order", "DESC", "result order: ASC or DESC")
	list.MarkFlagsMutuallyExclusive("created-since", "updated-since")
	list.MarkFlagsOneRequired("created-since", "updated-since")

	cmd := &cobra.Command{Use: "endpoint", Short: "Endpoint queries"}
	cmd.AddCommand(list)
	return cmd
}

func (a *app) trustsecCmd() *cobra.Command {
	const svc = "com.cisco.ise.config.trustsec"
	cmd := &cobra.Command{Use: "trustsec", Short: "TrustSec configuration queries"}
	cmd.AddCommand(
		a.simpleCmd("sgts", "Get all security groups (SGTs)", svc, "getSecurityGroups"),
		a.simpleCmd("sgacls", "Get all security group ACLs", svc, "getSecurityGroupAcls"),
		a.simpleCmd("matrix", "Get all egress policy matrix cells", svc, "getEgressPolicies"),
	)
	return cmd
}

func (a *app) profilerCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "profiler", Short: "Profiler configuration queries"}
	cmd.AddCommand(a.simpleCmd("profiles", "Get all profiler profiles", "com.cisco.ise.config.profiler", "getProfiles"))
	return cmd
}

func (a *app) sxpCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "sxp", Short: "SXP queries"}
	cmd.AddCommand(a.filteredCmd("bindings", "Get all SXP bindings", "com.cisco.ise.sxp", "getBindings", true))
	return cmd
}

func (a *app) systemCmd() *cobra.Command {
	const svc = "com.cisco.ise.system"
	cmd := &cobra.Command{Use: "system", Short: "System health and performance metrics"}
	cmd.AddCommand(
		a.filteredCmd("health", "Get system health metrics", svc, "getHealths", false),
		a.filteredCmd("performance", "Get system performance metrics", svc, "getPerformances", false),
	)
	return cmd
}

func (a *app) accountCmd() *cobra.Command {
	var ersUser, ersPassword string
	var ersPort int
	create := &cobra.Command{
		Use:   "create",
		Short: "Create, activate and approve a password-based pxGrid node",
		Long: `Create a password-based pxGrid client node using ISE admin (ERS)
credentials, then activate and approve it. Prints the node name and its
generated password. Uses --host (first one), --node and --description.

Password-based accounts must be allowed in ISE (Administration > pxGrid
Services > Settings), and the admin needs ERS rights.

ERS (port 443) presents ISE's Admin certificate, which is often issued
differently from the pxGrid certificate on 8910. --server-cert must trust
both; a PEM file with several certificates works.

If approval fails after the node was created, the node name and password are
still printed so the node can be approved in the ISE UI.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(a.hosts) == 0 || a.node == "" {
				return fmt.Errorf("--host and --node are required")
			}
			if ersUser == "" || ersPassword == "" {
				return fmt.Errorf("--ers-user and --ers-password (or their env vars) are required")
			}
			tc, err := a.tlsConfig()
			if err != nil {
				return err
			}
			acct, err := pxgrid.CreateAccount(cmd.Context(), pxgrid.CreateAccountRequest{
				Host: a.hosts[0], Port: a.port, ERSPort: ersPort,
				NodeName: a.node, Description: a.description,
				AdminUser: ersUser, AdminPassword: ersPassword,
				TLSConfig: tc, Timeout: a.timeout, Logger: a.log,
			})
			if err != nil && acct != nil {
				// The node exists but is not fully set up. Its password cannot
				// be fetched again, so print it before failing.
				a.log.Error("node created but not approved; approve it in the ISE UI", "node", acct.NodeName)
				_ = a.printValue(acct)
			}
			if err != nil {
				return err
			}
			return a.printValue(acct)
		},
	}
	f := create.Flags()
	envFlag(f, "ers-user", "PXGRID_ERS_USER", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVar(&ersUser, name, "", usage)
	}, "ISE admin user with ERS rights")
	envFlag(f, "ers-password", "PXGRID_ERS_PASSWORD", func(fs *pflag.FlagSet, name, usage string) {
		fs.StringVar(&ersPassword, name, "", usage)
	}, "ISE admin password")
	f.IntVar(&ersPort, "ers-port", pxgrid.DefaultERSPort, "ISE ERS API port")

	cmd := &cobra.Command{Use: "account", Short: "pxGrid account management"}
	cmd.AddCommand(create)
	return cmd
}
