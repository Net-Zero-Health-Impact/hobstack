package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShowRunning(t *testing.T) {
	hit := ""
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = r.Method + " " + r.URL.Path + " " + r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ok.Close()
	if !showRunning(strings.TrimPrefix(ok.URL, "http://")) {
		t.Fatal("204: want true")
	}
	if hit != "POST /api/app/show application/json" {
		t.Fatalf("request: %q", hit)
	}

	old := httptest.NewServer(http.NotFoundHandler()) // an old HobStack, without /api/app/show
	defer old.Close()
	if showRunning(strings.TrimPrefix(old.URL, "http://")) {
		t.Fatal("404: want false")
	}

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().String()
	ln.Close()
	if showRunning(addr) {
		t.Fatal("port closed: want false")
	}
}

func TestRestartArgs(t *testing.T) {
	got := restartArgs([]string{"start", "--port", "7791", "--show-window"}, false)
	if strings.Join(got, " ") != "start --port 7791 --no-open" {
		t.Fatalf("without window: %v", got)
	}
	got = restartArgs([]string{"start", "-no-open"}, true)
	if strings.Join(got, " ") != "start -no-open --show-window" {
		t.Fatalf("with window: %v", got)
	}
	got = restartArgs([]string{"start", "-show-window", "--no-open"}, true)
	if strings.Join(got, " ") != "start --no-open --show-window" {
		t.Fatalf("only once: %v", got)
	}
}
