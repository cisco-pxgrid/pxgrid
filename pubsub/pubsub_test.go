package pubsub_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/einarnn/pxgrid-util-go/internal/fakeise"
	"github.com/einarnn/pxgrid-util-go/pubsub"
	"github.com/einarnn/pxgrid-util-go/pxgrid"
)

const sessionTopic = "/topic/com.cisco.ise.session"

// dial goes through pxgrid discovery so the tests also cover DialBroker.
func dial(t *testing.T, ise *fakeise.Server, opts pubsub.Options) *pubsub.Conn {
	t.Helper()
	c, err := pxgrid.NewClient(pxgrid.Config{
		Hosts: []string{ise.Host()}, Port: ise.Port(),
		NodeName: fakeise.NodeName, Password: fakeise.NodePassword,
		TLSConfig: ise.TLSConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	topic, err := c.LookupTopic(t.Context(), "com.cisco.ise.session", "sessionTopic")
	if err != nil {
		t.Fatal(err)
	}
	brokers, err := c.Brokers(t.Context(), topic.PubSubService)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := c.DialBroker(t.Context(), brokers[0], opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func readCtx(t *testing.T) context.Context {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestSubscribeReceive(t *testing.T) {
	ise := fakeise.New(t)
	conn := dial(t, ise, pubsub.Options{})
	id, err := conn.Subscribe(t.Context(), sessionTopic, map[string]string{"filter": "callingStationId == '00:11'"})
	if err != nil || id != "0" {
		t.Fatalf("Subscribe = %q, %v", id, err)
	}
	hdrs := ise.SubscriptionHeaders(t, sessionTopic, 1)[0]
	var filter string
	for _, h := range hdrs {
		if h.Key == "filter" {
			filter = h.Value
		}
	}
	if filter != "callingStationId == '00:11'" {
		t.Errorf("filter header = %q (headers %v)", filter, hdrs)
	}

	// Well over the 32 KiB websocket library default.
	big := bytes.Repeat([]byte("x"), 200<<10)
	ise.Publish(sessionTopic, big)
	f, err := conn.Read(readCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(f.Body, big) {
		t.Errorf("body len %d, want %d", len(f.Body), len(big))
	}
	if d, _ := f.Get("destination"); d != sessionTopic {
		t.Errorf("destination = %q", d)
	}
}

func TestSendLoopback(t *testing.T) {
	ise := fakeise.New(t)
	conn := dial(t, ise, pubsub.Options{PingInterval: 10 * time.Millisecond})
	if _, err := conn.Subscribe(t.Context(), "/topic/custom", nil); err != nil {
		t.Fatal(err)
	}
	ise.SubscriptionHeaders(t, "/topic/custom", 1)
	if err := conn.Send(t.Context(), "/topic/custom", []byte(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	f, err := conn.Read(readCtx(t))
	if err != nil || string(f.Body) != `{"n":1}` {
		t.Fatalf("Read = %v, %v", f, err)
	}
	sent := ise.Sent()
	if cl, _ := sent[0].Get("content-length"); cl != "7" {
		t.Errorf("content-length = %q", cl)
	}
	// Let a few pings go by; the connection must stay healthy.
	time.Sleep(50 * time.Millisecond)
	if err := conn.Err(); err != nil {
		t.Errorf("connection died during pings: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := conn.Disconnect(ctx); err != nil {
		t.Errorf("Disconnect: %v", err)
	}
	if _, err := conn.Read(t.Context()); !errors.Is(err, pubsub.ErrClosed) {
		t.Errorf("Read after Disconnect: %v", err)
	}
	if err := conn.Send(t.Context(), "/topic/custom", nil); err == nil {
		t.Error("Send after Disconnect succeeded")
	}
}

func TestBrokerError(t *testing.T) {
	ise := fakeise.New(t)
	ise.ErrorOnSubscribe("not authorized for topic")
	conn := dial(t, ise, pubsub.Options{})
	if _, err := conn.Subscribe(t.Context(), sessionTopic, nil); err != nil {
		t.Fatal(err)
	}
	_, err := conn.Read(readCtx(t))
	var berr *pubsub.BrokerError
	if !errors.As(err, &berr) || berr.Message != "not authorized for topic" {
		t.Fatalf("err = %v, want BrokerError", err)
	}
	if !strings.Contains(berr.Error(), "not authorized") {
		t.Errorf("Error() = %q", berr.Error())
	}
}

func TestBrokerDropEndsRead(t *testing.T) {
	ise := fakeise.New(t)
	conn := dial(t, ise, pubsub.Options{})
	if _, err := conn.Subscribe(t.Context(), sessionTopic, nil); err != nil {
		t.Fatal(err)
	}
	ise.SubscriptionHeaders(t, sessionTopic, 1)
	ise.DropConnections()
	if _, err := conn.Read(readCtx(t)); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Read after drop: err = %v, want connection error", err)
	}
	if conn.Err() == nil {
		t.Error("Err() nil after drop")
	}
}

func TestReadContextCancel(t *testing.T) {
	ise := fakeise.New(t)
	conn := dial(t, ise, pubsub.Options{})
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := conn.Read(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
	if err := conn.Close(); err != nil {
		t.Error("second Close:", err)
	}
}

func TestDialBadCredentials(t *testing.T) {
	ise := fakeise.New(t)
	_, err := pubsub.Dial(t.Context(), "wss://"+ise.Listener.Addr().String()+"/pxgrid/ise/pubsub",
		fakeise.NodeName, "wrong", pubsub.Options{TLSConfig: ise.TLSConfig()})
	if err == nil {
		t.Fatal("dial with bad secret succeeded")
	}
}
