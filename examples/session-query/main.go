// Command session-query lists active ISE sessions, optionally filtered by
// a JMESPath expression or looked up by IP address.
//
//	go run ./examples/session-query
//	go run ./examples/session-query -filter "state == 'STARTED'"
//	go run ./examples/session-query -ip 10.1.2.3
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
	"os"
	"os/signal"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const sessionService = "com.cisco.ise.session"

// Session holds the session fields this example prints; ISE sends many more.
type Session struct {
	Timestamp       string   `json:"timestamp"`
	State           string   `json:"state"`
	UserName        string   `json:"userName"`
	MACAddress      string   `json:"macAddress"`
	IPAddresses     []string `json:"ipAddresses"`
	NASIPAddress    string   `json:"nasIpAddress"`
	EndpointProfile string   `json:"endpointProfile"`
	SecurityGroup   string   `json:"ctsSecurityGroup"`
}

func main() {
	filter := flag.String("filter", "", "JMESPath expression ISE evaluates against each session, e.g. \"state == 'STARTED'\"")
	ip := flag.String("ip", "", "look up the session for this IP address instead of listing")
	flag.Parse()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	// Services can run on several ISE nodes; any instance will do.
	svc, err := c.LookupFirst(ctx, sessionService)
	if err != nil {
		log.Fatal(err)
	}

	var sessions []Session
	if *ip != "" {
		// Returns a single session object, or an empty body if none.
		var s Session
		if err := c.Query(ctx, svc, "getSessionByIpAddress", map[string]string{"ipAddress": *ip}, &s); err != nil {
			log.Fatal(err)
		}
		if s.MACAddress != "" {
			sessions = append(sessions, s)
		}
	} else {
		// The filter is evaluated by ISE per session, not against the whole
		// reply: "sessions[?state == 'STARTED']" matches nothing. Validating
		// locally turns a typo into a clear error instead of an empty result.
		if *filter != "" {
			if err := pxgrid.ValidateFilter(*filter); err != nil {
				log.Fatal(err)
			}
		}
		var resp struct {
			Sessions []Session `json:"sessions"`
		}
		if err := c.Query(ctx, svc, "getSessions", pxgrid.QueryRequest{Filter: *filter}, &resp); err != nil {
			log.Fatal(err)
		}
		sessions = resp.Sessions
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "MAC\tIP\tUSER\tSTATE\tSGT\tPROFILE\tNAS")
	for _, s := range sessions {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", s.MACAddress, strings.Join(nonEmpty(s.IPAddresses), ","),
			s.UserName, s.State, s.SecurityGroup, s.EndpointProfile, s.NASIPAddress)
	}
	_ = w.Flush()
	fmt.Fprintf(os.Stderr, "%d session(s)\n", len(sessions))
}

// nonEmpty drops blank entries; ISE sends them in ipAddresses.
func nonEmpty(ss []string) []string {
	return slices.DeleteFunc(ss, func(s string) bool { return s == "" })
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
