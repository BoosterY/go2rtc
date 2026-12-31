package miss

import (
	"errors"
	"net"
	"testing"
	"time"
)

// silentConn: a camera session that takes the login request and never answers it, as one did on 2026-12-31 02:30
// (the TCP socket stayed up). ReadCommand blocks until Close, as cs2.Conn's does.
type silentConn struct {
	closed chan struct{}
}

func (c *silentConn) Protocol() string                    { return "cs2+tcp" }
func (c *silentConn) Version() string                     { return "test" }
func (c *silentConn) WriteCommand(uint32, []byte) error   { return nil }
func (c *silentConn) ReadPacket() ([]byte, []byte, error) { return nil, nil, errors.New("no") }
func (c *silentConn) WritePacket([]byte, []byte) error    { return nil }
func (c *silentConn) RemoteAddr() net.Addr                { return &net.TCPAddr{} }
func (c *silentConn) SetDeadline(time.Time) error         { return nil }
func (c *silentConn) Close() error                        { close(c.closed); return nil }
func (c *silentConn) ReadCommand() (uint32, []byte, error) {
	<-c.closed
	return 0, nil, errors.New("closed")
}

func TestLoginGivesUpOnASilentCamera(t *testing.T) {
	c := &silentConn{closed: make(chan struct{})}
	done := make(chan error, 1)
	go func() { done <- loginTimeout(c, "pub", "sign", 100*time.Millisecond) }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("login without an answer: want an error")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("login hangs on a camera that does not answer (holds the stream's producer lock for good)")
	}
}
