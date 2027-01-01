package pxgrid

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/cisco-pxgrid/pxgrid/pubsub"
	"github.com/cisco-pxgrid/pxgrid/stomp"
)

// Defaults applied by Subscribe when the corresponding SubscribeOptions
// field is zero.
const (
	DefaultMinBackoff = time.Second
	DefaultMaxBackoff = time.Minute
)

// SubscribeOptions configures Client.Subscribe.
type SubscribeOptions struct {
	// Headers are extra SUBSCRIBE headers, such as "filter".
	Headers map[string]string
	// Brokers limits the brokers used, for example to one broker for a
	// subscription per broker. Empty means every broker of the topic's
	// pubsub service, looked up again before each reconnect.
	Brokers []Broker
	// PubSub configures each broker connection.
	PubSub pubsub.Options
	// MinBackoff and MaxBackoff bound the wait between reconnect rounds.
	// The first round after a failure starts at once; the waits after that
	// double from MinBackoff up to MaxBackoff, with jitter.
	MinBackoff, MaxBackoff time.Duration
	// OnReconnect, if set, is called from Read after each reconnect.
	// Events published while disconnected are lost (pxGrid has no replay);
	// use it to re-sync, for example with a REST query.
	OnReconnect func(Broker)
}

// Subscription is a topic subscription that reconnects when its broker
// connection fails. It tries the brokers in turn, starting with the one
// after the broker that failed, fetches fresh access secrets, and
// subscribes again with the same headers. Reconnecting happens inside Read.
//
// A broker ERROR frame (*pubsub.BrokerError) is not retried: it usually
// means a rejected filter or credentials, which a retry would not fix.
//
// Call Read from one goroutine; Close may be called from any.
type Subscription struct {
	c     *Client
	topic Topic
	opts  SubscribeOptions

	// known and next are only used by Subscribe and then Read's goroutine.
	known []Broker // last broker lookup, used if a later lookup fails
	next  int      // index of the broker to try first; -1 picks at random

	mu      sync.Mutex
	conn    *pubsub.Conn // nil while disconnected
	broker  Broker
	closed  bool
	fatal   error         // a broker ERROR; returned by every later Read
	closing chan struct{} // closed by Close, to stop a backoff wait
}

// Subscribe connects to one of the topic's brokers and subscribes. If no
// broker can be reached it returns an error rather than retrying, so that
// misconfiguration (TLS, credentials, a bad topic) shows up at once.
func (c *Client) Subscribe(ctx context.Context, topic Topic, opts SubscribeOptions) (*Subscription, error) {
	if opts.MinBackoff <= 0 {
		opts.MinBackoff = DefaultMinBackoff
	}
	if opts.MaxBackoff <= 0 {
		opts.MaxBackoff = DefaultMaxBackoff
	}
	opts.MaxBackoff = max(opts.MaxBackoff, opts.MinBackoff)
	s := &Subscription{c: c, topic: topic, opts: opts, next: -1, closing: make(chan struct{})}
	if err := s.connect(ctx); err != nil {
		return nil, err
	}
	return s, nil
}

// Broker returns the broker the subscription is connected to, or the zero
// Broker while it is disconnected.
func (s *Subscription) Broker() Broker {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn == nil {
		return Broker{}
	}
	return s.broker
}

// Read returns the next MESSAGE frame, reconnecting first if the broker
// connection has failed. It returns a *pubsub.BrokerError if a broker sent
// ERROR (then and on every later call), pubsub.ErrClosed after Close, or
// ctx's error. ctx ending does not close the subscription; a later Read
// carries on.
func (s *Subscription) Read(ctx context.Context) (*stomp.Frame, error) {
	f, err := s.read(ctx)
	if isBrokerError(err) {
		s.mu.Lock()
		s.fatal = err
		s.mu.Unlock()
	}
	return f, err
}

func (s *Subscription) read(ctx context.Context) (*stomp.Frame, error) {
	for {
		s.mu.Lock()
		conn, broker, closed, fatal := s.conn, s.broker, s.closed, s.fatal
		s.mu.Unlock()
		switch {
		case fatal != nil:
			return nil, fatal
		case closed:
			return nil, pubsub.ErrClosed
		}
		if conn == nil {
			if err := s.reconnect(ctx); err != nil {
				return nil, err
			}
			continue
		}

		f, err := conn.Read(ctx)
		if err == nil {
			return f, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		s.mu.Lock()
		closed = s.closed
		if s.conn == conn {
			s.conn = nil
		}
		s.mu.Unlock()
		_ = conn.Close()
		switch {
		case closed:
			return nil, pubsub.ErrClosed
		case isBrokerError(err):
			return nil, fmt.Errorf("broker %s: %w", broker.NodeName, err)
		}
		s.c.log.DebugContext(ctx, "pubsub connection lost; reconnecting", "broker", broker.NodeName, "err", err)
	}
}

// Close sends DISCONNECT on the current connection, waits for the broker's
// receipt until ctx is done, and makes a Read that is reconnecting return
// pubsub.ErrClosed. It is idempotent.
func (s *Subscription) Close(ctx context.Context) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.closing)
	conn := s.conn
	s.conn = nil
	s.mu.Unlock()
	if conn == nil {
		return nil
	}
	return conn.Disconnect(ctx)
}

// reconnect runs connect rounds until one succeeds, with backoff between
// them. It gives up on ctx, Close or a broker ERROR frame.
func (s *Subscription) reconnect(ctx context.Context) error {
	for round := 0; ; round++ {
		if round > 0 {
			select {
			case <-time.After(backoff(s.opts.MinBackoff, s.opts.MaxBackoff, round)):
			case <-ctx.Done():
				return ctx.Err()
			case <-s.closing:
				return pubsub.ErrClosed
			}
		}
		err := s.connect(ctx)
		if err == nil {
			if s.opts.OnReconnect != nil {
				s.opts.OnReconnect(s.Broker())
			}
			return nil
		}
		if ctx.Err() != nil || errors.Is(err, pubsub.ErrClosed) || isBrokerError(err) {
			return err
		}
		s.c.log.DebugContext(ctx, "pubsub reconnect failed", "round", round+1, "err", err)
	}
}

// connect tries each broker once and keeps the first subscription that
// works.
func (s *Subscription) connect(ctx context.Context) error {
	brokers := s.opts.Brokers
	if len(brokers) == 0 {
		bs, err := s.c.Brokers(ctx, s.topic.PubSubService)
		switch {
		case err == nil:
			s.known = bs
		case len(s.known) == 0:
			return err
		default:
			s.c.log.DebugContext(ctx, "broker lookup failed; using the last known brokers", "err", err)
		}
		brokers = s.known
	}
	if s.next < 0 {
		s.next = rand.IntN(len(brokers)) //nolint:gosec // load spreading, not security
	}

	var errs []error
	for i := range len(brokers) {
		b := brokers[(s.next+i)%len(brokers)]
		conn, err := s.dial(ctx, b)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			err = fmt.Errorf("broker %s: %w", b.NodeName, err)
			if isBrokerError(err) {
				return err
			}
			errs = append(errs, err)
			continue
		}
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = conn.Close()
			return pubsub.ErrClosed
		}
		s.conn, s.broker = conn, b
		s.mu.Unlock()
		// If this broker fails, start the next round with the one after it.
		s.next = (s.next + i + 1) % len(brokers)
		return nil
	}
	return errors.Join(errs...)
}

// dial connects to b and subscribes.
func (s *Subscription) dial(ctx context.Context, b Broker) (*pubsub.Conn, error) {
	conn, err := s.c.DialBroker(ctx, b, s.opts.PubSub)
	if err != nil {
		// The cached access secret may be stale (e.g. ISE restarted).
		s.c.forgetSecret(b.NodeName)
		return nil, err
	}
	if _, err := conn.Subscribe(ctx, s.topic.Destination, s.opts.Headers); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

func isBrokerError(err error) bool {
	_, ok := errors.AsType[*pubsub.BrokerError](err)
	return ok
}

// backoff returns the wait before reconnect round n (n >= 1): lo doubled
// n-1 times, capped at hi, less up to half as jitter.
func backoff(lo, hi time.Duration, n int) time.Duration {
	d := lo
	for i := 1; i < n && d < hi; i++ {
		d *= 2
	}
	d = min(d, hi)
	return d/2 + rand.N(d/2+1) //nolint:gosec // jitter, not security
}
