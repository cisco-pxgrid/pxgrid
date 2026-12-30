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
	"sync"
	"time"

	"github.com/spf13/cobra"

	"github.com/einarnn/pxgrid-util-go/pubsub"
	"github.com/einarnn/pxgrid-util-go/pxgrid"
	"github.com/einarnn/pxgrid-util-go/stomp"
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
--dedup (sessionTopic only) prints each session event once, logging repeats
of the same MAC, timestamp and content (e.g. from several brokers) to stderr.`,
		Example: `  pxgridctl subscribe --service com.cisco.ise.session --topic sessionTopic \
    --filter "sessions[?state == 'STARTED']"`,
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
	brokers, err := c.Brokers(ctx, topic.PubSubService)
	if err != nil {
		return err
	}
	if !o.all {
		brokers = brokers[rand.IntN(len(brokers)):][:1] //nolint:gosec // load spreading, not security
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

	var wg sync.WaitGroup
	errs := make([]error, len(brokers))
	for i, b := range brokers {
		wg.Go(func() {
			if err := a.subscribeBroker(ctx, c, b, topic, o, handle); err != nil {
				errs[i] = fmt.Errorf("broker %s: %w", b.NodeName, err)
				if len(brokers) > 1 {
					a.log.Error("subscription ended", "broker", b.NodeName, "err", err)
				}
			}
		})
	}
	wg.Wait()
	// Errors caused by the interrupt itself are not failures, but a broker
	// that failed earlier still makes the run fail.
	for i, err := range errs {
		if ctx.Err() != nil && errors.Is(err, context.Canceled) {
			errs[i] = nil
		}
	}
	return errors.Join(errs...)
}

func (a *app) subscribeBroker(ctx context.Context, c *pxgrid.Client, b pxgrid.Broker, topic pxgrid.Topic,
	o subscribeOpts, handle func(pxgrid.Broker, *stomp.Frame)) error {
	conn, err := c.DialBroker(ctx, b, pubsub.Options{PingInterval: o.pingInterval})
	if err != nil {
		return err
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = conn.Disconnect(dctx)
	}()

	if o.connectOnly {
		a.log.Info("connected", "broker", b.NodeName, "url", conn.URL())
	} else {
		var hdr map[string]string
		if o.filter != "" {
			hdr = map[string]string{"filter": o.filter}
		}
		if _, err := conn.Subscribe(ctx, topic.Destination, hdr); err != nil {
			return err
		}
		a.log.Info("subscribed", "broker", b.NodeName, "destination", topic.Destination)
	}
	for {
		f, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		a.log.Debug("message received", "broker", b.NodeName, "bytes", len(f.Body))
		handle(b, f)
	}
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
