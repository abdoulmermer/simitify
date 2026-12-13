package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCookieUpload(t *testing.T) {
	root := t.TempDir()
	handler := cookieHandler(root, "secret")
	request := func(token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/cookies", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	if got := request("wrong", "stolen").Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthorized: %d", got)
	}
	if got := request("secret", "# Netscape HTTP Cookie File\nexample\n").Code; got != http.StatusNoContent {
		t.Fatalf("upload: %d", got)
	}
	file := filepath.Join(root, "cookies.txt")
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "# Netscape HTTP Cookie File\nexample\n" {
		t.Fatalf("cookies: %q, %v", data, err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("permissions: %v, %v", info, err)
	}
	if got := request("secret", strings.Repeat("x", (2<<20)+1)).Code; got != http.StatusBadRequest {
		t.Fatalf("oversized: %d", got)
	}
	data, err = os.ReadFile(file)
	if err != nil || string(data) != "# Netscape HTTP Cookie File\nexample\n" {
		t.Fatal("failed upload replaced cookies")
	}
}

func TestYtDLPUsesCookiesWhenPresent(t *testing.T) {
	root, bin := t.TempDir(), t.TempDir()
	script := "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "yt-dlp"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	s := &store{root: root}
	out, err := s.run(context.Background(), "--dump-single-json", "--", "https://example.com")
	if err != nil || strings.Contains(string(out), "--cookies") {
		t.Fatalf("without cookies: %s %v", out, err)
	}
	cookieFile := filepath.Join(root, "cookies.txt")
	if err := os.WriteFile(cookieFile, []byte("cookies"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, option := range []string{"--dump-single-json", "--no-progress"} {
		out, err = s.run(context.Background(), option, "--", "https://example.com")
		if err != nil || !strings.HasPrefix(string(out), "--cookies\n"+cookieFile+"\n") {
			t.Fatalf("with cookies: %s %v", out, err)
		}
	}
}
