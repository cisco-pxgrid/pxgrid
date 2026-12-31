// Package pubsub is a STOMP-over-websocket client for the pxGrid 2.0 pubsub
// service. Package pxgrid handles discovery and credentials; this package
// handles the connection once you know the broker URL and access secret.
package pubsub

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/einarnn/pxgrid-util-go/stomp"
)

// Defaults applied by Dial when the corresponding Options field is zero.
const (
	DefaultPingInterval = 20 * time.Second
	DefaultReadLimit    = 64 << 20 // 64 MiB; pxGrid batches easily exceed the 32 KiB library default
)

// Options configures Dial.
type Options struct {
	TLSConfig *tls.Config
	// PingInterval is the websocket keepalive interval. Negative disables.
	PingInterval time.Duration
	// ReadLimit caps a single websocket message. Defaults to DefaultReadLimit.
	ReadLimit int64
	Logger    *slog.Logger
}

// BrokerError is returned when the broker sends a STOMP ERROR frame. The
// connection is closed afterwards.
type BrokerError struct {
	Message string // the "message" header
	Body    string
}

func (e *BrokerError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("pubsub: broker error: %s: %s", e.Message, e.Body)
	}
	return "pubsub: broker error: " + e.Message
}

// ErrClosed is returned by operations on a connection closed by Close or
// Disconnect.
var ErrClosed = errors.New("pubsub: connection closed")

// Conn is a STOMP session over a websocket. Read may be called from one
// goroutine while Send/Subscribe are called from others.
type Conn struct {
	ws  *websocket.Conn
	log *slog.Logger
	url string

	cancel    context.CancelFunc
	messages  chan *stomp.Frame
	connected chan *stomp.Frame
	receipts  chan string
	done      chan struct{} // closed when the read loop exits
	err       error         // read-loop exit reason; valid after done is closed

	closeOnce sync.Once
	closing   atomic.Bool
	subID     atomic.Int64
}

// Dial opens a websocket to wsURL, authenticating with HTTP basic auth
// (node name and access secret). Call Connect next.
func Dial(ctx context.Context, wsURL, user, password string, o Options) (*Conn, error) {
	log := o.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if o.TLSConfig != nil {
		transport.TLSClientConfig = o.TLSConfig.Clone()
	}
	auth := base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
	log.DebugContext(ctx, "websocket dial", "url", wsURL, "user", user)
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: &http.Client{Transport: transport},
		HTTPHeader: http.Header{"Authorization": {"Basic " + auth}},
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, fmt.Errorf("pubsub: dial %s: %w", wsURL, err)
	}
	limit := o.ReadLimit
	if limit == 0 {
		limit = DefaultReadLimit
	}
	ws.SetReadLimit(limit)

	loopCtx, cancel := context.WithCancel(context.Background())
	c := &Conn{
		ws:        ws,
		log:       log,
		url:       wsURL,
		cancel:    cancel,
		messages:  make(chan *stomp.Frame),
		connected: make(chan *stomp.Frame, 1),
		receipts:  make(chan string, 8),
		done:      make(chan struct{}),
	}
	go c.readLoop(loopCtx)

	ping := o.PingInterval
	if ping == 0 {
		ping = DefaultPingInterval
	}
	if ping > 0 {
		go c.pingLoop(loopCtx, ping)
	}
	return c, nil
}

// URL returns the websocket URL this connection was dialled with.
func (c *Conn) URL() string { return c.url }

func (c *Conn) readLoop(ctx context.Context) {
	defer close(c.done)
	for {
		_, data, err := c.ws.Read(ctx)
		if err != nil {
			if c.closing.Load() {
				err = ErrClosed
			}
			c.err = err
			return
		}
		f, err := stomp.Unmarshal(data)
		if err != nil {
			c.err = err
			_ = c.ws.Close(websocket.StatusProtocolError, "bad STOMP frame")
			return
		}
		switch f.Command {
		case "": // heart-beat
		case stomp.CmdConnected:
			v, _ := f.Get("version")
			c.log.DebugContext(ctx, "STOMP CONNECTED", "version", v)
			select {
			case c.connected <- f:
			default:
			}
		case stomp.CmdReceipt:
			id, _ := f.Get("receipt-id")
			c.log.DebugContext(ctx, "STOMP RECEIPT", "id", id)
			select {
			case c.receipts <- id:
			default:
			}
		case stomp.CmdError:
			msg, _ := f.Get("message")
			c.err = &BrokerError{Message: msg, Body: string(f.Body)}
			_ = c.ws.Close(websocket.StatusNormalClosure, "")
			return
		case stomp.CmdMessage:
			select {
			case c.messages <- f:
			case <-ctx.Done():
				c.err = ErrClosed
				return
			}
		default:
			c.log.DebugContext(ctx, "ignoring STOMP frame", "command", f.Command)
		}
	}
}

func (c *Conn) pingLoop(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.done:
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, every)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil && ctx.Err() == nil {
				c.log.Debug("websocket ping failed, closing", "url", c.url, "err", err)
				_ = c.ws.Close(websocket.StatusGoingAway, "ping timeout")
				return
			}
		}
	}
}

func (c *Conn) write(ctx context.Context, f *stomp.Frame) error {
	select {
	case <-c.done:
		return c.Err()
	default:
	}
	// ISE does not unescape STOMP 1.2 headers, so send them verbatim.
	data, err := f.MarshalVerbatim()
	if err != nil {
		return fmt.Errorf("pubsub: %w", err)
	}
	if err := c.ws.Write(ctx, websocket.MessageBinary, data); err != nil {
		return fmt.Errorf("pubsub: write %s: %w", f.Command, err)
	}
	return nil
}

// Err returns why the connection ended, or nil if it is still open.
func (c *Conn) Err() error {
	select {
	case <-c.done:
		return c.err
	default:
		return nil
	}
}

// Connect sends STOMP CONNECT for the broker's node name and waits for
// CONNECTED (or an ERROR frame, or ctx).
func (c *Conn) Connect(ctx context.Context, host string) error {
	c.log.DebugContext(ctx, "STOMP CONNECT", "host", host)
	if err := c.write(ctx, stomp.New(stomp.CmdConnect, "accept-version", "1.2", "host", host)); err != nil {
		return err
	}
	select {
	case <-c.connected:
		return nil
	case <-c.done:
		return c.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Subscribe subscribes to destination with optional extra headers (for
// example "filter"). It returns the subscription id.
func (c *Conn) Subscribe(ctx context.Context, destination string, headers map[string]string) (string, error) {
	id := strconv.FormatInt(c.subID.Add(1)-1, 10)
	f := stomp.New(stomp.CmdSubscribe, "destination", destination, "id", id)
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		f.Set(k, headers[k])
	}
	c.log.DebugContext(ctx, "STOMP SUBSCRIBE", "destination", destination, "id", id)
	return id, c.write(ctx, f)
}

// Send publishes body to destination.
func (c *Conn) Send(ctx context.Context, destination string, body []byte) error {
	f := stomp.New(stomp.CmdSend, "destination", destination, "content-length", strconv.Itoa(len(body)))
	f.Body = body
	c.log.DebugContext(ctx, "STOMP SEND", "destination", destination, "bytes", len(body))
	return c.write(ctx, f)
}

// Read returns the next MESSAGE frame. It returns an error when the
// connection ends (a *BrokerError for a broker ERROR frame, ErrClosed after
// Close) or ctx is done.
func (c *Conn) Read(ctx context.Context) (*stomp.Frame, error) {
	select {
	case f := <-c.messages:
		return f, nil
	case <-c.done:
		return nil, c.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Disconnect sends STOMP DISCONNECT, waits for the broker's receipt (so
// earlier SENDs are known to be processed) until ctx is done, then closes.
func (c *Conn) Disconnect(ctx context.Context) error {
	const receipt = "disconnect"
	err := c.write(ctx, stomp.New(stomp.CmdDisconnect, "receipt", receipt))
	if err == nil {
	wait:
		for {
			select {
			case id := <-c.receipts:
				if id == receipt {
					break wait
				}
			case <-c.done:
				break wait
			case <-ctx.Done():
				c.log.Debug("no DISCONNECT receipt before deadline", "url", c.url)
				break wait
			}
		}
	}
	_ = c.Close()
	return err
}

// Close closes the websocket without a STOMP DISCONNECT and waits for the
// read loop to finish. It is idempotent and always returns nil: a failed
// close handshake (e.g. the peer already went away) is not actionable.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		c.closing.Store(true)
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
		c.cancel()
		<-c.done
	})
	return nil
}
