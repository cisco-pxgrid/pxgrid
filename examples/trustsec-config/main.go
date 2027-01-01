// Command trustsec-config fetches TrustSec configuration (security groups,
// SGACLs and the egress policy matrix) and prints the matrix with the IDs
// resolved to names.
//
//	go run ./examples/trustsec-config
//
// Connection settings come from PXGRID_HOSTS (comma separated),
// PXGRID_NODE, PXGRID_PASSWORD and, if ISE's certificate is not signed by
// a system-trusted CA, PXGRID_SERVER_CERT (a PEM CA bundle).
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const trustsecConfigService = "com.cisco.ise.config.trustsec"

// SecurityGroup is a security group (SGT).
type SecurityGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Tag         int    `json:"tag"`
}

// SecurityGroupACL is a security group ACL (SGACL).
type SecurityGroupACL struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IPVersion string `json:"ipVersion"`
	ACL       string `json:"acl"`
}

// EgressPolicy is one cell of the egress policy matrix.
type EgressPolicy struct {
	ID                         string   `json:"id"`
	Name                       string   `json:"name"`
	SourceSecurityGroupID      string   `json:"sourceSecurityGroupId"`
	DestinationSecurityGroupID string   `json:"destinationSecurityGroupId"`
	SGACLIDs                   []string `json:"sgaclIds"`
	Status                     string   `json:"status"`
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	svc, err := c.LookupFirst(ctx, trustsecConfigService)
	if err != nil {
		log.Fatal(err)
	}

	// Each API also accepts {"startTimestamp": ...} to fetch only changes;
	// an empty request returns everything.
	var sgts struct {
		SecurityGroups []SecurityGroup `json:"securityGroups"`
	}
	var sgacls struct {
		SecurityGroupACLs []SecurityGroupACL `json:"securityGroupAcls"`
	}
	var matrix struct {
		EgressPolicies []EgressPolicy `json:"egressPolicies"`
	}
	for api, resp := range map[string]any{
		"getSecurityGroups":    &sgts,
		"getSecurityGroupAcls": &sgacls,
		"getEgressPolicies":    &matrix,
	} {
		if err := c.Query(ctx, svc, api, struct{}{}, resp); err != nil {
			log.Fatalf("%s: %v", api, err)
		}
	}

	groups := map[string]SecurityGroup{}
	for _, g := range sgts.SecurityGroups {
		groups[g.ID] = g
	}
	aclNames := map[string]string{}
	for _, a := range sgacls.SecurityGroupACLs {
		aclNames[a.ID] = a.Name
	}
	group := func(id string) string {
		if g, ok := groups[id]; ok {
			return fmt.Sprintf("%s (%d)", g.Name, g.Tag)
		}
		return id
	}

	fmt.Printf("%d security groups, %d SGACLs, %d matrix cells\n\n",
		len(sgts.SecurityGroups), len(sgacls.SecurityGroupACLs), len(matrix.EgressPolicies))
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "SOURCE\tDESTINATION\tSTATUS\tSGACLS")
	for _, p := range matrix.EgressPolicies {
		var acls []string
		for _, id := range p.SGACLIDs {
			if n, ok := aclNames[id]; ok {
				id = n
			}
			acls = append(acls, id)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", group(p.SourceSecurityGroupID),
			group(p.DestinationSecurityGroupID), p.Status, strings.Join(acls, ", "))
	}
	_ = w.Flush()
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
