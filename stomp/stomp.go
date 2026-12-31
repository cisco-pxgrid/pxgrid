// Package stomp encodes and decodes STOMP 1.2 frames as used by the pxGrid
// pubsub service. It only deals with frames; transport is the caller's
// problem (see package pubsub).
package stomp

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// Common STOMP commands.
const (
	CmdConnect     = "CONNECT"
	CmdConnected   = "CONNECTED"
	CmdSend        = "SEND"
	CmdSubscribe   = "SUBSCRIBE"
	CmdUnsubscribe = "UNSUBSCRIBE"
	CmdDisconnect  = "DISCONNECT"
	CmdMessage     = "MESSAGE"
	CmdReceipt     = "RECEIPT"
	CmdError       = "ERROR"
)

// Header is a single STOMP header.
type Header struct {
	Key   string
	Value string
}

// Frame is a STOMP frame. Headers keep wire order; when a key repeats, the
// first occurrence is the one that counts (STOMP 1.2 §"Repeated Header
// Entries").
type Frame struct {
	Command string
	Headers []Header
	Body    []byte
}

// New returns a frame with the given command and headers, given as
// alternating key, value pairs. It panics on an odd number of strings, which
// is a programming error.
func New(command string, kv ...string) *Frame {
	if len(kv)%2 != 0 {
		panic("stomp.New: odd number of header key/value strings")
	}
	f := &Frame{Command: command}
	for i := 0; i < len(kv); i += 2 {
		f.Set(kv[i], kv[i+1]) //nolint:gosec // G602: len(kv) is even, checked above
	}
	return f
}

// Get returns the first value for key and whether it was present.
func (f *Frame) Get(key string) (string, bool) {
	for _, h := range f.Headers {
		if h.Key == key {
			return h.Value, true
		}
	}
	return "", false
}

// Set replaces the first value for key, or appends the header if absent.
func (f *Frame) Set(key, value string) {
	for i := range f.Headers {
		if f.Headers[i].Key == key {
			f.Headers[i].Value = value
			return
		}
	}
	f.Headers = append(f.Headers, Header{Key: key, Value: value})
}

// escapes reports whether header escaping applies to the command. STOMP 1.2
// exempts CONNECT and CONNECTED frames.
func escapes(command string) bool {
	return command != CmdConnect && command != CmdConnected
}

var (
	escaper   = strings.NewReplacer(`\`, `\\`, "\r", `\r`, "\n", `\n`, ":", `\c`)
	errNoNull = errors.New("stomp: frame not NUL-terminated")
)

// Marshal encodes the frame with STOMP 1.2 header escaping. It does not add
// a content-length header; set one explicitly if the body may contain NUL
// bytes.
func (f *Frame) Marshal() []byte {
	return f.marshal(escapes(f.Command))
}

// MarshalVerbatim encodes the frame without header escaping, as STOMP 1.0
// did. Use it for brokers that do not unescape headers: Cisco ISE pxGrid
// takes a "filter" header containing \c literally, so colons (e.g. in MAC
// addresses) must be sent raw. A raw ':' in a value is unambiguous because
// parsers split on the first colon. Keys containing ':' and keys or values
// containing CR or LF cannot be encoded without escaping, so they are
// rejected.
func (f *Frame) MarshalVerbatim() ([]byte, error) {
	for _, h := range f.Headers {
		if strings.ContainsAny(h.Key, ":\r\n") || strings.ContainsAny(h.Value, "\r\n") {
			return nil, fmt.Errorf("stomp: header %q cannot be sent without escaping", h.Key)
		}
	}
	return f.marshal(false), nil
}

func (f *Frame) marshal(esc bool) []byte {
	var b bytes.Buffer
	b.WriteString(f.Command)
	b.WriteByte('\n')
	for _, h := range f.Headers {
		if esc {
			b.WriteString(escaper.Replace(h.Key))
			b.WriteByte(':')
			b.WriteString(escaper.Replace(h.Value))
		} else {
			b.WriteString(h.Key)
			b.WriteByte(':')
			b.WriteString(h.Value)
		}
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.Write(f.Body)
	b.WriteByte(0)
	return b.Bytes()
}

// Unmarshal decodes a single frame from data. Leading EOLs (heart-beats) are
// skipped; anything after the terminating NUL other than EOLs is an error.
// A data slice that is nothing but EOLs (a bare heart-beat) yields a frame
// with an empty Command.
func Unmarshal(data []byte) (*Frame, error) {
	data = bytes.TrimLeft(data, "\r\n")
	if len(data) == 0 {
		return &Frame{}, nil
	}

	line, rest, err := cutLine(data, "no command line")
	if err != nil {
		return nil, err
	}
	f := &Frame{Command: line}

	esc := escapes(f.Command)
	for {
		line, rest, err = cutLine(rest, "unterminated headers")
		if err != nil {
			return nil, err
		}
		if line == "" {
			break
		}
		k, v, found := strings.Cut(line, ":")
		if !found {
			return nil, fmt.Errorf("stomp: malformed header line %q", line)
		}
		if esc {
			if k, err = unescape(k); err != nil {
				return nil, err
			}
			if v, err = unescape(v); err != nil {
				return nil, err
			}
		}
		f.Headers = append(f.Headers, Header{Key: k, Value: v})
	}

	var trailer []byte
	if cl, ok := f.Get("content-length"); ok {
		n, err := strconv.Atoi(cl)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("stomp: invalid content-length %q", cl)
		}
		if len(rest) < n+1 {
			return nil, fmt.Errorf("stomp: body shorter than content-length %d", n)
		}
		if rest[n] != 0 {
			return nil, errNoNull
		}
		f.Body, trailer = rest[:n], rest[n+1:]
	} else {
		var found bool
		if f.Body, trailer, found = bytes.Cut(rest, []byte{0}); !found {
			return nil, errNoNull
		}
	}
	if len(bytes.TrimLeft(trailer, "\r\n")) != 0 {
		return nil, errors.New("stomp: trailing data after frame")
	}
	return f, nil
}

// cutLine splits off one EOL-terminated line (LF or CRLF). It fails if
// there is no LF (what names the missing part) or if the line holds a CR
// that is not part of its EOL: STOMP 1.2 allows none, and accepting one
// breaks round-tripping.
func cutLine(b []byte, what string) (line string, rest []byte, err error) {
	i := bytes.IndexByte(b, '\n')
	if i < 0 {
		return "", b, fmt.Errorf("stomp: truncated frame: %s", what)
	}
	l := bytes.TrimSuffix(b[:i], []byte{'\r'})
	if bytes.IndexByte(l, '\r') >= 0 {
		return "", b, fmt.Errorf("stomp: stray CR in line %q", l)
	}
	return string(l), b[i+1:], nil
}

func unescape(s string) (string, error) {
	if !strings.Contains(s, `\`) {
		return s, nil
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' {
			b.WriteByte(s[i])
			continue
		}
		i++
		if i == len(s) {
			return "", fmt.Errorf("stomp: dangling escape in %q", s)
		}
		switch s[i] {
		case 'r':
			b.WriteByte('\r')
		case 'n':
			b.WriteByte('\n')
		case 'c':
			b.WriteByte(':')
		case '\\':
			b.WriteByte('\\')
		default:
			return "", fmt.Errorf("stomp: invalid escape \\%c in %q", s[i], s)
		}
	}
	return b.String(), nil
}
