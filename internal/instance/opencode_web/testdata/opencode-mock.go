//go:build ignore

// opencode-mock is a tiny drop-in binary that emulates `opencode
// serve --hostname 127.0.0.1 --port 0` just enough for
// integration tests. It prints the readiness line that
// opencode_web.pumpAndWatch scans for and answers the health
// endpoints per mode.
//
// Modes (env OPENCODE_MOCK_MODE, default "v1"):
//
//	v1: readiness "opencode server listening on http://host:port",
//	    --version → 1.18.16,
//	    GET /global/health → 200 application/json (the v1 health endpoint),
//	    GET /api/info → 404 (endpoint does not exist on v1).
//	v2: readiness "server listening on http://host:port" (real 2.2.7
//	    form, no `opencode ` prefix),
//	    --version → 2.2.7,
//	    GET /api/info → 200 application/json (the v2 health endpoint),
//	    everything else — including /global/health — answers 200
//	    text/html, emulating the SPA HTML fallback of issue #159.
//
// OPENCODE_MOCK_REQLOG: when set, every request to /api/info or
// /global/health appends its path (one per line) to that file so tests
// can observe which endpoint the health loop actually hit.
//
// Usage:
//
//	go build -o /path/to/mock-opencode internal/instance/opencode_web/testdata/opencode-mock.go
//	export PATH=$PATH:/path/to/
//
// The test picks it up by overriding the binary in PATH.
package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
)

func mockMode() string {
	if os.Getenv("OPENCODE_MOCK_MODE") == "v2" {
		return "v2"
	}
	return "v1"
}

// logHit appends the request path to OPENCODE_MOCK_REQLOG when set, for
// the two health endpoints only (keeps the log free of test noise).
func logHit(path string) {
	p := os.Getenv("OPENCODE_MOCK_REQLOG")
	if p == "" {
		return
	}
	if path != "/api/info" && path != "/global/health" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(path + "\n")
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "serve" {
		serve()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		if mockMode() == "v2" {
			fmt.Println("opencode v2.2.7")
		} else {
			fmt.Println("opencode v1.18.16")
		}
		return
	}
	fmt.Println("mock opencode: use 'serve' subcommand")
	os.Exit(1)
}

func serve() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	addr := listener.Addr().String()
	host, port, _ := net.SplitHostPort(addr)

	// This is the line opencode_web.pumpAndWatch scans for. v2.2.7
	// prints the line without the `opencode ` prefix (issue #159).
	if mockMode() == "v2" {
		fmt.Printf("server listening on http://%s:%s\n", host, port)
	} else {
		fmt.Printf("opencode server listening on http://%s:%s\n", host, port)
	}

	mux := http.NewServeMux()
	if mockMode() == "v2" {
		mux.HandleFunc("/api/info", func(w http.ResponseWriter, r *http.Request) {
			logHit(r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"name":"opencode-mock","version":"2.2.7"}`))
		})
		// Everything else — /global/health included — is the SPA HTML
		// fallback a real v2 server answers (issue #159).
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			logHit(r.URL.Path)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte("<!DOCTYPE html><html><head></head><body>SPA fallback</body></html>"))
		})
	} else {
		mux.HandleFunc("/global/health", func(w http.ResponseWriter, r *http.Request) {
			logHit(r.URL.Path)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		})
		// Catch-all: log the hit first (so an illegal /api/info probe on
		// v1 leaves a reqlog line the integration tests can observe), then
		// answer a plain 404 — the endpoint genuinely does not exist on
		// v1. The two registered behaviours above are untouched.
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			logHit(r.URL.Path)
			http.NotFound(w, r)
		})
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)

	go func() {
		_ = http.Serve(listener, mux)
	}()

	<-sig
	listener.Close()
}
