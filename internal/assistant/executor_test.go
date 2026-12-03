package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSidecarExecutorStreamsOutput(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "k8sexec")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "exec.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/execute" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var request map[string]any
		_ = json.NewDecoder(r.Body).Decode(&request)
		if fmt.Sprint(request["argv"]) != "[kubectl get pods]" {
			t.Errorf("argv = %v", request["argv"])
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		fmt.Fprintln(w, `{"type":"stdout","data":"NAME READY"}`)
		fmt.Fprintln(w, `{"type":"stderr","data":"warning"}`)
		fmt.Fprintln(w, `{"type":"exit","exit_code":0}`)
	})}
	go server.Serve(listener)
	defer server.Close()

	var events []ExecEvent
	result, err := NewSidecarExecutor(socket).Execute(context.Background(), ExecRequest{
		Argv: []string{"kubectl", "get", "pods"}, Kubeconfig: []byte("apiVersion: v1"),
		Timeout: time.Minute, IdleTimeout: 5 * time.Minute,
	}, func(event ExecEvent) { events = append(events, event) })
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.ExitCode != 0 || len(events) != 3 || string(events[0].Data) != "NAME READY" {
		t.Fatalf("result = %+v, events = %+v", result, events)
	}
}

func TestSidecarExecutorReturnsStderrTail(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "k8sexec")
	if err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "exec.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `{"type":"stderr","data":"Error from server (Forbidden): pods is forbidden"}`)
		fmt.Fprintln(w, `{"type":"exit","exit_code":1}`)
	})}
	go server.Serve(listener)
	defer server.Close()

	result, err := NewSidecarExecutor(socket).Execute(context.Background(), ExecRequest{
		Argv: []string{"kubectl", "get", "pods"}, Kubeconfig: []byte("x"),
	}, func(ExecEvent) {})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.ExitCode != 1 || result.StderrTail == "" {
		t.Fatalf("result = %+v", result)
	}
}
