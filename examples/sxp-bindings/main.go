// Command sxp-bindings lists the IP-SGT bindings ISE knows via SXP,
// optionally only those for one SGT or matching a JMESPath filter.
//
//	go run ./examples/sxp-bindings
//	go run ./examples/sxp-bindings -tag 10
//	go run ./examples/sxp-bindings -filter "starts_with(ipPrefix, '10.')"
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
	"strings"
	"text/tabwriter"
	"time"

	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const sxpService = "com.cisco.ise.sxp"

// Binding is one IP-SGT binding.
type Binding struct {
	IPPrefix     string `json:"ipPrefix"`
	Tag          int    `json:"tag"`
	Source       string `json:"source"`
	PeerSequence string `json:"peerSequence"`
	VPN          string `json:"vpn"`
	Type         string `json:"type"`
	Timestamp    string `json:"timestamp"`
}

func main() {
	tag := flag.Int("tag", -1, "only bindings for this SGT value")
	filter := flag.String("filter", "", "JMESPath expression ISE evaluates against each binding")
	flag.Parse()
	if *tag >= 0 {
		if *filter != "" {
			log.Fatal("use -tag or -filter, not both")
		}
		// tag is a number, so it needs a JMESPath literal (backticks);
		// "tag == '10'" compares against a string and matches nothing.
		*filter = fmt.Sprintf("tag == `%d`", *tag)
	}
	if *filter != "" {
		if err := pxgrid.ValidateFilter(*filter); err != nil {
			log.Fatal(err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	c, err := connect(ctx)
	if err != nil {
		log.Fatal(err)
	}
	svc, err := c.LookupFirst(ctx, sxpService)
	if err != nil {
		log.Fatal(err)
	}

	var resp struct {
		Bindings []Binding `json:"bindings"`
	}
	if err := c.Query(ctx, svc, "getBindings", pxgrid.QueryRequest{Filter: *filter}, &resp); err != nil {
		log.Fatal(err)
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PREFIX\tSGT\tSOURCE\tVPN\tTYPE\tUPDATED")
	for _, b := range resp.Bindings {
		fmt.Fprintf(w, "%s\t%d\t%s\t%s\t%s\t%s\n", b.IPPrefix, b.Tag, b.Source, b.VPN, b.Type, b.Timestamp)
	}
	_ = w.Flush()
	fmt.Fprintf(os.Stderr, "%d binding(s)\n", len(resp.Bindings))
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
