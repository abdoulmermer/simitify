package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type item struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Artist   string `json:"artist"`
	Album    string `json:"album,omitempty"`
	Group    string `json:"group,omitempty"`
	Kind     string `json:"kind"`
	Format   string `json:"format"`
	Duration int64  `json:"durationMs,omitempty"`
	Media    string `json:"media"`
	Artwork  string `json:"artwork,omitempty"`
	Revision int    `json:"mediaRevision"`
}
type job struct {
	URL    string `json:"url"`
	Kind   string `json:"kind,omitempty"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Item   *item  `json:"item,omitempty"`
}
type store struct {
	mu   sync.Mutex
	jobs []job
	root string
	wake chan struct{}
}
type metadata struct {
	Title    string  `json:"title"`
	Artist   string  `json:"artist"`
	Uploader string  `json:"uploader"`
	Album    string  `json:"album"`
	Duration float64 `json:"duration"`
	Vcodec   string  `json:"vcodec"`
	Ext      string  `json:"ext"`
	Formats  []struct {
		Vcodec string `json:"vcodec"`
		Height int    `json:"height"`
	} `json:"formats"`
}

var validID = regexp.MustCompile(`^[a-f0-9]{32}$`)

func (s *store) saveLocked() error {
	data, err := json.MarshalIndent(s.jobs, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.root, ".catalog-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(s.root, "catalog.json"))
}
func (s *store) notify() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *store) create(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", 405)
		return
	}
	var input struct {
		URL  string `json:"url"`
		Kind string `json:"kind"`
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	if err := d.Decode(&input); err != nil {
		http.Error(w, "invalid JSON", 400)
		return
	}
	u, err := url.Parse(strings.TrimSpace(input.URL))
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		http.Error(w, "a valid HTTP or HTTPS URL is required", 400)
		return
	}
	input.URL = u.String()
	if input.Kind != "" && input.Kind != "audio" && input.Kind != "video" {
		http.Error(w, "kind must be audio or video", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	for i := range s.jobs {
		existingKind := s.jobs[i].Kind
		if existingKind == "" && s.jobs[i].Item != nil {
			existingKind = s.jobs[i].Item.Kind
		}
		if s.jobs[i].URL == input.URL && (existingKind == input.Kind || input.Kind == "") {
			if s.jobs[i].Status == "failed" {
				s.jobs[i].Status = "pending"
				s.jobs[i].Error = ""
				if err = s.saveLocked(); err != nil {
					s.jobs[i].Status = "failed"
					s.jobs[i].Error = "retry could not be saved"
					s.mu.Unlock()
					http.Error(w, "could not save job", 500)
					return
				}
				s.notify()
			}
			s.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			return
		}
	}
	s.jobs = append(s.jobs, job{URL: input.URL, Kind: input.Kind, Status: "pending"})
	if err = s.saveLocked(); err != nil {
		s.jobs = s.jobs[:len(s.jobs)-1]
		s.mu.Unlock()
		http.Error(w, "could not save job", 500)
		return
	}
	s.mu.Unlock()
	s.notify()
	w.WriteHeader(http.StatusAccepted)
}
func (s *store) catalog(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/api" && r.URL.Path != "/api/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", 405)
		return
	}
	s.mu.Lock()
	items := make([]item, 0)
	for _, j := range s.jobs {
		if j.Status == "ready" && j.Item != nil {
			items = append(items, *j.Item)
		}
	}
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(struct {
		Items []item `json:"items"`
	}{items})
}
func (s *store) files(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", 405)
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/media/"), "/")
	if len(parts) != 2 || !validID.MatchString(parts[0]) || (parts[1] != "media.mp4" && parts[1] != "media.m4a" && parts[1] != "cover.jpg") {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	ready := false
	for _, j := range s.jobs {
		if j.Status == "ready" && j.Item != nil && j.Item.ID == parts[0] {
			ready = true
			break
		}
	}
	s.mu.Unlock()
	if !ready {
		http.NotFound(w, r)
		return
	}
	http.ServeFile(w, r, filepath.Join(s.root, "media", parts[0], parts[1]))
}
func (s *store) work() {
	for {
		<-s.wake
		for {
			s.mu.Lock()
			index := -1
			for i := range s.jobs {
				if s.jobs[i].Status == "pending" {
					index = i
					break
				}
			}
			if index < 0 {
				s.mu.Unlock()
				break
			}
			link := s.jobs[index].URL
			kind := s.jobs[index].Kind
			s.mu.Unlock()
			result, err := s.download(link, kind)
			s.mu.Lock()
			if err != nil {
				s.jobs[index].Status = "failed"
				s.jobs[index].Error = err.Error()
				log.Printf("processing failed: %v", err)
			} else {
				s.jobs[index].Status = "ready"
				s.jobs[index].Item = result
			}
			if err := s.saveLocked(); err != nil {
				log.Printf("saving job: %v", err)
				s.jobs[index].Status = "pending"
				s.mu.Unlock()
				time.Sleep(5 * time.Second)
				continue
			}
			s.mu.Unlock()
		}
	}
}
func (s *store) run(ctx context.Context, args ...string) ([]byte, error) {
	cookies := filepath.Join(s.root, "cookies.txt")
	if _, err := os.Stat(cookies); err == nil {
		args = append([]string{"--cookies", cookies}, args...)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("checking cookies: %w", err)
	}
	cmd := exec.CommandContext(ctx, "yt-dlp", args...)
	out, err := cmd.Output()
	if err != nil {
		var e *exec.ExitError
		if errors.As(err, &e) {
			return nil, fmt.Errorf("yt-dlp failed: %s", strings.TrimSpace(string(e.Stderr)))
		}
		return nil, err
	}
	return out, nil
}
func (s *store) download(link, requestedKind string) (*item, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	out, err := s.run(ctx, "--ignore-config", "--no-playlist", "--no-warnings", "--dump-single-json", "--", link)
	if err != nil {
		return nil, err
	}
	var m metadata
	if err = json.Unmarshal(out, &m); err != nil {
		return nil, err
	}
	video := (m.Vcodec != "" && m.Vcodec != "none") || (m.Vcodec == "" && (m.Ext == "mp4" || m.Ext == "webm" || m.Ext == "mov" || m.Ext == "mkv"))
	for _, f := range m.Formats {
		if f.Vcodec != "" && f.Vcodec != "none" && f.Height > 0 {
			video = true
			break
		}
	}
	if requestedKind != "" {
		video = requestedKind == "video"
	}
	kind, format := "audio", "m4a"
	if video {
		kind, format = "video", "mp4"
	}
	identity := link
	if requestedKind != "" {
		identity += "\x00" + requestedKind
	}
	digest := sha256.Sum256([]byte(identity))
	id := hex.EncodeToString(digest[:16])
	parent := filepath.Join(s.root, "media")
	temp, err := os.MkdirTemp(parent, ".download-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	args := []string{"--ignore-config", "--no-playlist", "--no-warnings", "--no-progress", "--embed-metadata", "--convert-thumbnails", "jpg", "--write-thumbnail", "-o", filepath.Join(temp, "media.%(ext)s")}
	if video {
		args = append(args, "--embed-thumbnail")
		args = append(args, "-f", "bv*[height<=?720][ext=mp4]+ba[ext=m4a]/b[height<=?720][ext=mp4]/bv*[height<=?720]+ba/b[height<=?720]", "--merge-output-format", "mp4", "--remux-video", "mp4")
	} else {
		args = append(args, "-x", "--audio-format", "m4a")
	}
	args = append(args, "--", link)
	if _, err = s.run(ctx, args...); err != nil {
		return nil, err
	}
	media := filepath.Join(temp, "media."+format)
	if st, err := os.Stat(media); err != nil || st.Size() == 0 {
		return nil, errors.New("download produced no playable media")
	}
	if video {
		probe := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "V:0", "-show_entries", "stream=height", "-of", "json", media)
		result, err := probe.Output()
		var info struct {
			Streams []struct {
				Height int `json:"height"`
			} `json:"streams"`
		}
		if err != nil || json.Unmarshal(result, &info) != nil || len(info.Streams) == 0 || info.Streams[0].Height <= 0 {
			return nil, errors.New("the link did not provide a playable video")
		}
		if info.Streams[0].Height > 720 {
			return nil, errors.New("the link does not provide a video at 720p or lower")
		}
	}
	artwork := ""
	if _, err = os.Stat(filepath.Join(temp, "media.jpg")); err == nil {
		if err = os.Rename(filepath.Join(temp, "media.jpg"), filepath.Join(temp, "cover.jpg")); err != nil {
			return nil, err
		}
		artwork = "/media/" + id + "/cover.jpg"
		if !video {
			embedded := filepath.Join(temp, "embedded.m4a")
			cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-v", "error",
				"-i", media, "-i", filepath.Join(temp, "cover.jpg"),
				"-map", "0:a", "-map", "1:v:0", "-map_metadata", "0",
				"-c", "copy", "-disposition:v:0", "attached_pic", embedded)
			if output, err := cmd.CombinedOutput(); err != nil {
				return nil, fmt.Errorf("embedding cover art: %s: %w", strings.TrimSpace(string(output)), err)
			}
			if err := os.Rename(embedded, media); err != nil {
				return nil, err
			}
		}
	}
	destination := filepath.Join(parent, id)
	if err = os.Rename(temp, destination); err != nil {
		if _, statErr := os.Stat(filepath.Join(destination, "media."+format)); statErr != nil {
			return nil, err
		}
		if _, statErr := os.Stat(filepath.Join(destination, "cover.jpg")); statErr == nil {
			artwork = "/media/" + id + "/cover.jpg"
		}
	}
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = "Untitled"
	}
	artist := strings.TrimSpace(m.Artist)
	if artist == "" {
		artist = strings.TrimSpace(m.Uploader)
	}
	if artist == "" {
		artist = "Unknown artist"
	}
	return &item{ID: id, Title: title, Artist: artist, Album: m.Album, Kind: kind, Format: format, Duration: int64(m.Duration * 1000), Media: "/media/" + id + "/media." + format, Artwork: artwork, Revision: 1}, nil
}

// startBackgroundWorker keeps the HTTP server responsive while tools are prepared.
// Jobs remain pending if setup fails, and will be retried on the next restart.
func startBackgroundWorker(setup func() error, work func()) {
	go func() {
		if setup != nil {
			if err := setup(); err != nil {
				log.Printf("setting up media tools: %v; media jobs will remain pending until restart", err)
				return
			}
		}
		work()
	}()
}

func main() {
	downloadTools := os.Getenv("SIMITIFY_DOWNLOAD_TOOLS")
	root := os.Getenv("SIMITIFY_DATA_DIR")
	if root == "" {
		root = "data"
	}
	if err := os.MkdirAll(filepath.Join(root, "media"), 0755); err != nil {
		log.Fatal(err)
	}
	s := &store{root: root, wake: make(chan struct{}, 1)}
	data, err := os.ReadFile(filepath.Join(root, "catalog.json"))
	if err == nil {
		if err = json.Unmarshal(data, &s.jobs); err != nil {
			log.Fatalf("load catalog: %v", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		log.Fatal(err)
	}
	var setup func() error
	if downloadTools == "true" {
		setup = func() error { return setupTools(root) }
	}
	startBackgroundWorker(setup, s.work)
	s.notify()
	mux := http.NewServeMux()
	mux.HandleFunc("/data", s.dataTree)
	mux.HandleFunc("/data/", s.dataTree)
	mux.HandleFunc("/api/create", s.create)
	mux.HandleFunc("/api/command", commandHandler(os.Getenv("SIMITIFY_COMMAND_PASSWORD")))
	mux.HandleFunc("/api/cookies", cookieHandler(root, os.Getenv("SIMITIFY_COMMAND_PASSWORD")))
	mux.HandleFunc("/api", s.catalog)
	mux.HandleFunc("/api/", s.catalog)
	mux.HandleFunc("/media/", s.files)
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	address := os.Getenv("SIMITIFY_LISTEN")
	if address == "" {
		address = fmt.Sprintf(":%s", port)
	}
	if _, _, err := net.SplitHostPort(address); err != nil {
		log.Fatal(err)
	}
	log.Printf("Simitify server listening on %s", address)
	log.Fatal(http.ListenAndServe(address, mux))
}
