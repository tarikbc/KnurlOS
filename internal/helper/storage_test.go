package helper

import (
	"context"
	"github.com/tarikbc/KnurlOS/internal/storage"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStorageSocketBounds(t *testing.T) {
	for _, input := range []string{`{"Op":"scan","Actor":1,"Device":"/dev/path"}`, `{"Actor":0,"Op":"scan"}`, `{"Actor":1,"Op":"format"}`, `{"Actor":1,"Op":"confirm","Secret":"` + strings.Repeat("a", 100000) + `"}`} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/storage", strings.NewReader(input))
		storageRoute(w, r, func(context.Context, storage.Request) (storage.Result, error) {
			t.Fatal("unsafe request reached root")
			return storage.Result{}, nil
		})
		if w.Code != 400 || strings.Contains(w.Body.String(), "Secret") {
			t.Fatal(w.Code)
		}
	}
}
