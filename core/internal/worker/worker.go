package worker

import (
	"context"
	"fmt"
	"io"
	"log"
	"strconv"
	"strings"
	"sync"
	"time"

	"device"
	"llama"
	"proc"
)

// Beacons are only a liveness signal once rpc-server is running, so they
// slow down to keep Wi-Fi airtime free for RPC traffic.
const (
	idleInterval = 2 * time.Second
	busyInterval = 10 * time.Second
)

// Config is everything a worker needs. The last group is what the CLI/GUI
// asks the worker's user; zero values mean "no limit" or "rpc-server default".
type Config struct {
	ID         string
	Name       string
	Cluster    string
	LlamaDir   string            // root of the llama.cpp builds, one folder per tag
	Backend    string            // user choice from llama.Backends, "" = pick from GPU drivers
	Bench      device.Benchmarks // cached at setup
	BuildBench bool              // also build llama-bench, to benchmark for the split
	HostAddr   string            // where beacons go, default "255.255.255.255:7701"
	RPCPort    int               // default 50052

	// User choices.
	MaxMem  uint64   // bytes offered to the pool (advertised; the host's planner enforces it)
	Devices []string // rpc-server --device, e.g. ["CUDA0"]
	Threads int      // rpc-server --threads
	Cache   bool     // rpc-server --cache
}

// Worker status, as sent in the beacon.
const (
	StatusIdle     = "idle"     // waiting for a host
	StatusBuilding = "building" // building the host's llama.cpp tag
	StatusBusy     = "busy"     // rpc-server is running
	StatusFailed   = "failed"   // build or rpc-server failed; Message.Reason says why
)

type Worker struct {
	cfg    Config
	beacon *Beacon
	info   device.Info // only touched by sendBeacons once it runs

	mu     sync.Mutex
	status string
	tag    string // llama.cpp tag built, "" = none yet
	binDir string // its build/bin, "" = none yet
	reason string // why it failed, sent with StatusFailed
}

// RunWorker sends beacons, waits for the host to allow it, builds the host's
// llama.cpp tag if it is not built yet, then runs rpc-server until it exits
// or ctx is cancelled.
func RunWorker(ctx context.Context, cfg Config) error {
	if cfg.HostAddr == "" {
		cfg.HostAddr = "255.255.255.255:7701"
	}
	if cfg.RPCPort == 0 {
		cfg.RPCPort = 50052
	}

	// Use the last build for the device probe. Without one, only the CPU is
	// reported until the host's tag is built.
	tag, binDir := llama.Current(cfg.LlamaDir), ""
	if last := (llama.Build{Root: cfg.LlamaDir, Tag: tag, Targets: llama.Targets(false, false)}); last.Ready() {
		binDir = last.BinDir()
	} else {
		tag = ""
	}
	info, err := device.GetInfo(ctx, binDir, "")
	if err != nil {
		return err
	}
	info.Bench = cfg.Bench

	b, err := NewBeacon(cfg.HostAddr)
	if err != nil {
		return err
	}
	w := &Worker{cfg: cfg, beacon: b, info: info, status: StatusIdle, tag: tag, binDir: binDir}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { <-ctx.Done(); b.Close() }() // also unblocks Receive

	go w.sendBeacons(ctx)

	allow, err := w.waitForHost(ctx)
	if err != nil {
		return err
	}
	if err := w.serve(ctx, allow); err != nil {
		if ctx.Err() == nil { // not a Ctrl-C
			w.reportFailure(err)
		}
		return err
	}
	return nil
}

// serve builds the host's tag if needed, then runs rpc-server.
func (w *Worker) serve(ctx context.Context, allow Message) error {
	cfg := w.cfg

	// Clone and build only if this tag is not built yet.
	w.setStatus(StatusBuilding)
	build := llama.Build{Root: cfg.LlamaDir, Tag: allow.LlamaTag, Backend: cfg.Backend, Targets: llama.Targets(false, cfg.BuildBench)}
	binDir, err := build.Ensure(ctx)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.tag, w.binDir, w.status = allow.LlamaTag, binDir, StatusBusy
	w.mu.Unlock()
	return w.runRPCServer(ctx, binDir)
}

// reportFailure tells the host why this worker stopped, so the host can log
// it and stop waiting. UDP can drop a datagram, so it is sent three times.
func (w *Worker) reportFailure(err error) {
	reason := err.Error()
	if len(reason) > 4000 { // keep it in one datagram
		reason = reason[:4000] + "…"
	}
	w.mu.Lock()
	w.status, w.reason = StatusFailed, reason
	w.mu.Unlock()
	for i := 0; i < 3; i++ {
		w.beacon.Send(w.infoMessage())
		time.Sleep(200 * time.Millisecond)
	}
}

func (w *Worker) setStatus(s string) {
	w.mu.Lock()
	w.status = s
	w.mu.Unlock()
}

func (w *Worker) state() (status, tag, binDir string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == "" {
		return StatusIdle, w.tag, w.binDir
	}
	return w.status, w.tag, w.binDir
}

func (w *Worker) sendBeacons(ctx context.Context) {
	for {
		// Re-probe free memory only while idle
		if status, _, binDir := w.state(); status == StatusIdle {
			if devs, err := device.ListDevices(ctx, binDir); err == nil {
				w.info.Devices = devs
			}
		}
		if err := w.beacon.Send(w.infoMessage()); err != nil && ctx.Err() == nil {
			log.Printf("beacon: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(w.interval()):
		}
	}
}

func (w *Worker) interval() time.Duration {
	if status, _, _ := w.state(); status == StatusBusy {
		return busyInterval
	}
	return idleInterval
}

func (w *Worker) infoMessage() Message {
	status, tag, _ := w.state()
	w.mu.Lock()
	reason := w.reason
	w.mu.Unlock()
	return Message{
		Reason:   reason,
		Type:     MsgInfo,
		Interval: int(w.interval().Seconds()),
		Cluster:  w.cfg.Cluster,
		ID:       w.cfg.ID,
		Name:     w.cfg.Name,
		LlamaTag: tag,
		RPCPort:  w.cfg.RPCPort,
		Status:   status,
		MaxMem:   w.cfg.MaxMem,
		Info:     &w.info,
	}
}

// waitForHost returns the MsgAllow (it carries the llama.cpp tag) or an
// error on MsgReject. Messages from other clusters are ignored.
func (w *Worker) waitForHost(ctx context.Context) (Message, error) {
	for {
		m, from, err := w.beacon.Receive()
		if err != nil {
			if ctx.Err() != nil {
				return Message{}, ctx.Err()
			}
			return Message{}, err
		}
		if m.Cluster != w.cfg.Cluster {
			continue
		}
		switch m.Type {
		case MsgAllow:
			if m.LlamaTag == "" {
				return Message{}, fmt.Errorf("host %s sent no llama.cpp tag", from.IP)
			}
			log.Printf("host %s allowed with llama.cpp %s", from.IP, m.LlamaTag)
			return m, nil
		case MsgReject:
			return Message{}, fmt.Errorf("host %s rejected: %s", from.IP, m.Reason)
		}
	}
}

// runRPCServer binds rpc-server to the LAN directly.
func (w *Worker) runRPCServer(ctx context.Context, binDir string) error {
	args := []string{"--host", "0.0.0.0", "--port", strconv.Itoa(w.cfg.RPCPort)}
	if len(w.cfg.Devices) > 0 {
		args = append(args, "--device", strings.Join(w.cfg.Devices, ","))
	}
	if w.cfg.Threads > 0 {
		args = append(args, "--threads", strconv.Itoa(w.cfg.Threads))
	}
	if w.cfg.Cache {
		args = append(args, "--cache")
	}
	cmd := proc.Command(ctx, llama.Bin(binDir, llama.RPCServer), args...)
	var tail proc.Tail
	out := io.MultiWriter(proc.Log, &tail)
	cmd.Stdout, cmd.Stderr = out, out
	return tail.Wrap(cmd.Run())
}
