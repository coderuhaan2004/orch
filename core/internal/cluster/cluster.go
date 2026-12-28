package cluster

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"device"
	"proc"
)

// State is where the cluster is in its life.
type State string

const (
	StateCreated  State = "created"  // planned, llama-server not started
	StateStarting State = "starting" // llama-server is loading the model
	StateRunning  State = "running"  // /health answers 200
	StateStopped  State = "stopped"  // stopped by Stop
	StateError    State = "error"    // failed to start, or llama-server exited by itself
)

// User's input through CLI/GUI
type Selection struct {
	Model        string    `json:"model"` // file name in models_dir
	WorkerIDs    []string  `json:"worker_ids"`
	IncludeLocal bool      `json:"include_local"` // use the host's own GPU too
	CtxSize      int       `json:"ctx_size"`
	TensorSplit  []float64 `json:"tensor_split,omitempty"` // manual override, one value per planned device
	ExtraArgs    []string  `json:"extra_args,omitempty"`   // passed through to llama-server
}

// Member is one worker taken into the cluster.
type Member struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Addr   string      `json:"addr"`    // rpc-server "ip:port"
	MaxMem uint64      `json:"max_mem"` // bytes offered to the pool, 0 = no limit
	Info   device.Info `json:"info"`
}

// Device is one entry of --tensor-split.
type Device struct {
	Member string `json:"member"` // member ID, "" for a device of the host
	Name   string `json:"name"`   // device name on its own machine, e.g. "CUDA0"
}

// Config is how the host runs llama-server. New fills Devices and TensorSplit.
type Config struct {
	Name        string    `json:"name"`         // cluster name, the same one the workers use
	BinDir      string    `json:"bin_dir"`      // llama.cpp build/bin
	ModelPath   string    `json:"model_path"`   // full path of Selection.Model
	Host        string    `json:"host"`         // llama-server --host, default 127.0.0.1
	Port        int       `json:"port"`         // llama-server --port, default 8080
	Devices     []Device  `json:"devices"`      // in llama-server device order
	TensorSplit []float64 `json:"tensor_split"` // one value per entry of Devices
}

// reserve is kept free on every device for buffers and the KV cache.
const reserve = 0.10

type Cluster struct {
	Config    Config    `json:"config"`
	Selection Selection `json:"selection"`
	Members   []Member  `json:"members"`

	mu    sync.Mutex
	state State
	err   error
	cmd   *exec.Cmd
	done  chan struct{} // closed when llama-server exits
}

// New splits the model over the devices and returns an error if it does not
// fit. members are in Selection.WorkerIDs order and local is the host's own
// device list (needed even when IncludeLocal is false, because llama-server
// sees the host's GPUs anyway and they must get a 0 in --tensor-split).
func New(cfg Config, sel Selection, members []Member, local []device.Device) (*Cluster, error) {
	if cfg.Host == "" {
		cfg.Host = "127.0.0.1" // default address
	}
	if cfg.Port == 0 {
		cfg.Port = 8080 // default port
	}
	if len(members) == 0 && !sel.IncludeLocal {
		return nil, errors.New("cluster has no devices: choose workers or include the host")
	}
	st, err := os.Stat(cfg.ModelPath)
	if err != nil {
		return nil, fmt.Errorf("model: %w", err)
	}
	cfg.Devices, cfg.TensorSplit, err = split(uint64(st.Size()), sel, members, local)
	if err != nil {
		return nil, err
	}
	return &Cluster{Config: cfg, Selection: sel, Members: members, state: StateCreated}, nil
}

// split shares the model by free memory (archi.md §7).
//
// Device order: llama.cpp puts RPC devices first, in --rpc order, then the
// local GPUs. The host's CPU is never a --tensor-split entry.
func split(modelSize uint64, sel Selection, members []Member, local []device.Device) ([]Device, []float64, error) {
	var devs []Device
	var usable []float64 // free memory minus the reserve, bytes
	for _, m := range members {
		var free uint64
		for _, d := range m.Info.Devices {
			free += d.MemFree
		}
		// Honour the memory the worker's user offered.
		scale := 1.0
		if m.MaxMem > 0 && free > m.MaxMem {
			scale = float64(m.MaxMem) / float64(free)
		}
		for _, d := range m.Info.Devices {
			devs = append(devs, Device{Member: m.ID, Name: d.Name})
			usable = append(usable, float64(d.MemFree)*scale*(1-reserve))
		}
	}
	for _, d := range local {
		if d.Name == "CPU" {
			continue
		}
		u := 0.0
		if sel.IncludeLocal {
			u = float64(d.MemFree) * (1 - reserve)
		}
		devs = append(devs, Device{Name: d.Name})
		usable = append(usable, u)
	}
	if len(devs) == 0 {
		return nil, nil, errors.New("no usable devices")
	}

	// Shares: manual override, or proportional to usable memory.
	shares := usable
	if sel.TensorSplit != nil {
		if len(sel.TensorSplit) != len(devs) {
			return nil, nil, fmt.Errorf("tensor_split has %d values, the cluster has %d devices", len(sel.TensorSplit), len(devs))
		}
		shares = sel.TensorSplit
	}
	var total float64
	for _, s := range shares {
		total += s
	}
	if total == 0 {
		return nil, nil, errors.New("devices have no free memory")
	}

	ts := make([]float64, len(devs))
	for i, d := range devs {
		share := shares[i] / total
		if need := share * float64(modelSize); need > usable[i] {
			return nil, nil, fmt.Errorf("model does not fit: %s needs %d MiB but has %d MiB",
				d.Name, uint64(need)/device.MiB, uint64(usable[i])/device.MiB)
		}
		ts[i] = float64(int(share*100+0.5)) / 100
	}
	return devs, ts, nil
}

func args(cfg Config, sel Selection, members []Member) []string {
	a := []string{"-m", cfg.ModelPath, "--host", cfg.Host, "--port", strconv.Itoa(cfg.Port), "-ngl", "999"}

	/*
		--rpc 192.168.1.10:50052,192.168.1.11:50052
	*/
	if len(members) > 0 {
		addrs := make([]string, len(members))
		for i, m := range members {
			addrs[i] = m.Addr
		}
		a = append(a, "--rpc", strings.Join(addrs, ","))
	}
	if dev := deviceList(cfg.Devices, members); dev != "" {
		a = append(a, "--device", dev)
	}
	if len(cfg.TensorSplit) > 0 {
		vals := make([]string, len(cfg.TensorSplit))
		for i, v := range cfg.TensorSplit {
			vals[i] = strconv.FormatFloat(v, 'f', -1, 64)
		}
		a = append(a, "--tensor-split", strings.Join(vals, ","))
	}
	if sel.CtxSize > 0 {
		a = append(a, "--ctx-size", strconv.Itoa(sel.CtxSize))
	}
	return append(a, sel.ExtraArgs...)
}

// deviceList names cfg.Devices for llama-server --device, in the same order
// as the tensor split. Without it llama.cpp leaves out the host's integrated
// GPU whenever another device exists, and an RPC server counts as one.
// A worker is one device, "RPC[<addr>]"; "" if a worker has several.
func deviceList(devs []Device, members []Member) string {
	addr := map[string]string{}
	for _, m := range members {
		addr[m.ID] = m.Addr
	}
	seen := map[string]bool{}
	var names []string
	for _, d := range devs {
		if d.Member == "" {
			names = append(names, d.Name)
			continue
		}
		if seen[d.Member] {
			return ""
		}
		seen[d.Member] = true
		names = append(names, "RPC["+addr[d.Member]+"]")
	}
	return strings.Join(names, ",")
}

// State returns the current state and, for StateError, why.
func (c *Cluster) State() (State, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state, c.err
}

// URL is the OpenAI-compatible base URL that chat and agents use.
func (c *Cluster) URL() string {
	return fmt.Sprintf("http://%s:%d/v1", c.Config.Host, c.Config.Port)
}

// Start launches llama-server and blocks until it serves (/health is 200),
// it exits, or ctx ends. The workers' rpc-servers must already be up.
func (c *Cluster) Start(ctx context.Context) error {
	c.mu.Lock()
	if c.state == StateStarting || c.state == StateRunning {
		c.mu.Unlock()
		return errors.New("cluster is already started")
	}
	cmd := proc.Command(context.Background(), filepath.Join(c.Config.BinDir, "llama-server"), args(c.Config, c.Selection, c.Members)...)
	cmd.Stdout = proc.Log
	if err := cmd.Start(); err != nil {
		c.state, c.err = StateError, err
		c.mu.Unlock()
		return err
	}
	c.cmd, c.done = cmd, make(chan struct{})
	c.state, c.err = StateStarting, nil
	c.mu.Unlock()

	go func() {
		err := cmd.Wait()
		c.mu.Lock()
		if c.state != StateStopped {
			c.state, c.err = StateError, fmt.Errorf("llama-server exited: %v", err)
		}
		c.mu.Unlock()
		close(c.done)
	}()

	health := fmt.Sprintf("http://%s:%d/health", c.Config.Host, c.Config.Port)
	for {
		if res, err := http.Get(health); err == nil {
			res.Body.Close()
			if res.StatusCode == http.StatusOK { // 503 while the model loads
				c.mu.Lock()
				c.state = StateRunning
				c.mu.Unlock()
				return nil
			}
		}
		select {
		case <-c.done:
			_, err := c.State()
			return err
		case <-ctx.Done():
			c.Stop()
			c.mu.Lock()
			c.state, c.err = StateError, ctx.Err()
			c.mu.Unlock()
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Stop asks llama-server to exit and kills it after 10 s.
func (c *Cluster) Stop() error {
	c.mu.Lock()
	cmd, done := c.cmd, c.done
	if cmd == nil {
		c.mu.Unlock()
		return nil
	}
	c.state, c.err = StateStopped, nil
	c.mu.Unlock()

	if err := cmd.Process.Signal(os.Interrupt); err != nil { // Windows has no SIGINT
		cmd.Process.Kill()
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		cmd.Process.Kill()
		<-done
	}
	return nil
}
