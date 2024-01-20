package stomp

import (
	"bufio"
	"bytes"
	"strings"
)

type Stomp struct {
	Headers map[string]string
	Command string
	Content []byte
}

func New() (s *Stomp) {
	s = &Stomp{}
	s.Headers = make(map[string]string)
	return
}

func (s *Stomp) Write(out *bytes.Buffer) {
	out.Write([]byte(s.Command))
	out.Write([]byte("\n"))
	for key, value := range s.Headers {
		out.Write([]byte(key))
		out.Write([]byte(":"))
		out.Write([]byte(value))
		out.Write([]byte("\n"))
	}
	out.Write([]byte("\n"))
	if s.Content != nil {
		out.Write(s.Content)
	}
	out.Write([]byte{0})
}

func (s *Stomp) Parse(reader *bytes.Reader) error {
	buf := bufio.NewReader(reader)
	line, _, err := buf.ReadLine()
	if err != nil {
		return err
	}
	s.Command = string(line)
	// log.Printf("stomp: command = %s", s.Command)
	for {
		lineBytes, _, err := buf.ReadLine()
		if err != nil {
			return err
		}
		line := string(lineBytes)
		if line == "" {
			break
		}
		arr := strings.SplitN(line, ":", 2)
		// log.Printf("stomp: header %s = %s", arr[0], arr[1])
		s.Headers[arr[0]] = arr[1]
	}
	b, err := buf.ReadBytes(0)
	if err != nil {
		return err
	}
	// strip ending zero byte
	s.Content = b[:len(b)-1]
	return nil
}
