package cs2

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

// RDT is channel 1 of a cs2 session: the camera's file channel (SD card catalogue,
// event list, recorded files). Frames are length-prefixed like the media channel.
// Read-only use only: the requests sent on it are chosen by the caller (miss/history.go).
// Based on github.com/kisharora/go2rtc (MIT) cs2.RDTChannel, trimmed to what we need.

const rdtChunk = 1192 // payload bytes per DRW packet, as the Mi Home SDK sends them

var ErrRDTUsed = errors.New("cs2: RDT channel already open on this session")

type RDT struct {
	conn *Conn
	ch   *dataChannel
	mu   sync.Mutex // one writer
	seq  uint16
	ack  chan uint16 // UDP: acknowledged seqs on channel 1
}

// OpenRDT starts routing channel 1 to a new RDT. One per session.
func (c *Conn) OpenRDT() (*RDT, error) {
	c.rdtMu.Lock()
	defer c.rdtMu.Unlock()
	if c.rdt != nil {
		return nil, ErrRDTUsed
	}
	select {
	case <-c.done:
		return nil, c.closedErr()
	default:
	}
	r := &RDT{conn: c, ch: newDataChannel(250, 512), ack: make(chan uint16, 64)}
	c.channels[1] = r.ch
	c.rdt = r
	return r, nil
}

// ReadFrame returns the next whole frame on channel 1, or an error after timeout.
func (r *RDT) ReadFrame(timeout time.Duration) ([]byte, error) {
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case b, ok := <-r.ch.popBuf:
		if !ok {
			return nil, r.conn.closedErr()
		}
		return b, nil
	case <-t.C:
		return nil, fmt.Errorf("cs2: rdt: no frame in %s", timeout)
	case <-r.conn.done:
		return nil, r.conn.closedErr()
	}
}

// Drain drops frames already queued (a late reply to an earlier request).
func (r *RDT) Drain() {
	for {
		select {
		case <-r.ch.popBuf:
		default:
			return
		}
	}
}

// WriteFrame sends one length-prefixed frame on channel 1 (split into DRW packets).
// On UDP each packet waits for its ack (up to 5 tries of 1 s), as WriteCommand does.
func (r *RDT) WriteFrame(frame []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	data := binary.BigEndian.AppendUint32(nil, uint32(len(frame)))
	data = append(data, frame...)
	for len(data) > 0 {
		n := min(len(data), rdtChunk)
		seq := r.seq
		r.seq++
		req := make([]byte, 8+n)
		req[0], req[1], req[4], req[5] = magic, msgDrw, magicDrw, 1
		binary.BigEndian.PutUint16(req[2:4], uint16(n+4))
		binary.BigEndian.PutUint16(req[6:8], seq)
		copy(req[8:], data[:n])
		if err := r.writeChunk(seq, req); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func (r *RDT) writeChunk(seq uint16, req []byte) error {
	if r.conn.isTCP {
		_, err := r.conn.Conn.Write(req)
		return err
	}
	for try := 0; try < 5; try++ {
		if _, err := r.conn.Conn.Write(req); err != nil {
			return err
		}
		t := time.NewTimer(time.Second)
	wait:
		for {
			select {
			case got := <-r.ack:
				if got == seq {
					t.Stop()
					return nil
				}
			case <-t.C:
				break wait
			case <-r.conn.done:
				t.Stop()
				return r.conn.closedErr()
			}
		}
	}
	return fmt.Errorf("cs2: rdt: chunk %d not acknowledged", seq)
}

// acked is called by the worker for a DRW ACK on channel 1.
func (c *Conn) rdtAcked(b []byte) bool {
	if len(b) < 10 || b[4] != magicDrw || b[5] != 1 {
		return false
	}
	c.rdtMu.Lock()
	r := c.rdt
	c.rdtMu.Unlock()
	if r == nil {
		return true
	}
	count := int(binary.BigEndian.Uint16(b[6:8]))
	for i := 0; i < count && 8+2*i+2 <= len(b); i++ {
		select {
		case r.ack <- binary.BigEndian.Uint16(b[8+2*i:]):
		default:
		}
	}
	return true
}
