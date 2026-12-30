package cli

import (
	"context"
	"encoding/json"
	"math/rand/v2"
	"time"

	"github.com/spf13/cobra"

	"github.com/einarnn/pxgrid-util-go/pubsub"
	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

type publishOpts struct {
	service, topic string
	interval       time.Duration
	count          int
	pingInterval   time.Duration
}

func (a *app) publishCmd() *cobra.Command {
	var o publishOpts
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Register a custom service and publish test messages to its topic",
		Long: `Register a custom pxGrid service whose topic --topic maps to
/topic/SERVICE, then publish a numbered test message every --interval until
interrupted (or --count messages are sent). The registration is kept alive
while running and removed on exit. Each published message is printed.

The node needs permission to publish custom topics in ISE.`,
		Example: `  pxgridctl publish --service com.example.custom --topic customTopic --count 5`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runPublish(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.service, "service", "", "custom service name to register, e.g. com.example.custom")
	f.StringVar(&o.topic, "topic", "", "topic short name, e.g. customTopic")
	f.DurationVar(&o.interval, "interval", time.Second, "delay between messages")
	f.IntVar(&o.count, "count", 0, "stop after this many messages (0: run until interrupted)")
	f.DurationVar(&o.pingInterval, "ping-interval", pubsub.DefaultPingInterval, "websocket keepalive interval")
	_ = cmd.MarkFlagRequired("service")
	_ = cmd.MarkFlagRequired("topic")
	return cmd
}

func (a *app) runPublish(ctx context.Context, o publishOpts) error {
	c, err := a.client(ctx)
	if err != nil {
		return err
	}
	reg, err := c.ServiceRegister(ctx, o.service, map[string]string{
		"wsPubsubService": "com.cisco.ise.pubsub",
		o.topic:           "/topic/" + o.service,
	})
	if err != nil {
		return err
	}
	a.log.Info("service registered", "service", o.service, "id", reg.ID)
	cleanup := context.WithoutCancel(ctx)
	defer func() {
		uctx, cancel := context.WithTimeout(cleanup, a.timeout)
		defer cancel()
		if err := c.ServiceUnregister(uctx, reg.ID); err != nil {
			a.log.Warn("unregistering service", "id", reg.ID, "err", err)
		}
	}()

	// Keep the registration alive at half its expiry interval.
	regCtx, stopReg := context.WithCancel(ctx)
	defer stopReg()
	go a.reregisterLoop(regCtx, c, reg)

	topic, err := c.LookupTopic(ctx, o.service, o.topic)
	if err != nil {
		return err
	}
	brokers, err := c.Brokers(ctx, topic.PubSubService)
	if err != nil {
		return err
	}
	b := brokers[rand.IntN(len(brokers))] //nolint:gosec // load spreading, not security
	conn, err := c.DialBroker(ctx, b, pubsub.Options{PingInterval: o.pingInterval})
	if err != nil {
		return err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(cleanup, 2*time.Second)
		defer cancel()
		_ = conn.Disconnect(dctx) // waits for the receipt so the last SEND lands
	}()

	t := time.NewTicker(o.interval)
	defer t.Stop()
	for n := 1; o.count == 0 || n <= o.count; n++ {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		msg := map[string]any{"count": n, "data": "pxgridctl test message", "timestamp": time.Now().UTC().Format(time.RFC3339Nano)}
		body, _ := json.Marshal(msg)
		if err := conn.Send(ctx, topic.Destination, body); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		a.log.Debug("published", "broker", b.NodeName, "destination", topic.Destination, "count", n)
		if err := a.printValue(msg); err != nil {
			return err
		}
	}
	return nil
}

func (a *app) reregisterLoop(ctx context.Context, c *pxgrid.Client, reg *pxgrid.ServiceRegistration) {
	every := reg.ReregisterInterval() / 2
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := c.ServiceReregister(ctx, reg.ID); err != nil && ctx.Err() == nil {
				a.log.Warn("reregistering service", "id", reg.ID, "err", err)
			}
		}
	}
}
