package xiaomi

import (
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/AlexxIT/go2rtc/internal/api"
	"github.com/AlexxIT/go2rtc/internal/streams"
	"github.com/AlexxIT/go2rtc/pkg/xiaomi/miss"
)

// The SD card of a Xiaomi camera (pkg/xiaomi/miss/history.go), read only:
//
//	GET /api/xiaomi/history?src=<stream>              -> {"clips":[{start,duration,type}], "events":[{time,code,kind}]}
//	GET /api/xiaomi/history/file?src=<stream>&start=<s> -> the clip that starts at that second, video/mp4
//
// Like the motor API it uses the stream's camera session, starting the stream if nobody watches it and keeping it
// streams.MotorHold afterwards. Nothing on the card or the camera is changed.
type historian interface {
	History() (*miss.History, error)
}

func withHistory(w http.ResponseWriter, r *http.Request, fn func(h *miss.History) error) {
	if r.Method != "GET" {
		http.Error(w, "GET only", http.StatusMethodNotAllowed)
		return
	}
	stream := streams.Get(r.URL.Query().Get("src"))
	if stream == nil {
		http.Error(w, "stream not found", http.StatusNotFound)
		return
	}
	err := stream.WithMotor(streams.MotorHold, func(m streams.Motorer) error {
		hs, ok := m.(historian)
		if !ok {
			return errNoHistory
		}
		h, err := hs.History()
		if err != nil {
			return err
		}
		return fn(h)
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

type historyError string

func (e historyError) Error() string { return string(e) }

const errNoHistory = historyError("xiaomi: this source has no SD card history")

func apiHistory(w http.ResponseWriter, r *http.Request) {
	withHistory(w, r, func(h *miss.History) error {
		t0 := time.Now()
		clips, err := h.Catalogue()
		if err != nil {
			return err
		}
		events, err := h.Events()
		if err != nil {
			log.Warn().Err(err).Msg("[xiaomi] history: events")
			events = nil // the clips alone are still useful
		}
		sort.Slice(clips, func(i, j int) bool { return clips[i].Start < clips[j].Start })
		sort.Slice(events, func(i, j int) bool { return events[i].Time < events[j].Time })
		log.Debug().Msgf("[xiaomi] history: %d clips, %d events in %s", len(clips), len(events), time.Since(t0))
		api.ResponseJSON(w, map[string]any{"clips": clips, "events": events})
		return nil
	})
}

func apiHistoryFile(w http.ResponseWriter, r *http.Request) {
	start, err := strconv.ParseInt(r.URL.Query().Get("start"), 10, 64)
	if err != nil || start <= 0 {
		http.Error(w, "start must be a clip's start second", http.StatusBadRequest)
		return
	}
	withHistory(w, r, func(h *miss.History) error {
		body, err := h.File(start)
		if err != nil {
			return err
		}
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("Cache-Control", "private, max-age=86400")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		_, _ = w.Write(body)
		return nil
	})
}
