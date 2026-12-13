package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDataTreeShowsNestedAndEscapedNames(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "media", "folder")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "<script>.mp4"), []byte("media"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "loop")); err != nil {
		t.Fatal(err)
	}
	s := &store{root: root}
	w := httptest.NewRecorder()
	s.dataTree(w, httptest.NewRequest(http.MethodGet, "/data", nil))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), "text/html") {
		t.Fatal(w.Code, w.Header())
	}
	for _, expected := range []string{"media", "folder", "&lt;script&gt;.mp4", "loop"} {
		if !strings.Contains(body, expected) {
			t.Errorf("missing %q in HTML", expected)
		}
	}
	if strings.Contains(body, "<script>") {
		t.Fatal("filename was rendered as HTML")
	}
}

func TestDataTreeMethodAndMissingRoot(t *testing.T) {
	s := &store{root: filepath.Join(t.TempDir(), "missing")}
	w := httptest.NewRecorder()
	s.dataTree(w, httptest.NewRequest(http.MethodPost, "/data", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal(w.Code)
	}
	w = httptest.NewRecorder()
	s.dataTree(w, httptest.NewRequest(http.MethodGet, "/data", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatal(w.Code)
	}
}
