// Package api is the HTTP layer over the engine. The CLI and the VSCode
// extension use only these endpoints; nothing else of the engine is exposed.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"cluster"
	"device"
	"host"
)

// Engine is the part of the host the API needs. *host.Host implements it.
type Engine interface {
	Status() host.Status
	BuildLlama(ctx context.Context, tag, backend string, bench bool) error
	Workers() []host.Peer
	Models() ([]host.Model, error)
	CreateCluster(ctx context.Context, sel cluster.Selection) (*cluster.Cluster, error)
	Cluster() *cluster.Cluster
	StartCluster(ctx context.Context) error
	StopCluster() error
}

var _ Engine = (*host.Host)(nil)

// Server serves the API. Long work (building, starting the cluster) runs in
// the background: the request returns 202 and progress is read with GET.
type Server struct {
	engine Engine
	ctx    context.Context // cancelled by Close, ends background work
	cancel context.CancelFunc
	mux    *http.ServeMux

	build job
	start job
}

func New(engine Engine) *Server {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{engine: engine, ctx: ctx, cancel: cancel, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /v1/status", s.status)
	s.mux.HandleFunc("POST /v1/llama/build", s.buildLlama)
	s.mux.HandleFunc("GET /v1/workers", s.workers)
	s.mux.HandleFunc("GET /v1/models", s.models)
	s.mux.HandleFunc("GET /v1/cluster", s.getCluster)
	s.mux.HandleFunc("POST /v1/cluster", s.createCluster)
	s.mux.HandleFunc("POST /v1/cluster/start", s.startCluster)
	s.mux.HandleFunc("POST /v1/cluster/stop", s.stopCluster)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Close cancels any build or start still running.
func (s *Server) Close() { s.cancel() }

// ---- views: what the JSON looks like ----

// Job is the state of a background task.
type Job struct {
	Running bool   `json:"running"`
	Error   string `json:"error,omitempty"` // of the last run
}

type StatusView struct {
	host.Status
	Build Job `json:"build"`
}

type WorkerView struct {
	ID       string       `json:"id"`
	Name     string       `json:"name"`
	Addr     string       `json:"addr"`      // rpc-server address
	Status   string       `json:"status"`    // idle | building | busy
	LlamaTag string       `json:"llama_tag"` // "" = nothing built yet
	MaxMem   uint64       `json:"max_mem"`
	Info     *device.Info `json:"info"`
	LastSeen time.Time    `json:"last_seen"`
}

type MemberView struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Addr string `json:"addr"`
}

type ClusterView struct {
	State       cluster.State     `json:"state"`
	Error       string            `json:"error,omitempty"`
	Starting    bool              `json:"starting"` // start request still running (workers building, model loading)
	Selection   cluster.Selection `json:"selection"`
	Members     []MemberView      `json:"members"`
	Devices     []cluster.Device  `json:"devices"`      // llama-server device order
	TensorSplit []float64         `json:"tensor_split"` // same order as devices
	URL         string            `json:"openai_base_url"`
}

// ---- handlers ----

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, StatusView{Status: s.engine.Status(), Build: s.build.get()})
}

// POST /v1/llama/build {"tag": "", "backend": "", "bench": false}: "" = llama.DefaultTag / configured.
func (s *Server) buildLlama(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Tag     string `json:"tag"`
		Backend string `json:"backend"`
		Bench   bool   `json:"bench"` // also build llama-bench
	}
	if !readJSON(w, r, &req) {
		return
	}
	if !s.build.run(s.ctx, "llama.cpp build", func(ctx context.Context) error { return s.engine.BuildLlama(ctx, req.Tag, req.Backend, req.Bench) }) {
		writeError(w, http.StatusConflict, "busy", "a build is already running")
		return
	}
	writeJSON(w, http.StatusAccepted, s.build.get())
}

func (s *Server) workers(w http.ResponseWriter, r *http.Request) {
	list := []WorkerView{}
	for _, p := range s.engine.Workers() {
		list = append(list, WorkerView{
			ID: p.ID, Name: p.Name, Addr: p.RPCAddr(), Status: p.Status, LlamaTag: p.LlamaTag,
			MaxMem: p.MaxMem, Info: p.Info, LastSeen: p.LastSeen,
		})
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	list, err := s.engine.Models()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "models_dir", err.Error())
		return
	}
	if list == nil {
		list = []host.Model{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getCluster(w http.ResponseWriter, r *http.Request) {
	c := s.engine.Cluster()
	if c == nil {
		writeError(w, http.StatusNotFound, "no_cluster", "no cluster has been created")
		return
	}
	writeJSON(w, http.StatusOK, s.view(c))
}

// POST /v1/cluster with a cluster.Selection: plans the cluster, does not start it.
func (s *Server) createCluster(w http.ResponseWriter, r *http.Request) {
	var sel cluster.Selection
	if !readJSON(w, r, &sel) {
		return
	}
	if s.start.get().Running {
		writeError(w, http.StatusConflict, "busy", "the cluster is starting")
		return
	}
	c, err := s.engine.CreateCluster(r.Context(), sel)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cluster", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, s.view(c))
}

func (s *Server) startCluster(w http.ResponseWriter, r *http.Request) {
	c := s.engine.Cluster()
	if c == nil {
		writeError(w, http.StatusNotFound, "no_cluster", "create a cluster first")
		return
	}
	if st, _ := c.State(); st == cluster.StateStarting || st == cluster.StateRunning {
		writeError(w, http.StatusConflict, "busy", "the cluster is already "+string(st))
		return
	}
	if !s.start.run(s.ctx, "cluster start", s.engine.StartCluster) {
		writeError(w, http.StatusConflict, "busy", "the cluster is already starting")
		return
	}
	writeJSON(w, http.StatusAccepted, s.view(c))
}

// Stop also cancels a start that is still waiting for workers or the model.
func (s *Server) stopCluster(w http.ResponseWriter, r *http.Request) {
	s.start.stop()
	if err := s.engine.StopCluster(); err != nil {
		writeError(w, http.StatusInternalServerError, "stop_failed", err.Error())
		return
	}
	if c := s.engine.Cluster(); c != nil {
		writeJSON(w, http.StatusOK, s.view(c))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) view(c *cluster.Cluster) ClusterView {
	st, err := c.State()
	v := ClusterView{
		State: st, Selection: c.Selection, Devices: c.Config.Devices,
		TensorSplit: c.Config.TensorSplit, URL: c.URL(), Members: []MemberView{},
	}
	for _, m := range c.Members {
		v.Members = append(v.Members, MemberView{ID: m.ID, Name: m.Name, Addr: m.Addr})
	}
	start := s.start.get()
	v.Starting = start.Running
	switch {
	case err != nil:
		v.Error = err.Error()
	case !start.Running && start.Error != "":
		v.Error = start.Error // e.g. a worker never came up
	}
	return v
}

// ---- background jobs ----

type job struct {
	mu     sync.Mutex
	state  Job
	cancel context.CancelFunc
}

// run starts f in the background unless it is already running. A failure
// is logged under name.
func (j *job) run(parent context.Context, name string, f func(context.Context) error) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.state.Running {
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	j.state, j.cancel = Job{Running: true}, cancel
	go func() {
		err := f(ctx)
		cancel()
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("%s failed: %v", name, err)
		}
		j.mu.Lock()
		j.state = Job{}
		if err != nil {
			j.state.Error = err.Error()
		}
		j.mu.Unlock()
	}()
	return true
}

func (j *job) get() Job {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.state
}

func (j *job) stop() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
	}
}

// ---- JSON helpers ----

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(v)
	if err != nil && !errors.Is(err, io.EOF) { // an empty body means defaults
		writeError(w, http.StatusBadRequest, "bad_json", err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// Errors use the same form as device.Handler. They are logged, except
// "not found" and "busy", which clients get while polling.
func writeError(w http.ResponseWriter, status int, code, msg string) {
	if status != http.StatusNotFound && status != http.StatusConflict {
		log.Printf("api: %d %s: %s", status, code, msg)
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
