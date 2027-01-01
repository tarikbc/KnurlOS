package helper

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnlockStatus(t *testing.T) {
	h := newHelper(readers{root: t.TempDir()})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/unlock", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"state":"off"`) {
		t.Fatal(w.Code, w.Body)
	}
}

func TestOpenForwardsLiteralBytes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if string(data) != " a\nb " || r.URL.String() != "/open" || r.Header.Get("X-Revision") != "example" || r.Header.Get("X-Degraded") != "true" {
			t.Error("wrong request")
		}
		w.WriteHeader(202)
		io.WriteString(w, `{"id":"one"}`)
	})}
	go s.Serve(l)
	defer s.Close()
	op, err := AskOpen(t.Context(), path, "example", []byte(" a\nb "), true)
	if err != nil || op.ID != "one" {
		t.Fatal(op, err)
	}
}
