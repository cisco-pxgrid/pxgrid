package pxgrid_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cisco-pxgrid/pxgrid"
	"github.com/cisco-pxgrid/pxgrid/internal/fakeise"
	"github.com/cisco-pxgrid/pxgrid/pubsub"
	"github.com/cisco-pxgrid/pxgrid/stomp"
)

const (
	sessionDest = "/topic/com.cisco.ise.session"
	secondNode  = "~ise-pubsub-ise-2"
)

// subscribe subscribes to sessionTopic with a 1ms MinBackoff unless opts
// sets one, and closes the subscription when the test ends.
func subscribe(t *testing.T, c *pxgrid.Client, opts pxgrid.SubscribeOptions) *pxgrid.Subscription {
	t.Helper()
	topic, err := c.LookupTopic(t.Context(), "com.cisco.ise.session", "sessionTopic")
	if err != nil {
		t.Fatal(err)
	}
	if opts.MinBackoff == 0 {
		opts.MinBackoff = time.Millisecond
	}
	sub, err := c.Subscribe(t.Context(), topic, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = sub.Close(ctx)
	})
	return sub
}

// readCtx bounds a Read so a broken test fails instead of hanging.
func readCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

type readResult struct {
	f   *stomp.Frame
	err error
}

// startReader calls sub.Read in a loop until it fails, sending each result.
func startReader(t *testing.T, sub *pxgrid.Subscription) <-chan readResult {
	t.Helper()
	ch := make(chan readResult, 100)
	go func() {
		for {
			f, err := sub.Read(t.Context())
			ch <- readResult{f, err}
			if err != nil {
				return
			}
		}
	}()
	return ch
}

// publishUntilReceived publishes until a message arrives, for use after a
// reconnect, when it is not known exactly when the new SUBSCRIBE lands.
func publishUntilReceived(t *testing.T, ise *fakeise.Server, results <-chan readResult) *stomp.Frame {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(5 * time.Second)
	for {
		ise.Publish(sessionDest, []byte(`{"sessions":[]}`))
		select {
		case r := <-results:
			if r.err != nil {
				t.Fatalf("Read: %v", r.err)
			}
			return r.f
		case <-tick.C:
		case <-deadline:
			t.Fatal("no message received")
		}
	}
}

func hasHeader(hdrs []stomp.Header, key, value string) bool {
	return slices.Contains(hdrs, stomp.Header{Key: key, Value: value})
}

func TestSubscriptionReceives(t *testing.T) {
	ise := fakeise.New(t)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{
		Headers: map[string]string{"filter": "state == 'STARTED'"},
	})
	if hdrs := ise.SubscriptionHeaders(t, sessionDest, 1)[0]; !hasHeader(hdrs, "filter", "state == 'STARTED'") {
		t.Errorf("filter header missing: %v", hdrs)
	}
	if b := sub.Broker(); b.NodeName != fakeise.PubSubNode {
		t.Errorf("Broker() = %+v", b)
	}
	ise.Publish(sessionDest, []byte("hello"))
	f, err := sub.Read(readCtx(t))
	if err != nil || string(f.Body) != "hello" {
		t.Fatalf("Read = %v, %v", f, err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if err := sub.Close(ctx); err != nil {
		t.Errorf("Close: %v", err)
	}
	if err := sub.Close(ctx); err != nil {
		t.Errorf("second Close: %v", err)
	}
	if _, err := sub.Read(t.Context()); !errors.Is(err, pubsub.ErrClosed) {
		t.Errorf("Read after Close: %v", err)
	}
}

func TestSubscriptionReconnectsAfterDrop(t *testing.T) {
	ise := fakeise.New(t)
	reconnects := make(chan pxgrid.Broker, 10)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{
		Headers:     map[string]string{"filter": "f"},
		OnReconnect: func(b pxgrid.Broker) { reconnects <- b },
	})
	results := startReader(t, sub)
	ise.SubscriptionHeaders(t, sessionDest, 1)

	ise.DropConnections()
	publishUntilReceived(t, ise, results)
	select {
	case b := <-reconnects:
		if b.NodeName != fakeise.PubSubNode {
			t.Errorf("OnReconnect broker = %+v", b)
		}
	default:
		t.Error("OnReconnect not called")
	}
	if n := ise.Connects(fakeise.PubSubNode); n != 2 {
		t.Errorf("broker connections = %d, want 2", n)
	}
	if hdrs := ise.SubscriptionHeaders(t, sessionDest, 1)[0]; !hasHeader(hdrs, "filter", "f") {
		t.Errorf("filter header not resent: %v", hdrs)
	}
}

func TestSubscriptionFailsOver(t *testing.T) {
	ise := fakeise.New(t)
	ise.AddBroker(secondNode)
	reconnects := make(chan pxgrid.Broker, 10)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{
		OnReconnect: func(b pxgrid.Broker) { reconnects <- b },
	})
	results := startReader(t, sub)
	first := sub.Broker().NodeName

	ise.SetBrokerDown(first, true)
	publishUntilReceived(t, ise, results)
	if b := <-reconnects; b.NodeName == first {
		t.Errorf("reconnected to the broker that is down (%s)", first)
	}
	if b := sub.Broker(); b.NodeName == first || b.NodeName == "" {
		t.Errorf("Broker() = %+v after failover from %s", b, first)
	}
}

func TestSubscriptionSkipsDownBrokers(t *testing.T) {
	ise := fakeise.New(t)
	ise.AddBroker(secondNode)
	ise.AddBroker("~ise-pubsub-ise-3")
	c := newClient(t, ise)
	brokers, err := c.Brokers(t.Context(), "com.cisco.ise.pubsub")
	if err != nil {
		t.Fatal(err)
	}
	sub := subscribe(t, c, pxgrid.SubscribeOptions{})
	results := startReader(t, sub)

	// Take down the current broker and the one a reconnect tries first, so
	// the reconnect has to get past a refused broker to reach the third.
	i := slices.IndexFunc(brokers, func(b pxgrid.Broker) bool { return b == sub.Broker() })
	next, third := brokers[(i+1)%3].NodeName, brokers[(i+2)%3].NodeName
	ise.SetBrokerDown(next, true)
	ise.SetBrokerDown(brokers[i].NodeName, true)
	publishUntilReceived(t, ise, results)
	if b := sub.Broker(); b.NodeName != third {
		t.Errorf("Broker() = %s, want %s", b.NodeName, third)
	}
}

func TestSubscriptionRefetchesSecret(t *testing.T) {
	ise := fakeise.New(t)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{})
	results := startReader(t, sub)
	ise.SubscriptionHeaders(t, sessionDest, 1)

	// An ISE restart invalidates access secrets; the cached one now gets 401.
	ise.RotateSecrets()
	ise.DropConnections()
	publishUntilReceived(t, ise, results)
}

func TestSubscriptionBrokerErrorIsFinal(t *testing.T) {
	ise := fakeise.New(t)
	ise.ErrorOnSubscribe("not authorized for topic")
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{})
	for i := range 2 {
		_, err := sub.Read(readCtx(t))
		berr, ok := errors.AsType[*pubsub.BrokerError](err)
		if !ok || berr.Message != "not authorized for topic" {
			t.Fatalf("Read %d: err = %v, want BrokerError", i, err)
		}
	}
	if n := ise.Connects(fakeise.PubSubNode); n != 1 {
		t.Errorf("broker connections = %d, want 1 (no reconnect after ERROR)", n)
	}
}

func TestSubscribeNoBroker(t *testing.T) {
	ise := fakeise.New(t)
	ise.SetBrokerDown(fakeise.PubSubNode, true)
	c := newClient(t, ise)
	topic, err := c.LookupTopic(t.Context(), "com.cisco.ise.session", "sessionTopic")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Subscribe(t.Context(), topic, pxgrid.SubscribeOptions{})
	if err == nil || !strings.Contains(err.Error(), fakeise.PubSubNode) {
		t.Errorf("err = %v, want failure naming %s", err, fakeise.PubSubNode)
	}
}

func TestSubscriptionCloseStopsReconnect(t *testing.T) {
	ise := fakeise.New(t)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{MinBackoff: 20 * time.Millisecond})
	results := startReader(t, sub)
	ise.SubscriptionHeaders(t, sessionDest, 1)

	ise.SetBrokerDown(fakeise.PubSubNode, true)
	time.Sleep(100 * time.Millisecond) // let Read go through a few reconnect rounds
	if err := sub.Close(t.Context()); err != nil {
		t.Errorf("Close: %v", err)
	}
	select {
	case r := <-results:
		if !errors.Is(r.err, pubsub.ErrClosed) {
			t.Errorf("Read = %v, want ErrClosed", r.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Read still reconnecting after Close")
	}
}

func TestSubscriptionReadTimeoutKeepsConnection(t *testing.T) {
	ise := fakeise.New(t)
	sub := subscribe(t, newClient(t, ise), pxgrid.SubscribeOptions{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := sub.Read(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Read = %v, want DeadlineExceeded", err)
	}
	ise.SubscriptionHeaders(t, sessionDest, 1)
	ise.Publish(sessionDest, []byte("after timeout"))
	if f, err := sub.Read(readCtx(t)); err != nil || string(f.Body) != "after timeout" {
		t.Fatalf("Read = %v, %v", f, err)
	}
	if n := ise.Connects(fakeise.PubSubNode); n != 1 {
		t.Errorf("broker connections = %d, want 1", n)
	}
}

func TestSubscriptionPinnedBroker(t *testing.T) {
	ise := fakeise.New(t)
	ise.AddBroker(secondNode)
	c := newClient(t, ise)
	brokers, err := c.Brokers(t.Context(), "com.cisco.ise.pubsub")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(brokers, func(b pxgrid.Broker) bool { return b.NodeName == secondNode })
	sub := subscribe(t, c, pxgrid.SubscribeOptions{Brokers: brokers[i : i+1]})
	results := startReader(t, sub)
	ise.SubscriptionHeaders(t, sessionDest, 1)

	ise.DropConnections()
	publishUntilReceived(t, ise, results)
	if n1, n2 := ise.Connects(fakeise.PubSubNode), ise.Connects(secondNode); n1 != 0 || n2 != 2 {
		t.Errorf("connections: %s=%d %s=%d, want 0 and 2", fakeise.PubSubNode, n1, secondNode, n2)
	}
}
