package cs2

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

// RDT (channel 1) is the camera's file channel: SD card catalogue, events, files.
// A frame is length-prefixed like the media channel; writes are DRW on channel 1.

func TestRDTReadFrameTCP(t *testing.T) {
	c, conn := newTestConn(t, true)
	r, err := c.OpenRDT()
	if err != nil {
		t.Fatal(err)
	}

	body := []byte("catalogue-chunk")
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(body)))
	frame = append(frame, body...)
	// split over two DRW packets: the channel rebuilds the frame
	writeConn(t, conn, drwFrame(1, 0, frame[:7]))
	_ = readConn(t, conn, 4) // keepalive PING
	writeConn(t, conn, drwFrame(1, 1, frame[7:]))

	got, err := r.ReadFrame(testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("ReadFrame = %q, want %q", got, body)
	}
}

func TestRDTReadFrameTimeout(t *testing.T) {
	c, _ := newTestConn(t, true)
	r, err := c.OpenRDT()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.ReadFrame(50 * time.Millisecond); err == nil {
		t.Fatal("ReadFrame: want a timeout error")
	}
}

func TestRDTOpenTwice(t *testing.T) {
	c, _ := newTestConn(t, true)
	if _, err := c.OpenRDT(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.OpenRDT(); err == nil {
		t.Fatal("second OpenRDT: want an error (one owner per session)")
	}
}

func TestRDTWriteFrameTCP(t *testing.T) {
	c, conn := newTestConn(t, true)
	r, err := c.OpenRDT()
	if err != nil {
		t.Fatal(err)
	}

	frame := []byte("request")
	done := make(chan error, 1)
	go func() { done <- r.WriteFrame(frame) }()

	// tcpConn is not used here (net.Pipe): the DRW goes out as is
	got := readConn(t, conn, 8+4+len(frame))
	if got[0] != magic || got[1] != msgDrw || got[4] != magicDrw || got[5] != 1 {
		t.Fatalf("header = %x, want DRW on channel 1", got[:8])
	}
	if n := binary.BigEndian.Uint16(got[2:4]); int(n) != 4+4+len(frame) {
		t.Fatalf("size = %d, want %d", n, 4+4+len(frame))
	}
	if n := binary.BigEndian.Uint32(got[8:12]); int(n) != len(frame) {
		t.Fatalf("frame length = %d, want %d", n, len(frame))
	}
	if !bytes.Equal(got[12:], frame) {
		t.Fatalf("payload = %q, want %q", got[12:], frame)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRDTWriteFrameSplitsLongFrames(t *testing.T) {
	c, conn := newTestConn(t, true)
	r, err := c.OpenRDT()
	if err != nil {
		t.Fatal(err)
	}
	frame := bytes.Repeat([]byte{7}, 3000)
	done := make(chan error, 1)
	go func() { done <- r.WriteFrame(frame) }()

	var all []byte
	for seq := uint16(0); len(all) < 4+len(frame); seq++ {
		hdr := readConn(t, conn, 8)
		if hdr[5] != 1 || binary.BigEndian.Uint16(hdr[6:8]) != seq {
			t.Fatalf("chunk %d header %x", seq, hdr)
		}
		n := int(binary.BigEndian.Uint16(hdr[2:4])) - 4
		if n > rdtChunk {
			t.Fatalf("chunk %d is %d bytes, max %d", seq, n, rdtChunk)
		}
		all = append(all, readConn(t, conn, n)...)
	}
	if !bytes.Equal(all[4:], frame) || int(binary.BigEndian.Uint32(all)) != len(frame) {
		t.Fatal("chunks do not add up to the length-prefixed frame")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestRDTWriteFrameUDPWaitsForAck(t *testing.T) {
	c, conn := newTestConn(t, false)
	r, err := c.OpenRDT()
	if err != nil {
		t.Fatal(err)
	}
	frame := []byte("udp")
	done := make(chan error, 1)
	go func() { done <- r.WriteFrame(frame) }()

	got := readConn(t, conn, 8+4+len(frame))
	if got[5] != 1 {
		t.Fatalf("channel %d, want 1", got[5])
	}
	seq := binary.BigEndian.Uint16(got[6:8])
	// the camera acknowledges channel 1, seq
	writeConn(t, conn, []byte{magic, msgDrwAck, 0, 6, magicDrw, 1, 0, 1, byte(seq >> 8), byte(seq)})
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(testTimeout):
		t.Fatal("WriteFrame did not return after the ack")
	}
}
