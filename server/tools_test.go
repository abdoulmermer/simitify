package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ulikunitz/xz"
)

func TestInstallToolsAndRejectBadChecksum(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var tarData bytes.Buffer
	writer := tar.NewWriter(&tarData)
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		body := []byte("#!/bin/sh\nexit 0\n")
		if err := writer.WriteHeader(&tar.Header{Name: "release/" + name, Mode: 0755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	xzWriter, err := xz.NewWriter(&compressed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := xzWriter.Write(tarData.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := xzWriter.Close(); err != nil {
		t.Fatal(err)
	}
	archive := compressed.Bytes()
	ytdlp := []byte("#!/bin/sh\nexit 0\n")
	ytHash := sha256.Sum256(ytdlp)
	ffHash := md5.Sum(archive)
	mux := http.NewServeMux()
	mux.HandleFunc("/yt", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(ytdlp) })
	mux.HandleFunc("/yt-sums", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "%x  yt-dlp_linux\n", ytHash) })
	mux.HandleFunc("/ffmpeg.tar.xz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(archive) })
	mux.HandleFunc("/ff-sum", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "%x  ffmpeg.tar.xz\n", ffHash) })
	server := httptest.NewServer(mux)
	defer server.Close()
	sources := toolSources{ytURL: server.URL + "/yt", ytSums: server.URL + "/yt-sums", ytName: "yt-dlp_linux", ffURL: server.URL + "/ffmpeg.tar.xz", ffSum: server.URL + "/ff-sum"}
	root := t.TempDir()
	bin, err := installTools(context.Background(), root, sources, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"yt-dlp", "ffmpeg", "ffprobe"} {
		if err := exec.Command(filepath.Join(bin, name), "--version").Run(); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(filepath.Join(bin, "yt-dlp"))
	if err != nil {
		t.Fatal(err)
	}
	sources.ytName = "missing"
	if _, err := installTools(context.Background(), root, sources, server.Client()); err == nil {
		t.Fatal("expected checksum failure")
	}
	current, err := os.ReadFile(filepath.Join(bin, "yt-dlp"))
	if err != nil || !bytes.Equal(original, current) {
		t.Fatal("failed update replaced the installed tool", err)
	}
}

func TestYtDLPAssetForLinuxRuntimes(t *testing.T) {
	for _, tc := range []struct{ arch, loader, want string }{
		{"amd64", "", "yt-dlp_linux"},
		{"arm64", "", "yt-dlp_linux_aarch64"},
		{"amd64", "ld-musl-x86_64.so.1", "yt-dlp_musllinux"},
		{"arm64", "ld-musl-aarch64.so.1", "yt-dlp_musllinux_aarch64"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			root := t.TempDir()
			if tc.loader != "" {
				if err := os.Mkdir(filepath.Join(root, "lib"), 0755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "lib", tc.loader), []byte("loader"), 0644); err != nil {
					t.Fatal(err)
				}
			}
			if got := ytDLPAsset(tc.arch, root); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
