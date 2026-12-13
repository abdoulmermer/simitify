package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCommandHandler(t *testing.T) {
	request := func(password, authorization, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/command", strings.NewReader(body))
		r.Header.Set("Authorization", authorization)
		commandHandler(password)(w, r)
		return w
	}
	body := `{"command":"printf hello; printf error >&2; exit 7"}`
	if got := request("", "Bearer secret", body).Code; got != http.StatusNotFound {
		t.Fatalf("disabled: %d", got)
	}
	if got := request("secret", "Bearer wrong", body).Code; got != http.StatusUnauthorized {
		t.Fatalf("unauthorized: %d", got)
	}
	w := request("secret", "Bearer secret", body)
	var result struct {
		Output   string `json:"output"`
		ExitCode int    `json:"exitCode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Output != "helloerror" || result.ExitCode != 7 {
		t.Fatalf("response: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	if got := request("secret", "Bearer secret", `{"command":""}`).Code; got != http.StatusBadRequest {
		t.Fatalf("empty command: %d", got)
	}
}

func TestLimitedCommandOutput(t *testing.T) {
	var output limitedOutput
	data := make([]byte, commandOutputLimit+1)
	if n, err := output.Write(data); err != nil || n != len(data) || output.buf.Len() != commandOutputLimit || !output.truncated {
		t.Fatal("output was not limited")
	}
}
