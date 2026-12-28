package host

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"cluster"
	"device"
	"llama"
	"worker"
)

// Config is everything the host needs.
type Config struct {
	Cluster    string // cluster name, workers with another name are ignored
	LlamaTag   string // pinned llama.cpp tag, sent to every worker; "" = llama.DefaultTag
	LlamaDir   string // root of the llama.cpp builds, one folder per tag
	Backend    string // user choice from llama.Backends, "" = pick from GPU drivers
	ModelsDir  string // where Selection.Model is looked up
	ListenAddr string // beacon port, default ":7701"
	ServerPort int    // llama-server port, default 8080
}

// Peer is a worker seen through its beacon.
type Peer struct {
	worker.Message              // last info beacon
	Addr           *net.UDPAddr // where the beacon came from, the host answers there
	LastSeen       time.Time
}

// Alive is false after 3 missed beacons.
func (p Peer) Alive(now time.Time) bool {
	interval := time.Duration(p.Interval) * time.Second
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return now.Sub(p.LastSeen) < 3*interval
}

// RPCAddr is the worker's rpc-server address, taken from the beacon's
// source IP and never from the payload.
func (p Peer) RPCAddr() string {
	return net.JoinHostPort(p.Addr.IP.String(), strconv.Itoa(p.RPCPort))
}

type Host struct {
	cfg    Config
	beacon *worker.Beacon

	mu      sync.Mutex
	peers   map[string]Peer
	cluster *cluster.Cluster
	tag     string // llama.cpp tag in use, "" = none yet
	binDir  string // its build/bin, set once it is built
}

// New binds the beacon port. Call Run to start receiving beacons.
func New(cfg Config) (*Host, error) {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":7701"
	}
	b, err := worker.ListenBeacon(cfg.ListenAddr)
	if err != nil {
		return nil, err
	}
	h := &Host{cfg: cfg, beacon: b, peers: map[string]Peer{}, tag: cfg.LlamaTag}
	if h.tag == "" {
		h.tag = llama.DefaultTag
	}
	if build := (llama.Build{Root: cfg.LlamaDir, Tag: h.tag, Targets: llama.Targets(true, false)}); build.Ready() {
		h.binDir = build.BinDir()
	}
	return h, nil
}

// Status is the host's own state.
type Status struct {
	Cluster  string   `json:"cluster"`
	LlamaTag string   `json:"llama_tag"` // "" until a tag is chosen or built
	Built    bool     `json:"built"`
	Backend  string   `json:"backend"`  // configured choice, "" = from GPU drivers
	Backends []string `json:"backends"` // the choices
}

func (h *Host) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Status{
		Cluster:  h.cfg.Cluster,
		LlamaTag: h.tag,
		Built:    h.binDir != "",
		Backend:  h.cfg.Backend,
		Backends: llama.Backends,
	}
}

// Built reports whether the host's llama.cpp tag is built.
func (h *Host) Built() bool { return h.Status().Built }

// BuildLlama clones and builds a tag and makes it the one sent to workers.
// tag "" means llama.DefaultTag; backend "" means the configured
// one. bench also builds llama-bench. The host builds only llama-server;
// a tag already built is not cloned or built again.
func (h *Host) BuildLlama(ctx context.Context, tag, backend string, bench bool) error {
	if c := h.Cluster(); c != nil {
		if st, _ := c.State(); st == cluster.StateStarting || st == cluster.StateRunning {
			return errors.New("a cluster is running, stop it first")
		}
	}
	if tag == "" {
		tag = llama.DefaultTag
	}
	if backend == "" {
		backend = h.cfg.Backend
	}
	bin, err := llama.Build{Root: h.cfg.LlamaDir, Tag: tag, Backend: backend, Targets: llama.Targets(true, bench)}.Ensure(ctx)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.tag, h.binDir = tag, bin
	h.mu.Unlock()
	return nil
}

// Model is a GGUF file in ModelsDir.
type Model struct {
	Name string `json:"name"` // file name, what Selection.Model takes
	Size int64  `json:"size"` // bytes
}

// Models lists the GGUF files in ModelsDir.
func (h *Host) Models() ([]Model, error) {
	entries, err := os.ReadDir(h.cfg.ModelsDir)
	if err != nil {
		return nil, err
	}
	var list []Model
	for _, e := range entries {
		if !strings.HasSuffix(strings.ToLower(e.Name()), ".gguf") {
			continue
		}
		// os.Stat follows symlinks, so a linked model shows its real size.
		if info, err := os.Stat(filepath.Join(h.cfg.ModelsDir, e.Name())); err == nil && info.Mode().IsRegular() {
			list = append(list, Model{Name: e.Name(), Size: info.Size()})
		}
	}
	return list, nil
}

// Run receives beacons until ctx ends
func (h *Host) Run(ctx context.Context) error {
	go func() { <-ctx.Done(); h.beacon.Close() }()
	for {
		m, from, err := h.beacon.Receive()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		if m.Type != worker.MsgInfo || m.Cluster != h.cfg.Cluster || m.ID == "" {
			continue
		}
		h.mu.Lock()
		old, seen := h.peers[m.ID]
		h.peers[m.ID] = Peer{Message: m, Addr: from, LastSeen: time.Now()}
		h.mu.Unlock()
		if m.Status == worker.StatusFailed && (!seen || old.Status != worker.StatusFailed) {
			log.Printf("worker %s (%s, %s) failed:\n%s", m.Name, m.ID, from.IP, m.Reason)
		}
	}
}

// Workers lists the live workers, sorted by name.
func (h *Host) Workers() []Peer {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	var list []Peer
	for id, p := range h.peers {
		if !p.Alive(now) {
			delete(h.peers, id)
			continue
		}
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// CreateCluster plans a cluster from the chosen workers (steps 2 and 3).
// It replaces a cluster that is not running. Workers do not need the host's
// tag yet: they build it when StartCluster allows them.
func (h *Host) CreateCluster(ctx context.Context, sel cluster.Selection) (*cluster.Cluster, error) {
	if !h.Built() {
		return nil, errors.New("llama.cpp is not built on the host, build it first")
	}
	if sel.Model == "" || filepath.Base(sel.Model) != sel.Model {
		return nil, fmt.Errorf("model must be a file name in the models folder, got %q", sel.Model)
	}
	if c := h.Cluster(); c != nil {
		if st, _ := c.State(); st == cluster.StateStarting || st == cluster.StateRunning {
			return nil, errors.New("a cluster is already running, stop it first")
		}
	}

	h.mu.Lock()
	now := time.Now()
	var members []cluster.Member
	for _, id := range sel.WorkerIDs {
		p, ok := h.peers[id]
		var err error
		switch {
		case !ok || !p.Alive(now):
			err = fmt.Errorf("worker %s is not available", id)
		case p.Status != worker.StatusIdle:
			err = fmt.Errorf("worker %s is %s", p.Name, p.Status)
		case p.Info == nil:
			err = fmt.Errorf("worker %s sent no device info", p.Name)
		}
		if err != nil {
			h.mu.Unlock()
			return nil, err
		}
		members = append(members, cluster.Member{ID: p.ID, Name: p.Name, Addr: p.RPCAddr(), MaxMem: p.MaxMem, Info: *p.Info})
	}
	binDir := h.binDir
	h.mu.Unlock()

	local, err := device.ListDevices(ctx, binDir)
	if err != nil {
		return nil, err
	}
	c, err := cluster.New(cluster.Config{
		Name:      h.cfg.Cluster,
		BinDir:    binDir,
		ModelPath: filepath.Join(h.cfg.ModelsDir, sel.Model),
		Port:      h.cfg.ServerPort,
	}, sel, members, local)
	if err != nil {
		return nil, err
	}
	h.mu.Lock()
	h.cluster = c
	h.mu.Unlock()
	return c, nil
}

// Cluster is the last created cluster, or nil.
func (h *Host) Cluster() *cluster.Cluster {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cluster
}

// StartCluster allows the workers, waits for their rpc-servers, then starts
// llama-server (steps 4 to 6). Give ctx a long timeout: a worker that does not
// have the tag yet clones and builds it first, and loading a big model over
// Wi-Fi takes minutes too.
func (h *Host) StartCluster(ctx context.Context) error {
	c := h.Cluster()
	if c == nil {
		return errors.New("no cluster, create one first")
	}
	if err := h.startWorkers(ctx, c.Members); err != nil {
		return err
	}
	return c.Start(ctx)
}

// startWorkers sends "allow" with the host's tag until each rpc-server
// accepts a TCP connection. UDP can drop a datagram, so "allow" is repeated
// every second; a worker that is already building ignores the repeats.
func (h *Host) startWorkers(ctx context.Context, members []cluster.Member) error {
	tag := h.Status().LlamaTag
	pending := map[string]cluster.Member{}
	for _, m := range members {
		pending[m.ID] = m
	}
	for len(pending) > 0 {
		for id, m := range pending {
			h.mu.Lock()
			p, ok := h.peers[id]
			h.mu.Unlock()
			if ok && p.Status == worker.StatusFailed {
				return fmt.Errorf("worker %s failed:\n%s", p.Name, p.Reason)
			}
			if ok {
				h.beacon.SendTo(worker.Message{Type: worker.MsgAllow, Cluster: h.cfg.Cluster, LlamaTag: tag}, p.Addr)
			}
			if conn, err := net.DialTimeout("tcp", m.Addr, time.Second); err == nil {
				conn.Close()
				delete(pending, id)
			}
		}
		if len(pending) == 0 {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("waiting for %d worker(s) to start rpc-server: %w", len(pending), ctx.Err())
		case <-time.After(time.Second):
		}
	}
	return nil
}

// StopCluster stops llama-server. Workers keep their rpc-server running.
func (h *Host) StopCluster() error {
	if c := h.Cluster(); c != nil {
		return c.Stop()
	}
	return nil
}

// Close stops the cluster and frees the beacon port.
func (h *Host) Close() error {
	h.StopCluster()
	return h.beacon.Close()
}
