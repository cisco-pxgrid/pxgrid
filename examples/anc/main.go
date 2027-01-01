// Command anc shows Adaptive Network Control (ANC) policies and applies or
// clears them on endpoints.
//
//	go run ./examples/anc                                   # policies, and endpoints that have one
//	go run ./examples/anc -mac 00:11:22:33:44:55            # the policy on one endpoint
//	go run ./examples/anc -mac 00:11:22:33:44:55 -policy Quarantine
//	go run ./examples/anc -mac 00:11:22:33:44:55 -clear
//
// Applying a policy by MAC needs the endpoint to be known to ISE; ISE
// replies 404 "No existing association" otherwise.
//
// Connection settings come from PXGRID_HOSTS (comma separated),
// PXGRID_NODE, PXGRID_PASSWORD and, if ISE's certificate is not signed by
// a system-trusted CA, PXGRID_SERVER_CERT (a PEM CA bundle).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const ancService = "com.cisco.ise.config.anc"

// Policy is an ANC policy.
type Policy struct {
	Name    string   `json:"name"`
	Actions []string `json:"actions"` // QUARANTINE, SHUT_DOWN, PORT_BOUNCE, RE_AUTHENTICATE
}

// Endpoint is an endpoint with an ANC policy applied.
type Endpoint struct {
	MACAddress string `json:"macAddress"`
	PolicyName string `json:"policyName"`
}

// Operation is the reply to an apply or clear.
type Operation struct {
	OperationID       string `json:"operationId"`
	Status            string `json:"status"` // SUCCESS, FAILURE or RUNNING
	AffectedEndpoints int    `json:"affectedEndpoints"`
	UniqueID          string `json:"uniqueId"` // the MAC address
}

func main() {
	mac := flag.String("mac", "", "endpoint MAC address")
	policy := flag.String("policy", "", "apply this ANC policy to -mac")
	clearPolicy := flag.Bool("clear", false, "clear the ANC policy from -mac")
	flag.Parse()
	if (*policy != "" || *clearPolicy) && *mac == "" {
		log.Fatal("-policy and -clear need -mac")
	}
	if *policy != "" && *clearPolicy {
		log.Fatal("use -policy or -clear, not both")
	}
	if *mac != "" {
		// ISE stores MACs upper case and colon separated.
		hw, err := net.ParseMAC(*mac)
		if err != nil || len(hw) != 6 {
			log.Fatalf("invalid MAC address %q", *mac)
		}
		*mac = strings.ToUpper(hw.String())
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	svc, err := c.LookupFirst(ctx, ancService)
	if err != nil {
		log.Fatal(err)
	}

	switch {
	case *policy != "" || *clearPolicy:
		api, req := "clearEndpointByMacAddress", map[string]string{"macAddress": *mac}
		if *policy != "" {
			api, req["policyName"] = "applyEndpointByMacAddress", *policy
		}
		var op Operation
		if err := c.Query(ctx, svc, api, req, &op); err != nil {
			log.Fatal(err)
		}
		// By MAC, ISE usually finishes at once (SUCCESS); RUNNING means it
		// is still working, and the result is published on the ANC
		// service's statusTopic.
		fmt.Printf("%s %s: %s (%d endpoint(s), operation %s)\n",
			api, op.UniqueID, op.Status, op.AffectedEndpoints, op.OperationID)

	case *mac != "":
		var ep Endpoint
		if err := c.Query(ctx, svc, "getEndpointByMacAddress", map[string]string{"macAddress": *mac}, &ep); err != nil {
			log.Fatal(err)
		}
		if ep.PolicyName == "" {
			fmt.Printf("%s: no ANC policy\n", *mac)
		} else {
			fmt.Printf("%s: %s\n", *mac, ep.PolicyName)
		}

	default:
		var policies struct {
			Policies []Policy `json:"policies"`
		}
		if err := c.Query(ctx, svc, "getPolicies", struct{}{}, &policies); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Policies:")
		for _, p := range policies.Policies {
			fmt.Printf("  %s: %s\n", p.Name, strings.Join(p.Actions, ", "))
		}
		var endpoints struct {
			Endpoints []Endpoint `json:"endpoints"`
		}
		if err := c.Query(ctx, svc, "getEndpoints", struct{}{}, &endpoints); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Endpoints with a policy: %d\n", len(endpoints.Endpoints))
		for _, e := range endpoints.Endpoints {
			fmt.Printf("  %s: %s\n", e.MACAddress, e.PolicyName)
		}
	}
}

// connect builds a pxGrid client from the environment and waits until the
// account is enabled (a new account stays PENDING until an ISE admin
// approves it).
func connect(ctx context.Context) (*pxgrid.Client, error) {
	for _, k := range []string{"PXGRID_HOSTS", "PXGRID_NODE", "PXGRID_PASSWORD"} {
		if os.Getenv(k) == "" {
			return nil, fmt.Errorf("$%s is not set", k)
		}
	}
	// An empty CAFile means the system trust store.
	tc, err := pxgrid.NewTLSConfig(pxgrid.TLSOptions{CAFile: os.Getenv("PXGRID_SERVER_CERT")})
	if err != nil {
		return nil, err
	}
	c, err := pxgrid.NewClient(pxgrid.Config{
		Hosts:     strings.Split(os.Getenv("PXGRID_HOSTS"), ","),
		NodeName:  os.Getenv("PXGRID_NODE"),
		Password:  os.Getenv("PXGRID_PASSWORD"),
		TLSConfig: tc,
	})
	if err != nil {
		return nil, err
	}
	return c, c.WaitForActivation(ctx, 30*time.Second)
}
