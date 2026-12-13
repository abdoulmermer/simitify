package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCreateAndCatalogPersistence(t *testing.T) {
	root := t.TempDir()
	s := &store{root: root, wake: make(chan struct{}, 1)}
	request := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		s.create(w, httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader(body)))
		return w
	}
	if got := request(`{"url":"https://example.com/watch?v=1"}`).Code; got != 202 {
		t.Fatal(got)
	}
	if got := request(`{"url":"https://example.com/watch?v=1"}`).Code; got != 202 || len(s.jobs) != 1 {
		t.Fatal(got, s.jobs)
	}
	if got := request(`{"url":"file:///etc/passwd"}`).Code; got != 400 {
		t.Fatal(got)
	}
	var restored []job
	raw, err := os.ReadFile(filepath.Join(root, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, &restored); err != nil || len(restored) != 1 {
		t.Fatal(err, restored)
	}
	w := httptest.NewRecorder()
	s.catalog(w, httptest.NewRequest("GET", "/api", nil))
	if !bytes.Contains(w.Body.Bytes(), []byte(`"items":[]`)) {
		t.Fatal(w.Body.String())
	}
}
func TestDownloadRoutesOnlyPublishedItems(t *testing.T) {
	root := t.TempDir()
	id := "0123456789abcdef0123456789abcdef"
	dir := filepath.Join(root, "media", id)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "media.mp4"), []byte("video"), 0644); err != nil {
		t.Fatal(err)
	}
	s := &store{root: root, jobs: []job{{Status: "ready", Item: &item{ID: id}}}}
	w := httptest.NewRecorder()
	s.files(w, httptest.NewRequest("GET", "/media/"+id+"/media.mp4", nil))
	if w.Code != 200 || w.Body.String() != "video" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.files(w, httptest.NewRequest("GET", "/media/"+id+"/../catalog.json", nil))
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestDownloadPublishesCatalogCompatibleMedia(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	script := `#!/bin/sh
output=
previous=
for arg do
 if [ "$arg" = "--dump-single-json" ]; then
  printf '%s' '{"title":"Test video","artist":"Demo","duration":5,"vcodec":"h264"}'
  exit 0
 fi
 if [ "$previous" = "-o" ]; then output="$arg"; fi
 previous="$arg"
done
output=$(printf '%s' "$output" | sed 's/%(ext)s/mp4/')
printf 'video' > "$output"
printf 'cover' > "$(dirname "$output")/media.jpg"
`
	path := filepath.Join(bin, "yt-dlp")
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte("#!/bin/sh\nprintf '{\"streams\":[{\"height\":720}]}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.MkdirAll(filepath.Join(root, "media"), 0755); err != nil {
		t.Fatal(err)
	}
	s := &store{root: root, wake: make(chan struct{}, 1), jobs: []job{{URL: "https://example.com/a", Status: "pending"}}}
	result, err := s.download(s.jobs[0].URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if result.Title != "Test video" || result.Kind != "video" || result.Duration != 5000 || result.Artwork == "" {
		t.Fatalf("%+v", result)
	}
	s.jobs[0].Status = "ready"
	s.jobs[0].Item = result
	if err = s.saveLocked(); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.catalog(w, httptest.NewRequest("GET", "/api", nil))
	if !strings.Contains(w.Body.String(), `"title":"Test video"`) {
		t.Fatal(w.Body.String())
	}
	w = httptest.NewRecorder()
	s.files(w, httptest.NewRequest("GET", result.Media, nil))
	if w.Code != 200 || w.Body.String() != "video" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestCreateDistinguishesKindsAndValidatesInput(t *testing.T) {
	s := &store{root: t.TempDir(), wake: make(chan struct{}, 1)}
	send := func(body string) int {
		w := httptest.NewRecorder()
		s.create(w, httptest.NewRequest(http.MethodPost, "/api/create", strings.NewReader(body)))
		return w.Code
	}
	if got := send(`{"url":"https://example.com/song","kind":"audio"}`); got != 202 {
		t.Fatal(got)
	}
	if got := send(`{"url":"https://example.com/song","kind":"audio"}`); got != 202 || len(s.jobs) != 1 {
		t.Fatal(got, s.jobs)
	}
	if got := send(`{"url":"https://example.com/song","kind":"video"}`); got != 202 || len(s.jobs) != 2 {
		t.Fatal(got, s.jobs)
	}
	if got := send(`{"url":"https://example.com/song","kind":"other"}`); got != 400 {
		t.Fatal(got)
	}
}

func TestDownloadRespectsRequestedKind(t *testing.T) {
	root := t.TempDir()
	bin := t.TempDir()
	script := `#!/bin/sh
output=
previous=
ext=mp4
for arg do
 if [ "$arg" = "--dump-single-json" ]; then
  printf '%s' '{"title":"A video","duration":5,"vcodec":"h264"}'
  exit 0
 fi
 if [ "$arg" = "-x" ]; then ext=m4a; fi
 if [ "$previous" = "-o" ]; then output="$arg"; fi
 previous="$arg"
done
output=$(printf '%s' "$output" | sed "s/%(ext)s/$ext/")
printf 'data' > "$output"
`
	if err := os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte("#!/bin/sh\nprintf '{\"streams\":[{\"height\":720}]}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.MkdirAll(filepath.Join(root, "media"), 0755); err != nil {
		t.Fatal(err)
	}
	s := &store{root: root}
	audio, err := s.download("https://example.com/video", "audio")
	if err != nil {
		t.Fatal(err)
	}
	video, err := s.download("https://example.com/video", "video")
	if err != nil {
		t.Fatal(err)
	}
	if audio.Kind != "audio" || audio.Format != "m4a" || video.Kind != "video" || video.Format != "mp4" || audio.ID == video.ID {
		t.Fatal(audio, video)
	}
	if err := os.WriteFile(filepath.Join(bin, "ffprobe"), []byte("#!/bin/sh\nprintf '{\"streams\":[{\"height\":1080}]}'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := s.download("https://example.com/high-resolution", "video"); err == nil || !strings.Contains(err.Error(), "720p") {
		t.Fatalf("expected an oversized video to be rejected, got %v", err)
	}
}

func TestBackgroundWorkerWaitsForTools(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	worked := make(chan struct{})
	startBackgroundWorker(func() error {
		close(started)
		<-release
		return nil
	}, func() { close(worked) })
	<-started
	select {
	case <-worked:
		t.Fatal("worker ran before tool setup completed")
	default:
	}
	close(release)
	select {
	case <-worked:
	case <-time.After(time.Second):
		t.Fatal("worker did not start after tool setup")
	}
}

func TestBackgroundWorkerDoesNotRunAfterSetupFailure(t *testing.T) {
	setupFinished := make(chan struct{})
	worked := make(chan struct{}, 1)
	startBackgroundWorker(func() error {
		defer close(setupFinished)
		return errors.New("installation failed")
	}, func() { worked <- struct{}{} })
	<-setupFinished
	select {
	case <-worked:
		t.Fatal("worker ran after tool setup failed")
	case <-time.After(50 * time.Millisecond):
	}
}
