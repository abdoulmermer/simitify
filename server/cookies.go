package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// cookieHandler atomically replaces the private Netscape-format cookie file.
func cookieHandler(root, password string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if password == "" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPut {
			w.Header().Set("Allow", http.MethodPut)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !authorizedBearer(r, password) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 2<<20))
		if err != nil || len(data) == 0 {
			http.Error(w, "cookie file must be nonempty and at most 2 MiB", http.StatusBadRequest)
			return
		}
		f, err := os.CreateTemp(root, ".cookies-*")
		if err != nil {
			http.Error(w, "could not save cookie file", http.StatusInternalServerError)
			return
		}
		defer os.Remove(f.Name())
		_, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil || os.Rename(f.Name(), filepath.Join(root, "cookies.txt")) != nil {
			http.Error(w, "could not save cookie file", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNoContent)
	}
}
