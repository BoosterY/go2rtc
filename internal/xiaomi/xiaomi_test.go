package xiaomi

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestMotorQuery(t *testing.T) {
	for query, want := range map[string]int{
		"src=none&operation=1":         http.StatusNotFound,
		"src=none&operation=1&hold=30": http.StatusNotFound,
		"src=none&operation=5":         http.StatusBadRequest,
		"src=none&operation=1&hold=-1": http.StatusBadRequest,
		"src=none&operation=1&hold=1m": http.StatusBadRequest,
	} {
		w := httptest.NewRecorder()
		apiMotor(w, httptest.NewRequest("POST", "/api/xiaomi/motor?"+query, nil))
		if w.Code != want {
			t.Errorf("%s: status %d, want %d", query, w.Code, want)
		}
	}
}

func TestMoveQuery(t *testing.T) {
	for _, c := range []struct {
		handler http.HandlerFunc
		method  string
		query   string
		want    int
	}{
		{apiMove, "POST", "src=none&operation=2", http.StatusNotFound},
		{apiMove, "POST", "src=none&operation=0", http.StatusBadRequest},
		{apiMove, "POST", "src=none", http.StatusBadRequest},
		{apiMove, "GET", "src=none&operation=2", http.StatusMethodNotAllowed},
		{apiStop, "POST", "src=none", http.StatusNotFound},
		{apiStop, "GET", "src=none", http.StatusMethodNotAllowed},
	} {
		w := httptest.NewRecorder()
		c.handler(w, httptest.NewRequest(c.method, "/api/xiaomi/motor/x?"+c.query, nil))
		if w.Code != c.want {
			t.Errorf("%s %s: status %d, want %d", c.method, c.query, w.Code, c.want)
		}
	}
}
