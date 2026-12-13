package web

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPublicExamIconsAndRevalidation(t *testing.T) {
	source, err := fs.Sub(assets, "static")
	if err != nil {
		t.Fatal(err)
	}
	handler, err := publicAssets(source)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"build", "computing", "english", "general", "mandarin", "math", "ncre", "research", "software"} {
		path := "/static/exams/" + name + ".svg"
		req := httptest.NewRequest(http.MethodGet, path, nil)
		first := httptest.NewRecorder()
		handler.ServeHTTP(first, req)
		tag := first.Header().Get("ETag")
		if first.Code != http.StatusOK || tag == "" || !strings.HasPrefix(first.Header().Get("Content-Type"), "image/svg+xml") {
			t.Fatalf("%s: status=%d headers=%v", path, first.Code, first.Header())
		}
		req.Header.Set("If-None-Match", tag)
		cached := httptest.NewRecorder()
		handler.ServeHTTP(cached, req)
		if cached.Code != http.StatusNotModified || cached.Body.Len() != 0 {
			t.Fatalf("%s: status=%d length=%d", path, cached.Code, cached.Body.Len())
		}
	}
	directory := httptest.NewRecorder()
	handler.ServeHTTP(directory, httptest.NewRequest(http.MethodGet, "/static/exams/", nil))
	if directory.Code != http.StatusNotFound {
		t.Fatalf("unexpected directory response: %d", directory.Code)
	}
}
