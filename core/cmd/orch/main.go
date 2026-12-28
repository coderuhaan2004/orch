// Command orch is the CLI. "daemon" and "worker" run the engine; every other
// command is a client of the daemon's HTTP API.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"

	"api"
	"host"
	"llama"
	"proc"
	"worker"
)

// version is set by build.sh.
var version = "dev"

const usage = `orch: pool nearby devices into one llama.cpp cluster.

Engine:
  orch daemon     run the host: discovery and the HTTP API
  orch worker     offer this device's compute to a host

Client (talks to the daemon):
  orch status                       host state and llama.cpp build
  orch build [--tag T] [--backend B] [--bench]
                                    build llama-server (default: llama.cpp b6613)
  orch workers                      list the workers that are visible
  orch models                       list the GGUF files
  orch create --model M --workers a,b [--local] [--ctx N] [--split x,y] [-- llama-server args]
  orch start                        start the cluster and wait until it serves
  orch stop                         stop the cluster
  orch cluster                      show the cluster
  orch version

Run "orch <command> -h" for its flags. Client commands use --api or $ORCH_API
(default http://127.0.0.1:7700).
`

func main() {
	log.SetFlags(0)
	os.Args = fixArgs(os.Args)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cmd, args := os.Args[1], os.Args[2:]
	var err error
	switch cmd {
	case "daemon":
		err = runDaemon(ctx, args)
	case "worker":
		err = runWorker(ctx, args)
	case "status", "build", "workers", "ls", "models", "create", "start", "stop", "cluster":
		err = runClient(ctx, cmd, args)
	case "help", "-h", "--help":
		fmt.Print(usage)
	case "version", "--version":
		fmt.Println("orch", version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Fatal("orch: ", err)
	}
}

// fixArgs drops the program's own path when it shows up as the first
// argument. On Android 10+, Termux starts programs through the system loader
// ("/system/bin/linker64 /…/usr/bin/orch daemon"), and Go sees the loader's
// arguments unchanged. A command never contains "/", so a first argument
// that is a path to a file is that program path.
func fixArgs(args []string) []string {
	if len(args) > 1 && strings.Contains(args[1], "/") {
		if fi, err := os.Stat(args[1]); err == nil && fi.Mode().IsRegular() {
			return append([]string{args[1]}, args[2:]...)
		}
	}
	return args
}

func runDaemon(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	cfg := host.Config{}
	fs.StringVar(&cfg.Cluster, "cluster", "home", "cluster name, the same on every device")
	fs.StringVar(&cfg.LlamaTag, "tag", "", "llama.cpp tag (default: "+llama.DefaultTag+")")
	fs.StringVar(&cfg.LlamaDir, "llama-dir", filepath.Join(dataDir(), "llama.cpp"), "where llama.cpp is built")
	fs.StringVar(&cfg.Backend, "backend", "", `cpu | cuda | vulkan | metal ("" = from GPU drivers)`)
	fs.StringVar(&cfg.ModelsDir, "models", filepath.Join(home(), "models"), "folder with GGUF files")
	fs.StringVar(&cfg.ListenAddr, "discovery", ":7701", "UDP address for worker beacons")
	fs.IntVar(&cfg.ServerPort, "port", 8080, "llama-server port")
	listen := fs.String("listen", "127.0.0.1:7700", "HTTP API address")
	logDir := fs.String("log-dir", "logs", "folder for orch-daemon.log")
	fs.Parse(args)
	if err := openLog(*logDir, "orch-daemon.log"); err != nil {
		return err
	}

	h, err := host.New(cfg)
	if err != nil {
		return err
	}
	defer h.Close()
	s := api.New(h)
	defer s.Close()

	srv := &http.Server{Addr: *listen, Handler: s}
	go func() { <-ctx.Done(); srv.Close() }()
	go h.Run(ctx)
	log.Printf("orch daemon: cluster %q, API on http://%s", cfg.Cluster, *listen)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return ctx.Err()
}

func runWorker(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	cfg := worker.Config{}
	hostname, _ := os.Hostname()
	fs.StringVar(&cfg.Cluster, "cluster", "home", "cluster name, the same on every device")
	fs.StringVar(&cfg.Name, "name", hostname, "name shown to the host")
	fs.StringVar(&cfg.LlamaDir, "llama-dir", filepath.Join(dataDir(), "llama.cpp"), "where llama.cpp is built")
	fs.StringVar(&cfg.Backend, "backend", "", `cpu | cuda | vulkan | metal ("" = from GPU drivers)`)
	fs.BoolVar(&cfg.BuildBench, "bench", false, "also build llama-bench, to benchmark for the split")
	fs.StringVar(&cfg.HostAddr, "host", "255.255.255.255:7701", "where beacons go")
	fs.IntVar(&cfg.RPCPort, "rpc-port", 50052, "rpc-server port")
	maxMem := fs.Uint64("max-mem", 0, "MiB offered to the pool (0 = no limit)")
	devices := fs.String("devices", "", "rpc-server devices, e.g. CUDA0,CUDA1 (default all)")
	fs.IntVar(&cfg.Threads, "threads", 0, "rpc-server threads (0 = default)")
	fs.BoolVar(&cfg.Cache, "cache", true, "rpc-server local tensor cache")
	logDir := fs.String("log-dir", "logs", "folder for orch-worker.log")
	fs.Parse(args)
	if err := openLog(*logDir, "orch-worker.log"); err != nil {
		return err
	}

	cfg.MaxMem = *maxMem * 1024 * 1024
	if *devices != "" {
		cfg.Devices = strings.Split(*devices, ",")
	}
	id, err := workerID()
	if err != nil {
		return err
	}
	cfg.ID = id
	log.Printf("orch worker %s (%s): waiting for a host of cluster %q", cfg.Name, id, cfg.Cluster)
	return worker.RunWorker(ctx, cfg)
}

// openLog sends orch's own messages, and the output of every program it
// starts (git, cmake, rpc-server, llama-server), to the terminal and
// to <dir>/<name>. The file is appended to and stays open until exit.
func openLog(dir, name string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("log folder: %w", err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("log file: %w", err)
	}
	w := io.MultiWriter(os.Stderr, f)
	log.SetOutput(w)
	log.SetFlags(log.LstdFlags)
	proc.Log = w
	log.Printf("---- %s %s, logging to %s", filepath.Base(os.Args[0]), version, f.Name())
	return nil
}

// workerID is generated once and kept, so the host sees the same worker
// across restarts.
func workerID() (string, error) {
	path := filepath.Join(dataDir(), "id")
	if data, err := os.ReadFile(path); err == nil {
		return strings.TrimSpace(string(data)), nil
	}
	b := make([]byte, 3)
	rand.Read(b)
	id := "w-" + hex.EncodeToString(b)
	if err := os.MkdirAll(dataDir(), 0o755); err != nil {
		return "", err
	}
	return id, os.WriteFile(path, []byte(id+"\n"), 0o644)
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

// dataDir is ~/.local/share/orch, or %LocalAppData%\orch on Windows.
func dataDir() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LocalAppData"); d != "" {
			return filepath.Join(d, "orch")
		}
	}
	return filepath.Join(home(), ".local", "share", "orch")
}
