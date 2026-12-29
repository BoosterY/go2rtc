package miss

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/miss/cs2"
)

// History reads the camera's SD card over the session's RDT channel (cs2 channel 1): the clip catalogue, the event
// list and one clip as a file. Only these three read requests exist here; nothing on the card or the camera is
// changed. The request and reply shapes are from github.com/kisharora/go2rtc (MIT, pkg/xiaomi/miss/history.go),
// which verified them on chuangmi.camera.021a04 / ipc019 / 026c05.
//
// A request is an encrypted frame: LE command, LE payload length, payload. A reply is one or more encrypted frames:
// the first starts with LE command, LE body length, LE status; the body follows, maybe over more frames.

const (
	cmdHistoryFile      = 1  // payload: LE start second of a clip (from the catalogue): the clip as an MP4
	cmdHistoryCatalogue = 6  // the card's clips, 8 bytes each
	cmdHistoryEvents    = 11 // the detections (motion, person, ...), several replies
)

var historyEventsRequest = []byte(`{"mac":"F1F2F3F4F5F6","time":""}`)

const (
	historyMaxBody  = 20 << 20
	historyReadIdle = 15 * time.Second // between frames of one reply
)

type rdtChannel interface {
	WriteFrame([]byte) error
	ReadFrame(time.Duration) ([]byte, error)
	Drain()
}

type History struct {
	mu  sync.Mutex
	rdt rdtChannel
	key []byte
}

// Clip is one recorded file on the card.
type Clip struct {
	Start    int64 `json:"start"` // unix seconds, the clip's identity (File asks for exactly this second)
	Duration int   `json:"duration"`
	Type     int   `json:"type,omitempty"` // the record's type byte, meaning not known
}

// Event is one detection.
type Event struct {
	Time int64  `json:"time"`
	Code int    `json:"code"`
	Kind string `json:"kind"` // motion, person, pet, face, baby_cry, other
}

// History opens the RDT channel of this session (once).
func (c *Client) History() (*History, error) {
	c.historyMu.Lock()
	defer c.historyMu.Unlock()
	if c.history != nil {
		return c.history, nil
	}
	conn, ok := c.Conn.(*cs2.Conn)
	if !ok {
		return nil, errors.New("miss: history needs a cs2 camera")
	}
	r, err := conn.OpenRDT()
	if err != nil {
		return nil, err
	}
	c.history = &History{rdt: r, key: c.key}
	return c.history, nil
}

func (h *History) request(cmd uint32, payload []byte) (uint32, []byte, error) {
	raw := binary.LittleEndian.AppendUint32(nil, cmd)
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(payload)))
	raw = append(raw, payload...)
	enc, err := crypto.Encode(raw, h.key)
	if err != nil {
		return 0, nil, err
	}
	h.rdt.Drain()
	if err = h.rdt.WriteFrame(enc); err != nil {
		return 0, nil, err
	}
	return h.readReply(cmd)
}

func (h *History) readReply(cmd uint32) (status uint32, body []byte, err error) {
	declared := -1
	for {
		frame, err := h.rdt.ReadFrame(historyReadIdle)
		if err != nil {
			return 0, nil, err
		}
		plain, err := crypto.Decode(frame, h.key)
		if err != nil {
			return 0, nil, err
		}
		if declared < 0 {
			if len(plain) < 12 {
				return 0, nil, fmt.Errorf("miss: history: short reply (%d bytes)", len(plain))
			}
			if got := binary.LittleEndian.Uint32(plain); got != cmd {
				return 0, nil, fmt.Errorf("miss: history: reply to command %d, asked %d", got, cmd)
			}
			declared = int(binary.LittleEndian.Uint32(plain[4:]))
			status = binary.LittleEndian.Uint32(plain[8:])
			if declared > historyMaxBody {
				return 0, nil, fmt.Errorf("miss: history: reply of %d bytes", declared)
			}
			body = append(body, plain[12:]...)
		} else {
			body = append(body, plain...)
		}
		if len(body) >= declared {
			return status, body[:declared], nil
		}
	}
}

// Catalogue: every clip on the card, oldest first.
func (h *History) Catalogue() ([]Clip, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status, body, err := h.request(cmdHistoryCatalogue, nil)
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, fmt.Errorf("miss: catalogue: status %d", status)
	}
	return parseCatalogue(body)
}

// Record: LE u32 start, u8 duration, u8 unused, u8 type, u8 flags (bit 0: deleted).
func parseCatalogue(body []byte) ([]Clip, error) {
	if len(body)%8 != 0 {
		return nil, fmt.Errorf("miss: catalogue: %d bytes, not 8-byte records", len(body))
	}
	clips := make([]Clip, 0, len(body)/8)
	for o := 0; o+8 <= len(body); o += 8 {
		r := body[o : o+8]
		start := binary.LittleEndian.Uint32(r)
		if start == 0 || r[7]&1 != 0 || r[4] == 0 {
			continue
		}
		clips = append(clips, Clip{Start: int64(start), Duration: int(r[4]), Type: int(r[6])})
	}
	return clips, nil
}

// Events: the detections on the card, in time order.
func (h *History) Events() ([]Event, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status, body, err := h.request(cmdHistoryEvents, historyEventsRequest)
	var events []Event
	for chunk := 0; ; chunk++ {
		if err != nil {
			return nil, err
		}
		if status != 0 {
			return nil, fmt.Errorf("miss: events: status %d", status)
		}
		if len(body) < 12 {
			return nil, fmt.Errorf("miss: events: short reply")
		}
		total := binary.LittleEndian.Uint32(body[4:8])
		index := binary.LittleEndian.Uint32(body[8:12])
		// 32-byte entries from offset 44: LE i64 unix seconds, LE i32 type
		for o := 44; o+32 <= len(body); o += 32 {
			ts := int64(binary.LittleEndian.Uint64(body[o:]))
			code := int(int32(binary.LittleEndian.Uint32(body[o+8:])))
			if ts > 0 {
				events = append(events, Event{Time: ts, Code: code, Kind: eventKind(code)})
			}
		}
		if total == 0 || index >= total || chunk > 4096 {
			return events, nil
		}
		status, body, err = h.readReply(cmdHistoryEvents)
	}
}

func eventKind(code int) string {
	switch code {
	case 0:
		return "motion"
	case 1:
		return "person"
	case 2, 3:
		return "pet"
	case 4, 5:
		return "face"
	case 7:
		return "baby_cry"
	}
	return "other"
}

// File: the clip that starts at that second, as the camera stored it (MP4).
func (h *History) File(start int64) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	status, body, err := h.request(cmdHistoryFile, binary.LittleEndian.AppendUint32(nil, uint32(start)))
	if err != nil {
		return nil, err
	}
	if status != 0 {
		return nil, fmt.Errorf("miss: file %d: status %d", start, status)
	}
	return body, nil
}
