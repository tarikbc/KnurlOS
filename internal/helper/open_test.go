package helper

import (
	"net/http/httptest"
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
