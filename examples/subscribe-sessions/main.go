// Command subscribe-sessions prints ISE session events as they happen,
// until interrupted.
//
//	go run ./examples/subscribe-sessions
//	go run ./examples/subscribe-sessions -filter "state == 'STARTED'"
//
// Connection settings come from PXGRID_HOSTS (comma separated),
// PXGRID_NODE, PXGRID_PASSWORD and, if ISE's certificate is not signed by
// a system-trusted CA, PXGRID_SERVER_CERT (a PEM CA bundle).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"slices"
	"strings"
	"time"

	"github.com/einarnn/pxgrid-util-go/pubsub"
	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

// Session holds the session fields this example prints; ISE sends many more.
type Session struct {
	Timestamp   string   `json:"timestamp"`
	State       string   `json:"state"`
	UserName    string   `json:"userName"`
	MACAddress  string   `json:"macAddress"`
	IPAddresses []string `json:"ipAddresses"`
}

func main() {
	filter := flag.String("filter", "", "JMESPath expression ISE evaluates against each session, e.g. \"state == 'STARTED'\"")
	flag.Parse()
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

	// A topic is named by a property of its service; LookupTopic resolves it
	// to a STOMP destination and the pubsub service that carries it.
	topic, err := c.LookupTopic(ctx, "com.cisco.ise.session", "sessionTopic")
	if err != nil {
		log.Fatal(err)
	}
	conn, err := dialAny(ctx, c, topic.PubSubService)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		// ctx is already cancelled on Ctrl-C, so give DISCONNECT its own
		// short deadline.
		dctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Disconnect(dctx)
	}()

	var hdr map[string]string
	if *filter != "" {
		hdr = map[string]string{"filter": *filter}
	}
	if _, err := conn.Subscribe(ctx, topic.Destination, hdr); err != nil {
		log.Print(err)
		return
	}
	log.Printf("subscribed to %s on %s", topic.Destination, conn.URL())

	for {
		f, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				log.Print(err) // the broker went away; real code would reconnect
			}
			return
		}
		// Each message carries one or more sessions.
		var msg struct {
			Sessions []Session `json:"sessions"`
		}
		if err := json.Unmarshal(f.Body, &msg); err != nil {
			log.Printf("bad message: %v", err)
			continue
		}
		for _, s := range msg.Sessions {
			fmt.Printf("%s %-12s %s %s %s\n", s.Timestamp, s.State, s.MACAddress,
				strings.Join(nonEmpty(s.IPAddresses), ","), s.UserName)
		}
	}
}

// dialAny connects to the first broker of pubsubService that answers.
func dialAny(ctx context.Context, c *pxgrid.Client, pubsubService string) (*pubsub.Conn, error) {
	brokers, err := c.Brokers(ctx, pubsubService)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, b := range brokers {
		conn, err := c.DialBroker(ctx, b, pubsub.Options{})
		if err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		errs = append(errs, fmt.Errorf("%s: %w", b.NodeName, err))
	}
	return nil, errors.Join(errs...)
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
