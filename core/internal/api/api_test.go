package api

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"cluster"
	"device"
	"host"
	"worker"
)

// fake is an Engine with no network, llama.cpp or llama-server.
type fake struct {
	mu       sync.Mutex
	dir      string
	c        *cluster.Cluster
	release  chan struct{} // BuildLlama blocks until closed
	startCtx context.Context
}

func (f *fake) Status() host.Status {
	return host.Status{Cluster: "home", LlamaTag: "b13719", Built: true}
}
func (f *fake) BuildLlama(ctx context.Context, tag, backend string, bench bool) error {
	<-f.release
	return nil
}
func (f *fake) Workers() []host.Peer {
	return []host.Peer{{
		Message: worker.Message{ID: "w1", Name: "pc", RPCPort: 50052, Status: "idle",
			Info: &device.Info{Devices: []device.Device{{Name: "CUDA0", MemFree: 8 << 30}}}},
		Addr: &net.UDPAddr{IP: net.IPv4(192, 168, 1, 23)},
	}}
}
func (f *fake) Models() ([]host.Model, error) { return []host.Model{{Name: "m.gguf", Size: 4}}, nil }
func (f *fake) CreateCluster(ctx context.Context, sel cluster.Selection) (*cluster.Cluster, error) {
	m := cluster.Member{ID: "w1", Name: "pc", Addr: "192.168.1.23:50052",
		Info: device.Info{Devices: []device.Device{{Name: "CUDA0", MemFree: 8 << 30}}}}
	c, err := cluster.New(cluster.Config{ModelPath: filepath.Join(f.dir, sel.Model)}, sel, []cluster.Member{m}, nil)
	if err == nil {
		f.mu.Lock()
		f.c = c
		f.mu.Unlock()
	}
	return c, err
}
func (f *fake) Cluster() *cluster.Cluster {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.c
}
func (f *fake) StartCluster(ctx context.Context) error { <-ctx.Done(); return ctx.Err() } // a worker that never comes up
func (f *fake) StopCluster() error                     { return nil }

func call(t *testing.T, s http.Handler, method, path, body string, wantCode int, out any) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != wantCode {
		t.Fatalf("%s %s: code %d, want %d: %s", method, path, rec.Code, wantCode, rec.Body)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out")
		}
	}
}

func TestFlow(t *testing.T) {
	f := &fake{dir: t.TempDir(), release: make(chan struct{})}
	os.WriteFile(filepath.Join(f.dir, "m.gguf"), make([]byte, 1024), 0o644)
	s := New(f)
	defer s.Close()

	// Build runs in the background; a second build is refused meanwhile.
	call(t, s, "POST", "/v1/llama/build", "", http.StatusAccepted, nil)
	call(t, s, "POST", "/v1/llama/build", `{"tag":"b1"}`, http.StatusConflict, nil)
	var st StatusView
	call(t, s, "GET", "/v1/status", "", http.StatusOK, &st)
	if !st.Build.Running || st.LlamaTag != "b13719" {
		t.Errorf("status = %+v", st)
	}
	close(f.release)
	waitFor(t, func() bool { return !s.build.get().Running })

	var ws []WorkerView
	call(t, s, "GET", "/v1/workers", "", http.StatusOK, &ws)
	if len(ws) != 1 || ws[0].Addr != "192.168.1.23:50052" {
		t.Errorf("workers = %+v", ws)
	}

	call(t, s, "GET", "/v1/cluster", "", http.StatusNotFound, nil)
	call(t, s, "POST", "/v1/cluster", `{"model":`, http.StatusBadRequest, nil)
	call(t, s, "POST", "/v1/cluster", `{"model":"missing.gguf","worker_ids":["w1"]}`, http.StatusBadRequest, nil)

	var cv ClusterView
	call(t, s, "POST", "/v1/cluster", `{"model":"m.gguf","worker_ids":["w1"]}`, http.StatusCreated, &cv)
	if cv.State != cluster.StateCreated || len(cv.TensorSplit) != 1 || cv.Devices[0].Member != "w1" {
		t.Errorf("cluster = %+v", cv)
	}

	// Start waits in the background until stop cancels it.
	call(t, s, "POST", "/v1/cluster/start", "", http.StatusAccepted, &cv)
	if !cv.Starting {
		t.Error("expected starting")
	}
	call(t, s, "POST", "/v1/cluster/start", "", http.StatusConflict, nil)
	call(t, s, "POST", "/v1/cluster", `{"model":"m.gguf"}`, http.StatusConflict, nil)
	call(t, s, "POST", "/v1/cluster/stop", "", http.StatusOK, nil)
	waitFor(t, func() bool { return !s.start.get().Running })

	call(t, s, "GET", "/v1/models", "", http.StatusOK, nil)
	call(t, s, "DELETE", "/v1/cluster", "", http.StatusMethodNotAllowed, nil)
}
