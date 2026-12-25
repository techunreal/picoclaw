package relaunch

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

// message is one line of JSON between the two launchers.
type message struct {
	Token string `json:"token,omitempty"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
	Plan  *Plan  `json:"plan,omitempty"`
}

const (
	stateReady   = "ready"   // new: settings are read, the port may be handed over
	stateRelease = "release" // old: the port is free
	stateServing = "serving" // new: the page can be opened
	stateFailed  = "failed"  // new: gives up
	stateAbort   = "abort"   // old: stays, the new one has to end
)

// Plan is where the new launcher is going to listen.
type Plan struct {
	Port int `json:"port"`
	// ThisComputerOnly is true when other devices cannot reach it.
	ThisComputerOnly bool `json:"this_computer_only"`
}

const (
	defaultReadyTimeout   = 45 * time.Second
	defaultServingTimeout = 60 * time.Second
)

// Successor is a started launcher that waits for the port.
type Successor struct {
	Plan   Plan
	Method string // how it was started, for the log
	PID    int

	process process
	conn    net.Conn
	lines   *bufio.Reader
	timeout time.Duration
}

// process is a started program.
type process interface {
	pid() int
	exited() <-chan struct{}
	kill()
}

// Start runs a new launcher and returns once it has read its settings and only
// needs the port. When it returns an error, nothing of the new launcher is left and
// this one has not changed.
func Start(ctx context.Context, command Command, currentPort int) (*Successor, error) {
	return start(ctx, command, currentPort, defaultReadyTimeout, defaultServingTimeout)
}

func start(
	ctx context.Context, command Command, currentPort int, readyTimeout, servingTimeout time.Duration,
) (*Successor, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot wait for the new launcher: %w", err)
	}
	defer listener.Close()
	secret := make([]byte, 16)
	if _, err = rand.Read(secret); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(secret)

	command.Env = append(
		withoutRelaunchVariables(command.Env),
		envAddress+"="+listener.Addr().String(),
		envToken+"="+token,
		envPort+"="+strconv.Itoa(currentPort),
	)
	started, method, err := startDetached(command)
	if err != nil {
		return nil, fmt.Errorf("the new launcher could not be started: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	successor := &Successor{Method: method, PID: started.pid(), process: started, timeout: servingTimeout}
	if err := successor.waitUntilReady(ctx, listener, token); err != nil {
		successor.Abort()
		return nil, err
	}
	return successor, nil
}

func (s *Successor) waitUntilReady(ctx context.Context, listener net.Listener, token string) error {
	type arrival struct {
		conn  net.Conn
		lines *bufio.Reader
		first message
	}
	arrivals := make(chan arrival)
	done := make(chan struct{})
	defer close(done)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			// Any local program can connect; only the one with the token counts.
			go func() {
				lines := bufio.NewReader(conn)
				first, err := readMessage(lines)
				if err != nil || subtle.ConstantTimeCompare([]byte(first.Token), []byte(token)) != 1 {
					_ = conn.Close()
					return
				}
				select {
				case arrivals <- arrival{conn, lines, first}:
				case <-done:
					_ = conn.Close()
				}
			}()
		}
	}()

	select {
	case a := <-arrivals:
		s.conn, s.lines = a.conn, a.lines
		return s.accept(a.first, stateReady)
	case <-s.process.exited():
		// Its last words may still be on the way.
		select {
		case a := <-arrivals:
			s.conn, s.lines = a.conn, a.lines
			if err := s.accept(a.first, stateReady); err != nil {
				return err
			}
		case <-time.After(time.Second):
		}
		return errors.New("the new launcher ended while it was starting")
	case <-ctx.Done():
		return errors.New("the new launcher did not get ready in time")
	}
}

func (s *Successor) accept(got message, want string) error {
	if got.State == stateFailed {
		return fmt.Errorf("the new launcher reported: %s", got.Error)
	}
	if got.State != want {
		return fmt.Errorf("unexpected answer %q from the new launcher", got.State)
	}
	if got.Plan != nil {
		s.Plan = *got.Plan
	}
	return nil
}

// HandOver tells the new launcher that the port is free and waits until it serves
// the page. After an error the new launcher is gone and the port is free again.
func (s *Successor) HandOver() error {
	err := writeMessage(s.conn, message{State: stateRelease})
	if err == nil {
		var got message
		_ = s.conn.SetReadDeadline(time.Now().Add(s.timeout))
		if got, err = readMessage(s.lines); err == nil {
			err = s.accept(got, stateServing)
		} else {
			err = errors.New("the new launcher ended or did not open its page in time")
		}
	}
	if err != nil {
		s.Abort()
		return err
	}
	_ = s.conn.Close()
	return nil
}

// Abort ends the new launcher.
func (s *Successor) Abort() {
	if s.conn != nil {
		_ = writeMessage(s.conn, message{State: stateAbort})
	}
	// Before the connection is closed: a new launcher that loses it goes on alone.
	s.process.kill()
	select {
	case <-s.process.exited():
	case <-time.After(10 * time.Second):
	}
	if s.conn != nil {
		_ = s.conn.Close()
	}
}

func readMessage(lines *bufio.Reader) (message, error) {
	line, err := lines.ReadSlice('\n')
	if err != nil {
		return message{}, err
	}
	var got message
	return got, json.Unmarshal(line, &got)
}

func writeMessage(conn net.Conn, m message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = conn.Write(append(data, '\n'))
	return err
}
