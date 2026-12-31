package cli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

const ancService = "com.cisco.ise.config.anc"

var ancActions = []string{"QUARANTINE", "SHUT_DOWN", "PORT_BOUNCE", "RE_AUTHENTICATE"}

// normalizeMAC validates a 48-bit MAC and returns it as ISE prints it
// (upper case, colon separated).
func normalizeMAC(s string) (string, error) {
	hw, err := net.ParseMAC(s)
	if err != nil || len(hw) != 6 {
		return "", fmt.Errorf("invalid MAC address %q", s)
	}
	return strings.ToUpper(hw.String()), nil
}

// endpointTarget turns --mac/--ip into an API suffix and request fields.
func endpointTarget(mac, ip string) (suffix string, req map[string]any, err error) {
	switch {
	case mac != "":
		m, err := normalizeMAC(mac)
		if err != nil {
			return "", nil, err
		}
		return "ByMacAddress", map[string]any{"macAddress": m}, nil
	case ip != "":
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return "", nil, fmt.Errorf("invalid IP address %q", ip)
		}
		return "ByIpAddress", map[string]any{"ipAddress": a.String()}, nil
	}
	return "", nil, fmt.Errorf("one of --mac or --ip is required")
}

func (a *app) ancCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "anc", Short: "Adaptive Network Control policies"}

	var getMAC string
	get := &cobra.Command{
		Use:   "get",
		Short: "Get the ANC policy applied to an endpoint",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := normalizeMAC(getMAC)
			if err != nil {
				return err
			}
			return a.query(cmd, ancService, "getEndpointByMacAddress", map[string]string{"macAddress": m})
		},
	}
	get.Flags().StringVar(&getMAC, "mac", "", "endpoint MAC address")
	_ = get.MarkFlagRequired("mac")

	var applyMAC, applyIP, applyPolicy string
	apply := &cobra.Command{
		Use:   "apply",
		Short: "Apply an ANC policy to an endpoint by MAC or IP",
		Long: `Apply a named ANC policy. By MAC, the endpoint need not have an active
session but must be known to ISE; otherwise ISE replies 404 "No existing
association for MAC address". By IP, ISE maps the address to the MAC of an
active session.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			suffix, req, err := endpointTarget(applyMAC, applyIP)
			if err != nil {
				return err
			}
			req["policyName"] = applyPolicy
			return a.query(cmd, ancService, "applyEndpoint"+suffix, req)
		},
	}
	apply.Flags().StringVar(&applyMAC, "mac", "", "endpoint MAC address")
	apply.Flags().StringVar(&applyIP, "ip", "", "endpoint IP address (must have an active session)")
	apply.Flags().StringVar(&applyPolicy, "policy", "", "ANC policy name")
	_ = apply.MarkFlagRequired("policy")
	apply.MarkFlagsMutuallyExclusive("mac", "ip")
	apply.MarkFlagsOneRequired("mac", "ip")

	var clearMAC, clearIP string
	clearCmd := &cobra.Command{
		Use:   "clear",
		Short: "Clear the ANC policy from an endpoint by MAC or IP",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			suffix, req, err := endpointTarget(clearMAC, clearIP)
			if err != nil {
				return err
			}
			return a.query(cmd, ancService, "clearEndpoint"+suffix, req)
		},
	}
	clearCmd.Flags().StringVar(&clearMAC, "mac", "", "endpoint MAC address")
	clearCmd.Flags().StringVar(&clearIP, "ip", "", "endpoint IP address (must have an active session)")
	clearCmd.MarkFlagsMutuallyExclusive("mac", "ip")
	clearCmd.MarkFlagsOneRequired("mac", "ip")

	var actions []string
	create := &cobra.Command{
		Use:   "create-policy NAME",
		Short: "Create an ANC policy",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			for _, act := range actions {
				if !slices.Contains(ancActions, act) {
					return fmt.Errorf("invalid --action %q (want one of %s)", act, strings.Join(ancActions, ", "))
				}
			}
			return a.query(cmd, ancService, "createPolicy", map[string]any{"name": args[0], "actions": actions})
		},
	}
	create.Flags().StringSliceVar(&actions, "action", nil, "policy action: "+strings.Join(ancActions, ", ")+" (repeatable)")
	_ = create.MarkFlagRequired("action")

	del := &cobra.Command{
		Use:   "delete-policy NAME",
		Short: "Delete an ANC policy",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.query(cmd, ancService, "deletePolicyByName", map[string]string{"name": args[0]})
		},
	}

	cmd.AddCommand(
		a.simpleCmd("policies", "Get all ANC policies", ancService, "getPolicies"),
		a.simpleCmd("endpoints", "Get all endpoints with an ANC policy applied", ancService, "getEndpoints"),
		get, apply, a.ancBulkCmd(), clearCmd, create, del,
	)
	return cmd
}

// readMACs reads one MAC per line, skipping blanks and # comments.
func readMACs(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var macs []string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		m, err := normalizeMAC(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		macs = append(macs, m)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(macs) == 0 {
		return nil, fmt.Errorf("%s: no MAC addresses found", path)
	}
	return macs, nil
}

func (a *app) ancBulkCmd() *cobra.Command {
	var file, policy string
	var workers int
	cmd := &cobra.Command{
		Use:   "apply-bulk",
		Short: "Apply an ANC policy to every MAC address in a file",
		Long: `Apply a named ANC policy to MAC addresses read from a file, one per line
(blank lines and # comments are skipped), using concurrent requests. Prints a
JSON summary and exits non-zero if any request failed.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if workers < 1 {
				return fmt.Errorf("--workers must be at least 1")
			}
			macs, err := readMACs(file)
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			c, err := a.client(ctx)
			if err != nil {
				return err
			}
			svc, err := c.LookupFirst(ctx, ancService)
			if err != nil {
				return err
			}

			type failure struct {
				MACAddress string `json:"macAddress"`
				Error      string `json:"error"`
			}
			var (
				mu       sync.Mutex
				failures = []failure{}
				work     = make(chan string)
				wg       sync.WaitGroup
			)
			for range workers {
				wg.Go(func() {
					for m := range work {
						var raw json.RawMessage
						err := c.Query(ctx, svc, "applyEndpointByMacAddress",
							map[string]string{"macAddress": m, "policyName": policy}, &raw)
						if err != nil {
							mu.Lock()
							failures = append(failures, failure{m, err.Error()})
							mu.Unlock()
							continue
						}
						a.log.DebugContext(ctx, "applied ANC policy", "mac", m, "policy", policy)
					}
				})
			}
		feed:
			for _, m := range macs {
				select {
				case work <- m:
				case <-ctx.Done():
					break feed
				}
			}
			close(work)
			wg.Wait()

			slices.SortFunc(failures, func(x, y failure) int { return strings.Compare(x.MACAddress, y.MACAddress) })
			if err := a.printValue(map[string]any{
				"policy":    policy,
				"total":     len(macs),
				"succeeded": len(macs) - len(failures),
				"failed":    failures,
			}); err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(failures) > 0 {
				return fmt.Errorf("%d of %d requests failed", len(failures), len(macs))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "file of MAC addresses, one per line")
	cmd.Flags().StringVar(&policy, "policy", "", "ANC policy name")
	cmd.Flags().IntVar(&workers, "workers", 20, "concurrent requests")
	_ = cmd.MarkFlagRequired("file")
	_ = cmd.MarkFlagRequired("policy")
	return cmd
}
