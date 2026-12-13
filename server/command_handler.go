package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"strings"
	"time"
)

const commandOutputLimit = 1 << 20

type limitedOutput struct {
	buf       bytes.Buffer
	truncated bool
}

func (o *limitedOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := commandOutputLimit - o.buf.Len()
	if remaining < n {
		o.truncated = true
		p = p[:remaining]
	}
	_, _ = o.buf.Write(p)
	return n, nil
}

func authorizedBearer(r *http.Request, password string) bool {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	expected := sha256.Sum256([]byte(password))
	provided := sha256.Sum256([]byte(strings.TrimPrefix(auth, prefix)))
	return strings.HasPrefix(auth, prefix) && subtle.ConstantTimeCompare(provided[:], expected[:]) == 1
}

// commandHandler runs commands as the server's operating-system user.
func commandHandler(password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if password == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorizedBearer(r, password) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var input struct {
			Command string `json:"command"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		if err := decoder.Decode(&input); err != nil || strings.TrimSpace(input.Command) == "" {
			http.Error(w, "a valid JSON command is required", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", input.Command)
		cmd.WaitDelay = time.Second
		var output limitedOutput
		cmd.Stdout = &output
		cmd.Stderr = &output
		err := cmd.Run()
		result := struct {
			Output    string `json:"output"`
			ExitCode  int    `json:"exitCode"`
			Truncated bool   `json:"truncated"`
			Error     string `json:"error,omitempty"`
		}{Output: output.buf.String(), Truncated: output.truncated}
		if err != nil {
			result.ExitCode = -1
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				result.ExitCode = exitErr.ExitCode()
			}
			if ctx.Err() != nil {
				result.Error = ctx.Err().Error()
			} else if exitErr == nil {
				result.Error = err.Error()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(result)
	}
}
