package miss

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/AlexxIT/go2rtc/pkg/xiaomi/crypto"
)

// fakeRDT answers like the camera: frames are queued replies.
type fakeRDT struct {
	frames [][]byte
	writes [][]byte
}

func (f *fakeRDT) WriteFrame(b []byte) error { f.writes = append(f.writes, b); return nil }
func (f *fakeRDT) ReadFrame(time.Duration) ([]byte, error) {
	if len(f.frames) == 0 {
		return nil, errors.New("no frame")
	}
	v := f.frames[0]
	f.frames = f.frames[1:]
	return v, nil
}
func (f *fakeRDT) Drain() {}

func reply(t *testing.T, key []byte, cmd, status uint32, body []byte) []byte {
	t.Helper()
	raw := binary.LittleEndian.AppendUint32(nil, cmd)
	raw = binary.LittleEndian.AppendUint32(raw, uint32(len(body)))
	raw = binary.LittleEndian.AppendUint32(raw, status)
	raw = append(raw, body...)
	v, err := crypto.Encode(raw, key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// the request on the wire: encrypted LE cmd, LE len, payload
func request(t *testing.T, key, frame []byte) (cmd uint32, payload []byte) {
	t.Helper()
	plain, err := crypto.Decode(frame, key)
	if err != nil {
		t.Fatal(err)
	}
	n := binary.LittleEndian.Uint32(plain[4:])
	return binary.LittleEndian.Uint32(plain), plain[8 : 8+n]
}

func TestHistoryCatalogue(t *testing.T) {
	key := make([]byte, 32)
	body := make([]byte, 24)
	binary.LittleEndian.PutUint32(body, 1792281603)
	body[4] = 60
	binary.LittleEndian.PutUint32(body[8:], 1792281663)
	body[12] = 60
	body[14] = 2 // a type byte
	binary.LittleEndian.PutUint32(body[16:], 1792281723)
	body[20] = 59
	body[23] = 1 // tombstone: not footage
	h := &History{rdt: &fakeRDT{frames: [][]byte{reply(t, key, cmdHistoryCatalogue, 0, body)}}, key: key}

	clips, err := h.Catalogue()
	if err != nil {
		t.Fatal(err)
	}
	if len(clips) != 2 || clips[0].Start != 1792281603 || clips[0].Duration != 60 || clips[1].Type != 2 {
		t.Fatalf("clips = %+v", clips)
	}
	cmd, payload := request(t, key, h.rdt.(*fakeRDT).writes[0])
	if cmd != cmdHistoryCatalogue || len(payload) != 0 {
		t.Fatalf("request cmd %d payload %x", cmd, payload)
	}
}

func TestHistoryCatalogueSplitReply(t *testing.T) {
	key := make([]byte, 32)
	body := make([]byte, 16)
	binary.LittleEndian.PutUint32(body, 1792281603)
	body[4] = 60
	binary.LittleEndian.PutUint32(body[8:], 1792281663)
	body[12] = 60
	whole, _ := crypto.Decode(reply(t, key, cmdHistoryCatalogue, 0, body), key)
	// header + 5 bytes, then the rest: each frame encrypted on its own
	f1, _ := crypto.Encode(whole[:17], key)
	f2, _ := crypto.Encode(whole[17:], key)
	h := &History{rdt: &fakeRDT{frames: [][]byte{f1, f2}}, key: key}
	clips, err := h.Catalogue()
	if err != nil || len(clips) != 2 {
		t.Fatalf("clips %+v err %v", clips, err)
	}
}

func TestHistoryReplyForAnotherCommand(t *testing.T) {
	key := make([]byte, 32)
	h := &History{rdt: &fakeRDT{frames: [][]byte{reply(t, key, cmdHistoryFile, 0, []byte{1})}}, key: key}
	if _, err := h.Catalogue(); err == nil {
		t.Fatal("a reply to another command was accepted")
	}
}

func TestHistoryStatusError(t *testing.T) {
	key := make([]byte, 32)
	h := &History{rdt: &fakeRDT{frames: [][]byte{reply(t, key, cmdHistoryCatalogue, 2, nil)}}, key: key}
	if _, err := h.Catalogue(); err == nil {
		t.Fatal("status 2 was accepted")
	}
}

func TestHistoryEvents(t *testing.T) {
	key := make([]byte, 32)
	msg1 := make([]byte, 44+64)
	binary.LittleEndian.PutUint32(msg1[4:], 2) // total
	binary.LittleEndian.PutUint32(msg1[8:], 1) // index
	binary.LittleEndian.PutUint64(msg1[44:], 1796220000)
	binary.LittleEndian.PutUint32(msg1[52:], 0) // motion
	binary.LittleEndian.PutUint64(msg1[76:], 1796220060)
	binary.LittleEndian.PutUint32(msg1[84:], 1) // person
	msg2 := make([]byte, 44+32)
	binary.LittleEndian.PutUint32(msg2[4:], 2)
	binary.LittleEndian.PutUint32(msg2[8:], 2)
	binary.LittleEndian.PutUint64(msg2[44:], 1796220120)
	binary.LittleEndian.PutUint32(msg2[52:], 7) // baby cry
	f := &fakeRDT{frames: [][]byte{reply(t, key, cmdHistoryEvents, 0, msg1), reply(t, key, cmdHistoryEvents, 0, msg2)}}
	h := &History{rdt: f, key: key}

	events, err := h.Events()
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{{1796220000, 0, "motion"}, {1796220060, 1, "person"}, {1796220120, 7, "baby_cry"}}
	if len(events) != 3 || events[0] != want[0] || events[1] != want[1] || events[2] != want[2] {
		t.Fatalf("events = %+v", events)
	}
	cmd, payload := request(t, key, f.writes[0])
	if cmd != cmdHistoryEvents || !bytes.Contains(payload, []byte(`"time"`)) {
		t.Fatalf("request cmd %d payload %s", cmd, payload)
	}
}

func TestHistoryFile(t *testing.T) {
	key := make([]byte, 32)
	mp4 := append([]byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p'}, bytes.Repeat([]byte{9}, 5000)...)
	f := &fakeRDT{frames: [][]byte{reply(t, key, cmdHistoryFile, 0, mp4)}}
	h := &History{rdt: f, key: key}
	got, err := h.File(1792281603)
	if err != nil || !bytes.Equal(got, mp4) {
		t.Fatalf("file %d bytes err %v", len(got), err)
	}
	cmd, payload := request(t, key, f.writes[0])
	if cmd != cmdHistoryFile || binary.LittleEndian.Uint32(payload) != 1792281603 {
		t.Fatalf("request cmd %d payload %x", cmd, payload)
	}
}
