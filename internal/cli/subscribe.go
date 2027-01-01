package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/cisco-pxgrid/pxgrid"
	"github.com/cisco-pxgrid/pxgrid/pubsub"
	"github.com/cisco-pxgrid/pxgrid/stomp"
)

const sessionService = "com.cisco.ise.session"

type subscribeOpts struct {
	service, topic string
	filter         string
	noValidate     bool
	all            bool
	connectOnly    bool
	dedup          bool
	dedupWindow    time.Duration
	pingInterval   time.Duration
}

func (a *app) subscribeCmd() *cobra.Command {
	var o subscribeOpts
	cmd := &cobra.Command{
		Use:   "subscribe",
		Short: "Subscribe to a service topic and print events",
		Long: `Subscribe to a pxGrid topic and print each event as JSON on stdout until
interrupted. --topic is the topic's short name as listed in the service's
properties (e.g. sessionTopic); see 'services lookup'.

--all subscribes on every pubsub broker node instead of one picked at random.
If a broker connection fails, subscribe reconnects (to another broker,
unless --all) and logs a warning: events published meanwhile are lost.
--dedup (sessionTopic only) prints each session event once, logging repeats
of the same MAC, timestamp and content (e.g. from several brokers) to stderr.`,
		Example: `  pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic \
    --filter "state == 'STARTED'"`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return a.runSubscribe(cmd.Context(), o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.service, "service", "", "service name, e.g. com.cisco.ise.session")
	f.StringVar(&o.topic, "topic", "", "topic short name, e.g. sessionTopic")
	addFilterFlags(cmd, &o.filter, &o.noValidate)
	f.BoolVar(&o.all, "all", false, "subscribe on all pubsub broker nodes")
	f.BoolVar(&o.connectOnly, "connect-only", false, "connect to the broker(s) but do not subscribe")
	f.BoolVar(&o.dedup, "dedup", false, "de-duplicate sessionTopic events")
	f.DurationVar(&o.dedupWindow, "dedup-window", time.Hour, "how long --dedup remembers an event")
	f.DurationVar(&o.pingInterval, "ping-interval", pubsub.DefaultPingInterval, "websocket keepalive interval")
	_ = cmd.MarkFlagRequired("service")
	_ = cmd.MarkFlagRequired("topic")
	cmd.MarkFlagsMutuallyExclusive("connect-only", "dedup")
	return cmd
}

func (a *app) runSubscribe(ctx context.Context, o subscribeOpts) error {
	if o.filter != "" && !o.noValidate {
		if err := pxgrid.ValidateFilter(o.filter); err != nil {
			return err
		}
	}
	c, err := a.client(ctx)
	if err != nil {
		return err
	}
	topic, err := c.LookupTopic(ctx, o.service, o.topic)
	if err != nil {
		return err
	}
	if o.dedup && (topic.Service != sessionService || topic.Name != "sessionTopic") {
		return errors.New("--dedup only applies to com.cisco.ise.session sessionTopic")
	}
	var brokers []pxgrid.Broker
	if o.all || o.connectOnly {
		if brokers, err = c.Brokers(ctx, topic.PubSubService); err != nil {
			return err
		}
	}
	if o.connectOnly {
		if !o.all {
			brokers = brokers[rand.IntN(len(brokers)):][:1] //nolint:gosec // load spreading, not security
		}
		return a.runAll(ctx, len(brokers), func(i int) error { return a.connectBroker(ctx, c, brokers[i], o.pingInterval) })
	}

	handle := func(_ pxgrid.Broker, f *stomp.Frame) {
		if err := a.printJSON(f.Body); err != nil {
			a.log.Warn("printing event", "err", err)
		}
	}
	if o.dedup {
		d := newDeduper(o.dedupWindow)
		handle = func(b pxgrid.Broker, f *stomp.Frame) { a.dedupSessions(d, b, f.Body) }
	}

	// The brokers each subscription may use: one subscription on any of them
	// (nil), failing over between them, or with --all one pinned to each.
	pins := [][]pxgrid.Broker{nil}
	if o.all {
		pins = slices.Collect(slices.Chunk(brokers, 1))
	}
	return a.runAll(ctx, len(pins), func(i int) error { return a.subscribe(ctx, c, topic, pins[i], o, handle) })
}

// runAll runs fn(0) … fn(n-1) concurrently and joins their errors. Errors
// caused by the interrupt itself are not failures, but one that failed
// earlier still makes the run fail.
func (a *app) runAll(ctx context.Context, n int, fn func(i int) error) error {
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Go(func() {
			errs[i] = fn(i)
			if errs[i] != nil && n > 1 {
				a.log.Error("subscription ended", "err", errs[i])
			}
		})
	}
	wg.Wait()
	for i, err := range errs {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			errs[i] = nil
		}
	}
	return errors.Join(errs...)
}

// subscribe subscribes via brokers (nil for any) and handles events until
// ctx is done. The subscription reconnects by itself when a broker fails.
func (a *app) subscribe(ctx context.Context, c *pxgrid.Client, topic pxgrid.Topic, brokers []pxgrid.Broker,
	o subscribeOpts, handle func(pxgrid.Broker, *stomp.Frame)) error {
	var hdr map[string]string
	if o.filter != "" {
		hdr = map[string]string{"filter": o.filter}
	}
	sub, err := c.Subscribe(ctx, topic, pxgrid.SubscribeOptions{
		Headers: hdr,
		Brokers: brokers,
		PubSub:  pubsub.Options{PingInterval: o.pingInterval},
		OnReconnect: func(b pxgrid.Broker) {
			a.log.Warn("reconnected; events published while disconnected were lost", "broker", b.NodeName)
		},
	})
	if err != nil {
		return err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = sub.Close(dctx)
	}()
	a.log.Info("subscribed", "broker", sub.Broker().NodeName, "destination", topic.Destination)

	for {
		f, err := sub.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		b := sub.Broker()
		a.log.Debug("message received", "broker", b.NodeName, "bytes", len(f.Body))
		handle(b, f)
	}
}

// connectBroker connects to b without subscribing and stays connected until
// ctx is done or the connection fails.
func (a *app) connectBroker(ctx context.Context, c *pxgrid.Client, b pxgrid.Broker, ping time.Duration) error {
	conn, err := c.DialBroker(ctx, b, pubsub.Options{PingInterval: ping})
	if err != nil {
		return fmt.Errorf("broker %s: %w", b.NodeName, err)
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Disconnect(dctx)
	}()
	a.log.Info("connected", "broker", b.NodeName, "url", conn.URL())
	// Not subscribed, so Read only returns when the connection ends.
	_, err = conn.Read(ctx)
	if ctx.Err() != nil {
		return nil
	}
	return fmt.Errorf("broker %s: %w", b.NodeName, err)
}

// deduper remembers session event keys for a time window.
type deduper struct {
	mu        sync.Mutex
	window    time.Duration
	seen      map[string]*seenEvent
	lastSweep time.Time
	now       func() time.Time
}

type seenEvent struct {
	count int
	first time.Time
}

func newDeduper(window time.Duration) *deduper {
	return &deduper{window: window, seen: map[string]*seenEvent{}, now: time.Now}
}

// observe records key and returns how many times it has now been seen.
func (d *deduper) observe(key string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if now.Sub(d.lastSweep) > d.window/10 {
		for k, e := range d.seen {
			if now.Sub(e.first) > d.window {
				delete(d.seen, k)
			}
		}
		d.lastSweep = now
	}
	e, ok := d.seen[key]
	if !ok {
		e = &seenEvent{first: now}
		d.seen[key] = e
	}
	e.count++
	return e.count
}

// dedupSessions prints each session of a sessionTopic message unless an
// identical event (same MAC, timestamp and content) was already printed.
func (a *app) dedupSessions(d *deduper, b pxgrid.Broker, body []byte) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var msg struct {
		Sessions []map[string]any `json:"sessions"`
	}
	if err := dec.Decode(&msg); err != nil {
		a.log.Warn("not a sessionTopic message", "broker", b.NodeName, "err", err)
		return
	}
	for _, s := range msg.Sessions {
		// encoding/json sorts map keys, so this is canonical.
		canon, err := json.Marshal(s)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(canon)
		mac, _ := s["callingStationId"].(string)
		ts, _ := s["timestamp"].(string)
		key := mac + "|" + ts + "|" + hex.EncodeToString(sum[:])
		if n := d.observe(key); n > 1 {
			a.log.Info("duplicate session event", "mac", mac, "timestamp", ts, "count", n, "broker", b.NodeName)
			continue
		}
		if err := a.printValue(s); err != nil {
			a.log.Warn("printing event", "err", err)
		}
	}
}
