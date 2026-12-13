package main

import (
	"archive/tar"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
)

type toolSources struct {
	ytURL, ytSums, ytName string
	ffURL, ffSum          string
}

// ytDLPAsset selects the musl build when its loader is available, as on Alpine.
func ytDLPAsset(arch, root string) string {
	loaderArch := "x86_64"
	suffix := ""
	if arch == "arm64" {
		loaderArch = "aarch64"
		suffix = "_aarch64"
	}
	if _, err := os.Stat(filepath.Join(root, "lib", "ld-musl-"+loaderArch+".so.1")); err == nil {
		return "yt-dlp_musllinux" + suffix
	}
	return "yt-dlp_linux" + suffix
}

func defaultToolSources() (toolSources, error) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		return toolSources{}, fmt.Errorf("automatic downloads support Linux amd64 and arm64, got %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	ytName := ytDLPAsset(runtime.GOARCH, "/")
	ffName := "ffmpeg-release-" + runtime.GOARCH + "-static.tar.xz"
	return toolSources{
		ytURL:  "https://github.com/yt-dlp/yt-dlp/releases/latest/download/" + ytName,
		ytSums: "https://github.com/yt-dlp/yt-dlp/releases/latest/download/SHA2-256SUMS",
		ytName: ytName,
		ffURL:  "https://johnvansickle.com/ffmpeg/releases/" + ffName,
		ffSum:  "https://johnvansickle.com/ffmpeg/releases/" + ffName + ".md5",
	}, nil
}

type downloadProgress struct {
	writer  io.Writer
	name    string
	total   int64
	written int64
	lastLog time.Time
}

func (p *downloadProgress) Write(data []byte) (int, error) {
	n, err := p.writer.Write(data)
	p.written += int64(n)
	if time.Since(p.lastLog) >= 5*time.Second {
		if p.total > 0 {
			log.Printf("tool setup: downloading %s: %d / %d bytes", p.name, p.written, p.total)
		} else {
			log.Printf("tool setup: downloading %s: %d bytes", p.name, p.written)
		}
		p.lastLog = time.Now()
	}
	return n, err
}

func fetchToolFile(ctx context.Context, client *http.Client, address, destination, name string, maxSize int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", address, resp.StatusCode)
	}
	f, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	progress := &downloadProgress{writer: f, name: name, total: resp.ContentLength, lastLog: time.Now()}
	n, copyErr := io.Copy(progress, io.LimitReader(resp.Body, maxSize+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n == 0 || n > maxSize {
		return fmt.Errorf("download %s has invalid size", address)
	}
	log.Printf("tool setup: downloaded %s (%d bytes)", name, n)
	return nil
}

func checksumFile(file, sums, name, algorithm string) error {
	data, err := os.ReadFile(sums)
	if err != nil {
		return err
	}
	var expected string
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == name {
			expected = strings.ToLower(fields[0])
			break
		}
	}
	if expected == "" {
		return fmt.Errorf("missing checksum for %s", name)
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if algorithm == "sha256" {
		h := sha256.New()
		if _, err = io.Copy(h, f); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != expected {
			return fmt.Errorf("checksum mismatch for %s", name)
		}
	} else {
		// The FFmpeg build publisher supplies an MD5 checksum for the archive.
		h := md5.New()
		if _, err = io.Copy(h, f); err != nil {
			return err
		}
		if hex.EncodeToString(h.Sum(nil)) != expected {
			return fmt.Errorf("checksum mismatch for %s", name)
		}
	}
	return nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func extractFFmpeg(ctx context.Context, archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	decompressed, err := xz.NewReader(contextReader{ctx: ctx, reader: f})
	if err != nil {
		return fmt.Errorf("opening FFmpeg archive: %w", err)
	}
	found := map[string]bool{}
	reader := tar.NewReader(decompressed)
	for {
		header, readErr := reader.Next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
		name := path.Base(header.Name)
		if name != "ffmpeg" && name != "ffprobe" {
			continue
		}
		if header.Typeflag != tar.TypeReg || found[name] || header.Size <= 0 || header.Size > 256<<20 {
			return fmt.Errorf("invalid %s in FFmpeg archive", name)
		}
		output, openErr := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
		if openErr != nil {
			return openErr
		}
		_, copyErr := io.Copy(output, reader)
		closeErr := output.Close()
		if copyErr != nil || closeErr != nil {
			return errors.Join(copyErr, closeErr)
		}
		found[name] = true
	}
	// Read the rest of the XZ stream to validate its footer and checksum.
	if _, err := io.Copy(io.Discard, decompressed); err != nil {
		return fmt.Errorf("extracting FFmpeg: %w", err)
	}
	if !found["ffmpeg"] || !found["ffprobe"] {
		return errors.New("FFmpeg archive is missing ffmpeg or ffprobe")
	}
	return nil
}

// installTools stages, verifies, and executes the downloads before publishing them.
func installTools(ctx context.Context, root string, sources toolSources, client *http.Client) (string, error) {
	bin := filepath.Join(root, "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(bin, ".install-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	yt := filepath.Join(stage, "yt-dlp")
	ytSums := filepath.Join(stage, "yt-sums")
	archive := filepath.Join(stage, "ffmpeg.tar.xz")
	ffSum := filepath.Join(stage, "ffmpeg.md5")
	for _, download := range []struct {
		url, file, name string
		limit           int64
	}{
		{sources.ytSums, ytSums, "yt-dlp checksums", 1 << 20},
		{sources.ytURL, yt, "yt-dlp", 128 << 20},
		{sources.ffSum, ffSum, "FFmpeg checksum", 1 << 20},
		{sources.ffURL, archive, "FFmpeg archive", 256 << 20},
	} {
		log.Printf("tool setup: downloading %s", download.name)
		if err := fetchToolFile(ctx, client, download.url, download.file, download.name, download.limit); err != nil {
			return "", fmt.Errorf("downloading %s: %w", download.name, err)
		}
	}
	log.Print("tool setup: verifying yt-dlp checksum")
	if err := checksumFile(yt, ytSums, sources.ytName, "sha256"); err != nil {
		return "", err
	}
	log.Print("tool setup: verifying FFmpeg archive checksum")
	if err := checksumFile(archive, ffSum, path.Base(sources.ffURL), "md5"); err != nil {
		return "", err
	}
	if err := os.Chmod(yt, 0755); err != nil {
		return "", err
	}
	log.Print("tool setup: extracting FFmpeg and ffprobe")
	if err := extractFFmpeg(ctx, archive, stage); err != nil {
		return "", err
	}
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		log.Printf("tool setup: checking %s", name)
		versionArg := "-version"
		if name == "yt-dlp" {
			versionArg = "--version"
		}
		if out, err := exec.CommandContext(ctx, filepath.Join(stage, name), versionArg).CombinedOutput(); err != nil {
			return "", fmt.Errorf("checking %s: %s: %w", name, strings.TrimSpace(string(out)), err)
		}
	}
	log.Printf("tool setup: installing tools into %s", bin)
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if err := os.Rename(filepath.Join(stage, name), filepath.Join(bin, name)); err != nil {
			return "", err
		}
	}
	return filepath.Abs(bin)
}

func setupTools(root string) error {
	sources, err := defaultToolSources()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	bin := filepath.Join(root, "bin")
	log.Printf("tool setup: selected %s for %s/%s", sources.ytName, runtime.GOOS, runtime.GOARCH)
	log.Printf("tool setup: checking existing tools in %s", bin)
	ready := true
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		versionArg := "-version"
		if name == "yt-dlp" {
			versionArg = "--version"
		}
		if err := exec.CommandContext(ctx, filepath.Join(bin, name), versionArg).Run(); err != nil {
			ready = false
			break
		}
	}
	if !ready {
		log.Print("tool setup: existing tools are missing or unusable; downloading replacements")
		bin, err = installTools(ctx, root, sources, &http.Client{Timeout: 8 * time.Minute})
		if err != nil {
			return err
		}
	} else {
		log.Print("tool setup: reusing existing tools")
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return err
	}
	if err := os.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH")); err != nil {
		return err
	}
	log.Printf("tool setup: complete; media jobs can start (tools in %s)", bin)
	return nil
}
