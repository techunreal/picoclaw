package relaunch

import (
	"bufio"
	"errors"
	"net"
	"os"
	"strconv"
	"time"
)

// Takeover is the new launcher's side. A nil Takeover is a normal start; all of its
// methods then do nothing.
type Takeover struct {
	conn     net.Conn
	lines    *bufio.Reader
	token    string
	port     int
	reported bool
}

// ErrAborted means that the running launcher stays.
var ErrAborted = errors.New("the running launcher keeps running")

// FromEnvironment returns nil unless a running launcher started this process to
// replace it. The variables are removed so that no other program inherits them.
func FromEnvironment() *Takeover {
	address, token := os.Getenv(envAddress), os.Getenv(envToken)
	port, _ := strconv.Atoi(os.Getenv(envPort))
	for _, name := range []string{envAddress, envToken, envPort} {
		_ = os.Unsetenv(name)
	}
	if address == "" || token == "" {
		return nil
	}
	conn, err := net.DialTimeout("tcp", address, 10*time.Second)
	if err != nil {
		// The running launcher is gone, so this is a normal start.
		return nil
	}
	return &Takeover{conn: conn, lines: bufio.NewReader(conn), token: token, port: port}
}

// SamePort reports whether the running launcher still holds this port.
func (t *Takeover) SamePort(port int) bool { return t != nil && t.port == port }

// WaitForPort reports that the settings are fine and waits until the running
// launcher has given up its port. It returns ErrAborted when that one stays.
func (t *Takeover) WaitForPort(plan Plan) error {
	if t == nil {
		return nil
	}
	if err := t.send(message{State: stateReady, Plan: &plan}); err != nil {
		return nil // the running launcher is gone
	}
	got, err := readMessage(t.lines)
	if err != nil {
		return nil // the same: better this launcher than none
	}
	if got.State != stateRelease {
		return ErrAborted
	}
	return nil
}

// Serving reports that the page can be opened. The running launcher then ends.
func (t *Takeover) Serving() {
	if t == nil || t.reported {
		return
	}
	t.reported = true
	_ = t.send(message{State: stateServing})
	_ = t.conn.Close()
}

// Failed tells the running launcher why this one gives up.
func (t *Takeover) Failed(reason string) {
	if t == nil || t.reported {
		return
	}
	t.reported = true
	_ = t.send(message{State: stateFailed, Error: reason})
	_ = t.conn.Close()
}

func (t *Takeover) send(m message) error {
	m.Token, t.token = t.token, ""
	return writeMessage(t.conn, m)
}
