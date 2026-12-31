package stomp

import (
	"bytes"
	"reflect"
	"testing"
)

func TestMarshal(t *testing.T) {
	tests := []struct {
		name  string
		frame *Frame
		want  string
	}{
		{
			name:  "connect is not escaped",
			frame: New(CmdConnect, "accept-version", "1.2", "host", "a:b"),
			want:  "CONNECT\naccept-version:1.2\nhost:a:b\n\n\x00",
		},
		{
			name:  "subscribe escapes values",
			frame: New(CmdSubscribe, "destination", "/topic/x", "filter", "mac == '00:11'\n\\"),
			want:  "SUBSCRIBE\ndestination:/topic/x\nfilter:mac == '00\\c11'\\n\\\\\n\n\x00",
		},
		{
			name:  "body",
			frame: &Frame{Command: CmdSend, Body: []byte(`{"a":1}`)},
			want:  "SEND\n\n{\"a\":1}\x00",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(tt.frame.Marshal()); got != tt.want {
				t.Errorf("Marshal() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUnmarshal(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want *Frame
	}{
		{
			name: "message",
			in:   "MESSAGE\ndestination:/topic/x\nmessage-id:1\n\n{}\x00",
			want: &Frame{Command: CmdMessage, Headers: []Header{{"destination", "/topic/x"}, {"message-id", "1"}}, Body: []byte("{}")},
		},
		{
			name: "crlf and leading heartbeats and trailing eol",
			in:   "\r\n\nCONNECTED\r\nversion:1.2\r\n\r\n\x00\r\n",
			want: &Frame{Command: CmdConnected, Headers: []Header{{"version", "1.2"}}, Body: []byte{}},
		},
		{
			name: "value containing colon is split once",
			in:   "CONNECTED\nserver:a:b\n\n\x00",
			want: &Frame{Command: CmdConnected, Headers: []Header{{"server", "a:b"}}, Body: []byte{}},
		},
		{
			name: "unescape",
			in:   "MESSAGE\nk\\c1:v\\n\\\\\\c\n\n\x00",
			want: &Frame{Command: CmdMessage, Headers: []Header{{"k:1", "v\n\\:"}}, Body: []byte{}},
		},
		{
			name: "content-length allows NUL in body",
			in:   "MESSAGE\ncontent-length:3\n\na\x00b\x00",
			want: &Frame{Command: CmdMessage, Headers: []Header{{"content-length", "3"}}, Body: []byte("a\x00b")},
		},
		{
			name: "heartbeat only",
			in:   "\n",
			want: &Frame{},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Unmarshal([]byte(tt.in))
			if err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Unmarshal() = %#v, want %#v", got, tt.want)
			}
		})
	}
}

func TestUnmarshalErrors(t *testing.T) {
	for name, in := range map[string]string{
		"no colon":              "MESSAGE\nbogus\n\n\x00",
		"no NUL":                "MESSAGE\n\nbody",
		"unterminated headers":  "MESSAGE\nk:v",
		"no newline":            "MESSAGE",
		"bad escape":            "MESSAGE\nk:\\t\n\n\x00",
		"dangling escape":       "MESSAGE\nk:\\\n\n\x00",
		"bad content-length":    "MESSAGE\ncontent-length:x\n\n\x00",
		"short body":            "MESSAGE\ncontent-length:10\n\nabc\x00",
		"content-length no NUL": "MESSAGE\ncontent-length:1\n\nab\x00",
		"trailing junk":         "MESSAGE\n\n\x00junk",
		// Found by FuzzUnmarshal: a CR that is not part of an EOL was kept in
		// the parsed frame and broke round-tripping.
		"stray CR in command":   "0\r\r\n\n\x00",
		"stray CR in header":    "CONNECTED\nk:v\r\r\n\n\x00",
		"CR inside header line": "MESSAGE\nk:a\rb\n\n\x00",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Unmarshal([]byte(in)); err == nil {
				t.Errorf("Unmarshal(%q) succeeded, want error", in)
			}
		})
	}
}

func TestMarshalVerbatim(t *testing.T) {
	f := New(CmdSubscribe, "destination", "/topic/x", "filter", `contains(mac, ':') && a == '\'`)
	got, err := f.MarshalVerbatim()
	if err != nil {
		t.Fatal(err)
	}
	want := "SUBSCRIBE\ndestination:/topic/x\nfilter:contains(mac, ':') && a == '\\'\n\n\x00"
	if string(got) != want {
		t.Errorf("MarshalVerbatim() = %q, want %q", got, want)
	}
	for name, h := range map[string]Header{
		"LF in value":  {"filter", "a\nb"},
		"CR in value":  {"filter", "a\rb"},
		"colon in key": {"a:b", "v"},
		"LF in key":    {"a\nb", "v"},
	} {
		if _, err := (&Frame{Command: CmdSubscribe, Headers: []Header{h}}).MarshalVerbatim(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestRepeatedHeaderFirstWins(t *testing.T) {
	f, err := Unmarshal([]byte("MESSAGE\nfoo:1\nfoo:2\n\n\x00"))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.Get("foo"); v != "1" {
		t.Errorf("Get(foo) = %q, want 1", v)
	}
	if _, ok := f.Get("missing"); ok {
		t.Error("Get(missing) reported present")
	}
	f.Set("foo", "3")
	if v, _ := f.Get("foo"); v != "3" {
		t.Errorf("after Set, Get(foo) = %q, want 3", v)
	}
}

func TestRoundTrip(t *testing.T) {
	in := New(CmdSend, "destination", "/topic/a:b", "weird\\key", "line1\nline2\r")
	in.Body = []byte("payload")
	out, err := Unmarshal(in.Marshal())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Errorf("round trip mismatch:\n in  %#v\n out %#v", in, out)
	}
}

func TestNewOddPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New with odd kv did not panic")
		}
	}()
	New(CmdSend, "k") //nolint:staticcheck // SA5012: deliberately odd to test the panic
}

func FuzzUnmarshal(f *testing.F) {
	f.Add([]byte("MESSAGE\ndestination:/topic/x\n\n{}\x00"))
	f.Add([]byte("MESSAGE\ncontent-length:3\n\na\x00b\x00"))
	f.Add([]byte("CONNECTED\nversion:1.2\n\n\x00"))
	f.Add([]byte("SEND\nk\\c:v\\n\n\nbody\x00\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		fr, err := Unmarshal(data)
		if err != nil || fr.Command == "" {
			return
		}
		// Anything we accept must survive a re-encode.
		if _, ok := fr.Get("content-length"); !ok && bytes.IndexByte(fr.Body, 0) >= 0 {
			t.Fatalf("accepted body with NUL and no content-length")
		}
		again, err := Unmarshal(fr.Marshal())
		if err != nil {
			t.Fatalf("re-decode of %q failed: %v", fr.Marshal(), err)
		}
		if again.Command != fr.Command || !bytes.Equal(again.Body, fr.Body) || len(again.Headers) != len(fr.Headers) {
			t.Fatalf("round trip mismatch: %#v vs %#v", fr, again)
		}
	})
}
