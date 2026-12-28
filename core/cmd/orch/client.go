package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"api"
	"cluster"
	"host"
	"llama"
)

// client calls the daemon's HTTP API.
type client struct{ base string }

// do sends body as JSON (nil = none) and decodes the reply into out (nil = ignore).
func (c client) do(ctx context.Context, method, path string, body, out any) error {
	var buf bytes.Buffer
	if body != nil {
		json.NewEncoder(&buf).Encode(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, &buf)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the daemon at %s (is \"orch daemon\" running?)", c.base)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		var e struct {
			Error struct{ Message string } `json:"error"`
		}
		json.NewDecoder(res.Body).Decode(&e)
		if e.Error.Message == "" {
			e.Error.Message = res.Status
		}
		return errors.New(e.Error.Message)
	}
	if out != nil && res.StatusCode != http.StatusNoContent {
		return json.NewDecoder(res.Body).Decode(out)
	}
	return nil
}

func runClient(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	base := os.Getenv("ORCH_API")
	if base == "" {
		base = "http://127.0.0.1:7700"
	}
	fs.StringVar(&base, "api", base, "daemon API URL")

	switch cmd {
	case "build":
		tag := fs.String("tag", "", "llama.cpp tag (default: "+llama.DefaultTag+")")
		backend := fs.String("backend", "", "cpu | cuda | vulkan | metal (default: configured, else from GPU drivers)")
		bench := fs.Bool("bench", false, "also build llama-bench, to benchmark for the split")
		fs.Parse(args)
		return build(ctx, client{base}, *tag, *backend, *bench)
	case "create":
		model := fs.String("model", "", "GGUF file name (see orch models)")
		workers := fs.String("workers", "", "worker IDs or names, comma separated")
		local := fs.Bool("local", false, "use the host's own GPU too")
		ctxSize := fs.Int("ctx", 0, "context size (0 = model default)")
		split := fs.String("split", "", "manual tensor split, one value per device")
		fs.Parse(args)
		sel := cluster.Selection{Model: *model, IncludeLocal: *local, CtxSize: *ctxSize, ExtraArgs: fs.Args()}
		return create(ctx, client{base}, sel, *workers, *split)
	}

	fs.Parse(args)
	c := client{base}
	switch cmd {
	case "status":
		return status(ctx, c)
	case "workers", "ls":
		return workers(ctx, c)
	case "models":
		return models(ctx, c)
	case "start":
		return start(ctx, c)
	case "stop":
		var v api.ClusterView
		if err := c.do(ctx, "POST", "/v1/cluster/stop", nil, &v); err != nil {
			return err
		}
		fmt.Println("cluster stopped")
		return nil
	case "cluster":
		var v api.ClusterView
		if err := c.do(ctx, "GET", "/v1/cluster", nil, &v); err != nil {
			return err
		}
		printCluster(v)
		return nil
	}
	return nil
}

func status(ctx context.Context, c client) error {
	var s api.StatusView
	if err := c.do(ctx, "GET", "/v1/status", nil, &s); err != nil {
		return err
	}
	tag, built, backend := or(s.LlamaTag, "none"), "no", or(s.Backend, "auto")
	if s.Built {
		built = "yes"
	}
	if s.Build.Running {
		built = "building…"
	}
	fmt.Printf("cluster:   %s\nllama.cpp: %s (built: %s)\nbackend:   %s (choices: %s)\n",
		s.Cluster, tag, built, backend, strings.Join(s.Backends, ", "))
	if s.Build.Error != "" {
		fmt.Printf("last build failed:\n%s\n", s.Build.Error)
	}
	return nil
}

// build starts the build and waits for it. The daemon prints the git and
// cmake output in its own terminal.
func build(ctx context.Context, c client, tag, backend string, bench bool) error {
	req := map[string]any{"tag": tag, "backend": backend, "bench": bench}
	if err := c.do(ctx, "POST", "/v1/llama/build", req, nil); err != nil {
		return err
	}
	fmt.Println("building llama.cpp (output is in the daemon's terminal)…")
	for {
		var s api.StatusView
		if err := c.do(ctx, "GET", "/v1/status", nil, &s); err != nil {
			return err
		}
		if !s.Build.Running {
			if s.Build.Error != "" {
				return errors.New("build failed:\n" + s.Build.Error)
			}
			fmt.Printf("llama.cpp %s is built\n", s.LlamaTag)
			return nil
		}
		if err := sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

func workers(ctx context.Context, c client) error {
	var list []api.WorkerView
	if err := c.do(ctx, "GET", "/v1/workers", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no workers visible (are they running \"orch worker\" with the same --cluster?)")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tNAME\tADDR\tSTATUS\tLLAMA.CPP\tOS/ARCH\tDEVICES")
	for _, p := range list {
		osArch, devs := "", ""
		if p.Info != nil {
			osArch = p.Info.OS + "/" + p.Info.Arch
			var ds []string
			for _, d := range p.Info.Devices {
				ds = append(ds, fmt.Sprintf("%s %s free", d.Name, mib(d.MemFree)))
			}
			devs = strings.Join(ds, ", ")
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, p.Name, p.Addr, p.Status, or(p.LlamaTag, "-"), osArch, devs)
	}
	return w.Flush()
}

func models(ctx context.Context, c client) error {
	var list []host.Model
	if err := c.do(ctx, "GET", "/v1/models", nil, &list); err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Println("no GGUF files in the models folder")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "NAME\tSIZE")
	for _, m := range list {
		fmt.Fprintf(w, "%s\t%s\n", m.Name, mib(uint64(m.Size)))
	}
	return w.Flush()
}

func create(ctx context.Context, c client, sel cluster.Selection, workerList, split string) error {
	if workerList != "" {
		ids, err := resolveWorkers(ctx, c, strings.Split(workerList, ","))
		if err != nil {
			return err
		}
		sel.WorkerIDs = ids
	}
	if split != "" {
		for _, s := range strings.Split(split, ",") {
			v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
			if err != nil {
				return fmt.Errorf("--split: %w", err)
			}
			sel.TensorSplit = append(sel.TensorSplit, v)
		}
	}
	var v api.ClusterView
	if err := c.do(ctx, "POST", "/v1/cluster", sel, &v); err != nil {
		return err
	}
	printCluster(v)
	fmt.Println("\nrun \"orch start\" to start it")
	return nil
}

// resolveWorkers accepts worker IDs or names.
func resolveWorkers(ctx context.Context, c client, names []string) ([]string, error) {
	var list []api.WorkerView
	if err := c.do(ctx, "GET", "/v1/workers", nil, &list); err != nil {
		return nil, err
	}
	var ids []string
	for _, n := range names {
		n = strings.TrimSpace(n)
		id := ""
		for _, p := range list {
			if p.ID == n || p.Name == n {
				id = p.ID
				break
			}
		}
		if id == "" {
			return nil, fmt.Errorf("no visible worker %q (see orch workers)", n)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// start starts the cluster and waits until it serves. Ctrl-C stops waiting
// only; the cluster keeps starting.
func start(ctx context.Context, c client) error {
	if err := c.do(ctx, "POST", "/v1/cluster/start", nil, nil); err != nil {
		return err
	}
	fmt.Println("starting: workers build llama.cpp if needed, then the model loads…")
	last := ""
	for {
		var v api.ClusterView
		if err := c.do(ctx, "GET", "/v1/cluster", nil, &v); err != nil {
			return err
		}
		switch {
		case v.State == cluster.StateRunning:
			fmt.Printf("running: %s\n", v.URL)
			return nil
		case !v.Starting && v.Error != "":
			return errors.New("start failed: " + v.Error)
		case !v.Starting && v.State != cluster.StateStarting:
			return fmt.Errorf("cluster is %s", v.State)
		}
		if string(v.State) != last {
			last = string(v.State)
			fmt.Println("  state:", last)
		}
		if err := sleep(ctx, time.Second); err != nil {
			return err
		}
	}
}

func printCluster(v api.ClusterView) {
	fmt.Printf("state:  %s\nmodel:  %s\nopenai: %s\n", v.State, v.Selection.Model, v.URL)
	if v.Error != "" {
		fmt.Printf("error:  %s\n", v.Error)
	}
	names := map[string]string{"": "host"}
	for _, m := range v.Members {
		names[m.ID] = m.Name + " (" + m.Addr + ")"
	}
	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "#\tON\tDEVICE\tSPLIT")
	for i, d := range v.Devices {
		share := 0.0
		if i < len(v.TensorSplit) {
			share = v.TensorSplit[i]
		}
		fmt.Fprintf(w, "%d\t%s\t%s\t%.2f\n", i, names[d.Member], d.Name, share)
	}
	w.Flush()
}

func mib(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GiB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MiB", b>>20)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}
