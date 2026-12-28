# Orch — Architecture

> Pool the GPUs, CPUs and RAM of nearby PCs and Android phones into one llama.cpp inference cluster, and use it from VSCode or any agent harness.

This document describes the components, interfaces, wire formats and main flows of Orch. The design is kept deliberately small: one Go binary, one local HTTP API, one UDP broadcast format, and as much reuse of llama.cpp as possible.

---

## 1. Overview

### 1.1 What Orch does

1. Builds a pinned version of llama.cpp on every device.
2. Runs llama.cpp's `rpc-server` on **workers** and announces them on the LAN.
3. Lets the **host** see the workers, pick some, compute a `--tensor-split`, and start `llama-server` across them.
4. Exposes the resulting **OpenAI-compatible endpoint**, which any agent harness can use.

### 1.2 What Orch reuses (and does not rebuild)

| Need | Reused component |
|---|---|
| Distributed tensor compute | llama.cpp `rpc-server` (GGML RPC backend) |
| Model loading, scheduling, HTTP inference | llama.cpp `llama-server` (OpenAI-compatible API) |
| Agent loop, codebase reading, edits | Existing harnesses: Continue, Cline, aider, opencode, … |
| Benchmarking | llama.cpp `llama-bench` |

### 1.3 Goals

- **Easy connection:** devices show up on their own, and the user ticks which ones to use.
- **Runs on PCs and phones:** Linux, macOS and Windows PCs, plus Android through Termux.
- **Vendor-neutral:** the Go core has no VSCode-specific logic. VSCode is one client of a plain HTTP API.
- **Simple:** a small number of components, each with one responsibility.

### 1.4 Non-goals for v1

- A custom agent or chat loop (existing harnesses do this).
- Encrypted transport (TLS). See [§11](#11-security).
- Syncing models to workers (only the host keeps model files).
- Supporting more than one host per worker at the same time.

---

## 2. System overview

```mermaid
flowchart LR
    subgraph HOST["Host PC"]
        direction TB
        VSC["VSCode extension (TypeScript)"]
        H["Agent harness<br/>(Continue / Cline / aider / ...)"]
        D["orch daemon (Go)<br/>HTTP API 127.0.0.1:7700"]
        LS["llama-server<br/>:8080 OpenAI API"]
        GGUF[("GGUF models")]
        VSC -- "REST + SSE" --> D
        D -- "spawn / supervise" --> LS
        LS --- GGUF
        H -- "/v1/chat/completions" --> LS
    end

    subgraph W1["Worker: PC (GPU)"]
        direction TB
        O1["orch worker"]
        P1["TCP proxy :50052"]
        R1["rpc-server 127.0.0.1:50053"]
        O1 --> P1 --> R1
    end

    subgraph W2["Worker: Android (Termux)"]
        direction TB
        O2["orch worker"]
        P2["TCP proxy :50052"]
        R2["rpc-server 127.0.0.1:50053"]
        O2 --> P2 --> R2
    end

    O1 -. "UDP beacon :7701" .-> D
    O2 -. "UDP beacon :7701" .-> D
    LS == "GGML RPC (TCP)" ==> P1
    LS == "GGML RPC (TCP / adb forward)" ==> P2
```

There are two **roles**. A single device can take both.

| Role | Does | Runs |
|---|---|---|
| **Host** | Takes the prompt from the harness, owns the model files, can add its own GPU to the pool | `orch daemon` → `llama-server` |
| **Worker** | Adds its compute to the pool | `orch worker` → TCP proxy → `rpc-server` |

The host's own GPU or CPU does **not** need an `rpc-server`. `llama-server` uses local devices directly alongside the RPC devices.

---

## 3. One binary, several commands

Everything ships as a single static Go binary named `orch`, built for linux, darwin and windows on amd64/arm64, and for android/arm64.

| Command | Purpose | Typical device |
|---|---|---|
| `orch setup` | Detect the backend, build the pinned llama.cpp, run the benchmark, write the config | All |
| `orch worker` | Headless worker: rpc-server, proxy and beacon. Runs in the foreground | Phones, headless PCs |
| `orch daemon` | Long-running local API used by VSCode and other tools. Can also switch worker mode on | Host PCs |
| `orch ls` | List the workers that have been discovered (calls the daemon API) | Host |
| `orch start --model X --workers a,b` | Plan and start the cluster from the CLI | Host |
| `orch stop` | Stop the cluster | Host |
| `orch adb` | Set up `adb forward` for USB phones and register them | Host |

The CLI helpers are thin wrappers around the HTTP API ([§5.2](#52-host-http-api)). Anything the CLI can do, VSCode or another harness can do the same way.

---

## 4. Go components

```
core/
  cmd/orch/            # CLI entry point (cobra or plain flag)
  internal/
    config/            # load and save config.toml
    device/            # device info + benchmark
    llama/             # build manager + process supervisor
    worker/            # rpc-server + TCP proxy + beacon sender
    discovery/         # beacon format, listener, registry, adb helper
    cluster/           # split planner + llama-server launcher
    api/               # HTTP handlers + SSE event bus
  pkg/client/          # Go client for the HTTP API (public)
  api/openapi.yaml     # source of truth for the HTTP API
```

Every package has **one job** and exposes a small interface, so each one can be tested on its own.

### 4.1 `config`

Loads `~/.config/orch/config.toml` (on Termux: `$PREFIX/../home/.config/orch/config.toml`). Each value can be overridden by a CLI flag or an `ORCH_*` environment variable.

```toml
name        = "ruhaan-laptop"      # display name in the worker list
cluster     = "home"               # beacons from other clusters are ignored
key         = "base64:..."         # shared HMAC key, generated by `orch setup`
llama_tag   = "b6xxx"              # pinned; written by setup, matches the orch release
llama_dir   = "~/.local/share/orch/llama.cpp"
models_dir  = "~/models"

[ports]
api        = 7700   # daemon HTTP API (loopback only)
discovery  = 7701   # UDP beacon
rpc_public = 50052  # TCP proxy (LAN)
rpc_local  = 50053  # rpc-server (loopback)
inference  = 8080   # llama-server

[worker]
allow_hosts = []    # optional CIDRs/IPs allowed to connect, e.g. ["192.168.1.10"]
cache       = true  # pass -c to rpc-server (local tensor cache)
```

### 4.2 `device`

Reports what a device has, in a way that does not depend on the platform. See `core/internal/device/device.md`.

- **Devices and memory:** runs the built `llama-server --list-devices` on the host, or on a worker `ggml-rpc-server --device <unknown>`, which prints the same list (plus the CPU, which Orch skips), and parses the output. llama.cpp lists every GPU backend device (CUDA, Vulkan, Metal) with its total and free memory, so Orch needs no vendor-specific code such as nvidia-smi. The list **leaves out the CPU**, so when no GPU is found, Orch adds a `CPU` device with the system RAM from `/proc/meminfo` (Linux and Android). This is the device `rpc-server` falls back to.
- **Benchmark score:** at setup, runs `llama-bench -m <ref> -p 128 -n 32 -r 2 -o json` on a small reference GGUF (the same one on every device) and records prompt-processing (`pp`) and generation (`tg`) tokens/s. The result is cached in the state file. `tg` is the main number for weighting layers, because with a layer split the slowest device sets the generation speed.

```go
type Device struct {
    Name     string `json:"name"`      // "CUDA0", "Vulkan0", "CPU"
    Desc     string `json:"desc"`      // "NVIDIA RTX 3060"
    MemTotal uint64 `json:"mem_total"` // bytes
    MemFree  uint64 `json:"mem_free"`  // bytes
}

type Benchmarks struct {
    PP float64 `json:"pp"` // prompt processing, tokens/s
    TG float64 `json:"tg"` // token generation, tokens/s
}

type Info struct {
    OS      string     `json:"os"`
    Arch    string     `json:"arch"`
    Devices []Device   `json:"devices"`
    Bench   Benchmarks `json:"bench"`
}

// Plain functions instead of a Prober interface. binDir is llama.cpp's build/bin.
func ListDevices(ctx context.Context, binDir string) ([]Device, error)                // cheap, before each beacon
func RunBenchmark(ctx context.Context, binDir, model string) (Benchmarks, error)      // expensive, at setup
func GetInfo(ctx context.Context, binDir, benchModel string) (Info, error)            // both; benchModel "" skips the bench

// API utils
func (i Info) TotalFree() uint64
func (i Info) Marshal() ([]byte, error)
func Unmarshal(data []byte) (Info, error)
func Handler(get func(ctx context.Context) (Info, error)) http.HandlerFunc          // GET → Info as JSON
```

The backend (`cuda`, `vulkan`, ...) is not part of `Info`. It is chosen at setup and kept in the config/state.

### 4.3 `llama`

Has two parts.

**Build manager.** Clones `llama_tag` and builds only the target each device needs: `ggml-rpc-server` on a worker (it links only ggml), `llama-server` on the host, plus `llama-bench` only when the user asks to benchmark (`--bench`). It uses:

```
cmake -B build -DGGML_RPC=ON -DLLAMA_CURL=OFF <backend flags>
  backend flags: -DGGML_CUDA=ON | -DGGML_VULKAN=ON | -DGGML_METAL=ON (default on macOS) | none (CPU)
```

The backend is detected automatically (nvcc → CUDA, Vulkan SDK → Vulkan, macOS → Metal, otherwise CPU) and can be overridden with `orch setup --backend`. Every device must run **the same tag**, because the GGML RPC protocol is not stable between versions.

**Process supervisor.** Starts, stops and watches child processes. It captures their logs (forwarded as SSE `log` events) and reports when one exits.

```go
type Proc interface {
    Wait() error
    Stop(ctx context.Context) error
}

type Supervisor interface {
    Start(ctx context.Context, name string, bin string, args []string) (Proc, error)
}
```

### 4.4 `worker`

Runs on each device that contributes compute.

1. Starts `rpc-server --host 127.0.0.1 --port 50053 [-c]`. It listens on loopback only, so it is never reachable directly from the LAN.
2. Starts a **TCP proxy** on `0.0.0.0:50052` that forwards to `127.0.0.1:50053`. The proxy is about 50 lines of Go (`net.Listen` + `io.Copy`) and does three things:
   - enforces `allow_hosts` when it is set,
   - allows **one client at a time** (a second connection is refused), and
   - tracks whether the worker is **`idle` or `busy`** so the beacon can report it.
3. Sends a beacon every 2 s ([§5.1](#51-discovery-beacon-udp)).

The proxy is what makes the security and busy-status features possible without changing llama.cpp.

### 4.5 `discovery`

- **Listener (host):** binds UDP `:7701` and reads with `conn.ReadFromUDP()`. The worker's address comes from `remoteAddr.IP`, never from the payload. The listener checks the HMAC, cluster name, timestamp and `llama_tag`, then updates the registry.
- **Registry:** an in-memory map of worker ID to worker. An entry expires after **3 missed beacons (about 6 s)**. Manual entries never expire, but they are health-checked with a TCP dial. The registry sends `worker.up`, `worker.updated` and `worker.down` events.
- **adb helper:** runs `adb devices`, then `adb forward tcp:<P> tcp:50052` for each phone, choosing a free local port P for each, and adds each phone as a manual worker at `127.0.0.1:<P>`.

```go
type Worker struct {
    ID       string    `json:"id"`        // stable, generated at setup
    Name     string    `json:"name"`
    Addr     string    `json:"addr"`      // "192.168.1.23:50052" or "127.0.0.1:51001"
    Source   string    `json:"source"`    // "lan" | "manual" | "usb"
    Backend  string    `json:"backend"`
    Devices  []device.Device   `json:"devices"`
    Bench    device.Benchmarks `json:"bench"`
    Status   string    `json:"status"`    // "idle" | "busy" | "unreachable"
    Compatible bool    `json:"compatible"`// llama_tag matches the host
    LastSeen time.Time `json:"last_seen"`
}

type Registry interface {
    List() []Worker
    Get(id string) (Worker, bool)
    AddManual(addr string) (Worker, error)
    Remove(id string) error
    Subscribe() (<-chan Event, func())
}
```

### 4.6 `cluster`

Turns a **selection** of workers into a running `llama-server`.

```go
type Selection struct {
    Model        string    `json:"model"`          // file name in models_dir
    WorkerIDs    []string  `json:"worker_ids"`
    IncludeLocal bool      `json:"include_local"`  // use the host's own GPU/CPU too
    CtxSize      int       `json:"ctx_size"`
    TensorSplit  []float64 `json:"tensor_split,omitempty"` // manual override
    ExtraArgs    []string  `json:"extra_args,omitempty"`   // passed through to llama-server
}

type Plan struct {
    Devices     []PlannedDevice `json:"devices"`      // in llama-server device order
    TensorSplit []float64       `json:"tensor_split"`
    Fits        bool            `json:"fits"`
    Warnings    []string        `json:"warnings"`
    Args        []string        `json:"args"`         // exact llama-server command line
}

type Planner interface {
    Plan(ctx context.Context, sel Selection) (Plan, error)
}

type Cluster interface {
    Start(ctx context.Context, sel Selection) (State, error)
    Stop(ctx context.Context) error
    State() State // stopped | starting | running | degraded | error
}
```

**Device order.** `--tensor-split` values are positional. The planner runs `llama-server --rpc <addrs> --list-devices` and reads the order llama.cpp itself reports, so each value lands on the intended device. If `IncludeLocal` is false, the launcher passes `--device` with only the RPC devices.

The splitting algorithm is described in [§7](#7-tensor-split-algorithm).

### 4.7 `api`

A plain `net/http` server bound to **127.0.0.1** only, so other machines cannot reach it. It has no business logic: each handler validates its input and calls `Registry`, `Cluster` or the worker controller. `api/openapi.yaml` is the contract. The Go client (`pkg/client`) and the TypeScript client in the extension are both written to match it.

---

## 5. Interfaces and wire formats

### 5.1 Discovery beacon (UDP)

Each worker broadcasts one JSON datagram every 2 s to `255.255.255.255:7701`, and also to each interface's subnet broadcast address.

```json
{
  "v": 1,
  "cluster": "home",
  "id": "w-7f3a9c",
  "name": "pixel-8",
  "rpc_port": 50052,
  "llama_tag": "b6xxx",
  "backend": "cpu",
  "os": "android", "arch": "arm64",
  "devices": [
    { "name": "CPU", "desc": "Tensor G3", "mem_total": 12884901888, "mem_free": 6442450944 }
  ],
  "bench": { "pp": 41.2, "tg": 7.9 },
  "status": "idle",
  "ts": 1765400000,
  "mac": "hex(HMAC-SHA256(key, payload-without-mac))"
}
```

The host checks each beacon in this order:

1. `v` is supported.
2. `cluster` matches the host's cluster.
3. `mac` is valid (proves the sender knows the shared key).
4. `|now - ts| < 30 s` (stops old beacons from being replayed).
5. `llama_tag` matches. If it does not, the worker is listed with `compatible: false` and cannot be selected.

The worker's IP address is always `remoteAddr.IP` from `ReadFromUDP`.

### 5.2 Host HTTP API

Base URL: `http://127.0.0.1:7700`. All bodies are JSON. Errors use the form `{ "error": { "code": "...", "message": "..." } }`.

| Method | Path | Purpose |
|---|---|---|
| `GET` | `/v1/status` | Daemon version, `llama_tag`, whether llama.cpp is built, local probe info, worker-mode state |
| `POST` | `/v1/setup` | Start building llama.cpp and running the benchmark (progress arrives as `log` events) |
| `GET` | `/v1/workers` | List discovered and manual workers |
| `POST` | `/v1/workers` | Add a manual worker `{ "addr": "10.0.0.5:50052" }` |
| `DELETE` | `/v1/workers/{id}` | Remove a manual worker |
| `POST` | `/v1/workers/adb` | Detect USB phones, forward ports, add them as workers |
| `GET` | `/v1/models` | List the GGUF files in `models_dir` (name, size, quantization) |
| `POST` | `/v1/cluster/plan` | Dry run: `Selection` → `Plan` |
| `POST` | `/v1/cluster/start` | `Selection` → `State` (runs plan + start) |
| `POST` | `/v1/cluster/stop` | Stop llama-server |
| `GET` | `/v1/cluster` | Current `State`, including the OpenAI endpoint URL |
| `POST` | `/v1/worker/start` | Turn on worker mode on this machine |
| `POST` | `/v1/worker/stop` | Turn off worker mode |
| `GET` | `/v1/events` | Server-Sent Events stream ([§5.3](#53-events-sse)) |

**Example: plan**

```http
POST /v1/cluster/plan
{ "model": "qwen2.5-coder-14b-q4_k_m.gguf",
  "worker_ids": ["w-7f3a9c", "w-11b2e0"],
  "include_local": true, "ctx_size": 8192 }
```

```json
{
  "devices": [
    { "worker_id": "local",    "device": "CUDA0",              "mem_free": 7516192768, "assigned": 4294967296 },
    { "worker_id": "w-11b2e0", "device": "RPC[192.168.1.23:50052]", "mem_free": 6442450944, "assigned": 3758096384 },
    { "worker_id": "w-7f3a9c", "device": "RPC[127.0.0.1:51001]",    "mem_free": 2147483648, "assigned": 1073741824 }
  ],
  "tensor_split": [0.47, 0.41, 0.12],
  "fits": true,
  "warnings": ["w-7f3a9c is CPU-only and will slow down generation"],
  "args": ["--model", "...", "--rpc", "192.168.1.23:50052,127.0.0.1:51001",
           "--tensor-split", "0.47,0.41,0.12", "-ngl", "999", "-c", "8192",
           "--host", "127.0.0.1", "--port", "8080"]
}
```

**Example: cluster state**

```json
{
  "state": "running",
  "model": "qwen2.5-coder-14b-q4_k_m.gguf",
  "workers": ["w-7f3a9c", "w-11b2e0"],
  "tensor_split": [0.47, 0.41, 0.12],
  "openai_base_url": "http://127.0.0.1:8080/v1",
  "started_at": "2026-12-11T10:00:00Z"
}
```

### 5.3 Events (SSE)

`GET /v1/events` streams `event: <type>` / `data: <json>` messages:

| Event | Data | Sent when |
|---|---|---|
| `worker.up` | `Worker` | A new worker is seen |
| `worker.updated` | `Worker` | Its status, memory or other fields change |
| `worker.down` | `{ id }` | A worker misses its beacons or its health check fails |
| `cluster.state` | `State` | The cluster changes state |
| `log` | `{ source, line }` | Output from setup or a child process (`setup`, `llama-server`, `rpc-server`) |

Clients rebuild their view on connect by calling `GET /v1/workers` and `GET /v1/cluster`, then apply events as they arrive. There is no event replay.

### 5.4 Inference endpoint (for harnesses)

This is `llama-server`'s own OpenAI-compatible API at `http://127.0.0.1:8080/v1` (`/chat/completions`, `/completions`, `/models`, `/embeddings`). Orch neither proxies it nor changes it. A harness only needs:

```
base_url = http://127.0.0.1:8080/v1
api_key  = anything (or the value of --api-key if configured)
model    = <any string>
```

The port is fixed in the config, so the harness configuration does not change when the cluster restarts with different workers.

---

## 6. Flows

### 6.1 Worker setup and start

```mermaid
sequenceDiagram
    actor U as User
    participant O as orch (worker device)
    participant B as llama.cpp build
    participant R as rpc-server
    U->>O: orch setup
    O->>O: detect backend, write config (cluster, key, llama_tag)
    O->>B: git clone --branch llama_tag, cmake -DGGML_RPC=ON ..., build
    O->>O: probe devices, run llama-bench, cache score
    U->>O: orch worker
    O->>R: spawn rpc-server on 127.0.0.1:50053 (-c)
    O->>O: start TCP proxy on :50052
    loop every 2 s
        O-->>O: probe free memory, send signed beacon to :7701
    end
```

The user copies the cluster key from the host to each worker once: `orch setup --cluster home --key <key>`, or later through the VSCode settings.

### 6.2 Discovery

```mermaid
sequenceDiagram
    participant W as Worker
    participant L as discovery listener (host)
    participant Reg as Registry
    participant V as VSCode / CLI
    W-->>L: UDP beacon (JSON + HMAC)
    L->>L: ReadFromUDP → remoteAddr.IP, verify mac/cluster/ts/tag
    L->>Reg: upsert(worker)
    Reg-->>V: SSE worker.up / worker.updated
    Note over Reg: 3 missed beacons → worker.down
```

### 6.3 Plan and start the cluster

```mermaid
sequenceDiagram
    actor U as User
    participant V as VSCode
    participant D as orch daemon
    participant LS as llama-server
    participant W as Workers (proxy → rpc-server)
    U->>V: tick workers, choose model
    V->>D: POST /v1/cluster/plan
    D->>LS: llama-server --rpc ... --list-devices (device order)
    D-->>V: Plan (split, fits, warnings)
    U->>V: optionally edit split, then Start
    V->>D: POST /v1/cluster/start
    D->>LS: spawn llama-server --rpc ... --tensor-split ...
    LS->>W: connect via GGML RPC, upload tensors (cached with -c)
    LS-->>D: health OK (GET /health)
    D-->>V: SSE cluster.state = running (openai_base_url)
```

### 6.4 Inference through a harness

```mermaid
sequenceDiagram
    participant H as Harness (Continue / Cline / aider)
    participant LS as llama-server (host)
    participant W as Workers
    H->>LS: POST /v1/chat/completions (stream)
    LS->>W: per-layer compute over RPC
    W-->>LS: results
    LS-->>H: streamed tokens
```

The harness reads the codebase and runs its agent loop. Orch is not involved in serving requests.

### 6.5 A worker drops out

1. `llama-server` loses its RPC connection and either exits or starts returning errors.
2. The supervisor sees the exit, and the registry sends `worker.down` for that worker.
3. The cluster goes to `degraded` and sends `cluster.state`.
4. VSCode shows "Worker *pixel-8* lost. Re-plan without it?" A new plan and start run with the remaining workers. Orch does not migrate work automatically in v1.

### 6.6 USB phone

```mermaid
sequenceDiagram
    actor U as User
    participant D as orch daemon
    participant A as adb
    participant P as Phone (orch worker)
    U->>D: POST /v1/workers/adb (or `orch adb`)
    D->>A: adb devices
    D->>A: adb forward tcp:51001 tcp:50052
    D->>D: AddManual("127.0.0.1:51001", source=usb)
    D->>P: TCP dial health check through the forward
    D-->>U: SSE worker.up (pixel-8, usb)
```

UDP beacons do not travel over `adb forward`, so a USB worker's device info is fetched the first time the planner runs `--list-devices` against it. A USB worker on the same Wi-Fi is also discovered over the LAN. The registry merges the two entries by `id` and prefers the USB address.

---

## 7. Tensor-split algorithm

Memory decides whether a model fits at all, so v1 splits **by free memory**.

```
inputs:
  M     = model file size (bytes)
  K     = estimated KV cache + compute buffers for ctx_size (from GGUF metadata)
  free_i= free memory of device i (from device.ListDevices / --list-devices)
  r     = reserve fraction per device (default 10%)

usable_i = free_i * (1 - r)
share_i  = usable_i / Σ usable
need_i   = share_i * (M + K)

fits     = for all i: need_i ≤ usable_i       (true when Σ usable ≥ M + K)
split    = [share_0, share_1, ...] rounded to 2 decimals, in llama-server device order
```

- If the split **does not fit**, the plan returns `fits: false` and the amount of memory missing. The UI suggests adding a device, choosing a smaller quantization, or reducing `ctx_size`.
- **Manual override:** if `Selection.TensorSplit` is set, the planner uses it as given and only runs the fit check, adding warnings where a device is over its memory.
- **Warnings:** CPU-only devices, devices on Wi-Fi alongside GPU devices, and very low benchmark scores add warnings. They do not change the split.
- The benchmark score is shown in the UI to help the user choose devices. Weighting the split by speed is planned for later ([§12](#12-future-work)).

---

## 8. VSCode extension

TypeScript. The extension is a client of the daemon and nothing more.

```
vscode/
  src/
    extension.ts     # activate: ensure daemon, register views & commands
    daemon.ts        # find/launch orch binary, health-check /v1/status
    client.ts        # typed fetch wrapper over the HTTP API + SSE (matches openapi.yaml)
    views/workers.ts # TreeView: workers with checkboxes, status, memory, score
    views/status.ts  # status bar: "Orch: 3 devices · running"
    commands.ts
  bin/<platform>/orch  # bundled per-platform binaries (VSIX per target)
```

**Daemon lifecycle.** On activation the extension checks `GET /v1/status`. If nothing answers, it starts the bundled `orch daemon`, or an `orch` found on PATH if one is configured, as a detached process. The daemon keeps running when VSCode closes, so a worker running in worker mode keeps serving.

**UI**

- **Workers view:** shows each worker's name, source (LAN/USB/manual), backend, free memory, score and status. A checkbox selects it, and incompatible workers are greyed out with a tooltip explaining the tag mismatch.
- **Status bar:** cluster state. Clicking it opens a quick pick with Start, Stop and Copy endpoint.
- **Plan preview:** before starting, a webview or quick-pick shows the split and warnings, and the split can be edited.

**Commands:** `Orch: Setup`, `Orch: Start Cluster`, `Orch: Stop Cluster`, `Orch: Toggle Worker Mode`, `Orch: Add Manual Worker`, `Orch: Connect USB Devices`, `Orch: Copy OpenAI Endpoint`, `Orch: Show Logs` (an output channel fed by `log` events).

**Settings** (written to the daemon's config): `orch.cluster`, `orch.key`, `orch.modelsDir`, `orch.inferencePort`, `orch.binaryPath`.

**Harness integration:** `Copy OpenAI Endpoint` copies the base URL. Later versions can add one-click config writers for specific harnesses (for example Continue's `config.yaml`). These stay in the extension, because they are specific to editors and harnesses.

---

## 9. Android / Termux

- **Package:** an `orch` `.deb` for `aarch64`, served from a small apt repo (or installed from a GitHub release with `pkg install ./orch.deb`). Dependencies: `git`, `cmake`, `clang`, `make`. Optional: `vulkan-loader-android` and `shaderc` for a Vulkan build.
- **Usage:**
  ```sh
  pkg install orch
  orch setup --cluster home --key <key-from-host>
  orch worker
  ```
- **Backend:** CPU by default, which is reliable on Termux. Vulkan is opt-in with `orch setup --backend vulkan`, because driver support differs between phones.
- **Staying alive:** run `termux-wake-lock` (or let `orch worker` call it). Users should turn off battery optimization for Termux, otherwise Android may stop the worker while it is in the background.
- **Networking:** a phone sending UDP broadcasts needs no special permission. Some Wi-Fi networks block client-to-client traffic (AP isolation). Use USB or manual entry on those networks.

---

## 10. Reference

### 10.1 Ports

| Port | Proto | Bound to | Owner | Purpose |
|---|---|---|---|---|
| 7700 | TCP | 127.0.0.1 | orch daemon | Control API + SSE |
| 7701 | UDP | 0.0.0.0 | orch (host listens, workers send) | Discovery beacons |
| 50052 | TCP | 0.0.0.0 | orch worker proxy | Public RPC entry point |
| 50053 | TCP | 127.0.0.1 | rpc-server | Real RPC server (loopback only) |
| 8080 | TCP | 127.0.0.1 (configurable) | llama-server | OpenAI-compatible inference |

### 10.2 Files

| Path | Content |
|---|---|
| `~/.config/orch/config.toml` | User config ([§4.1](#41-config)) |
| `~/.local/share/orch/llama.cpp/` | Pinned llama.cpp source and build |
| `~/.local/share/orch/state.json` | Worker ID, benchmark score, build info |
| `~/.cache/orch/logs/` | Rotated child-process logs |

### 10.3 Repository layout

```
orch/
  core/                 # Go module: cmd/orch, internal/*, pkg/client, api/openapi.yaml
  vscode/               # VSCode extension (TypeScript)
  packaging/
    termux/             # deb build scripts
  docs/
    Orch_Arch.md        # requirements
    archi.md            # this document
```

---

## 11. Security

`rpc-server` has **no authentication**. Anyone who can reach its port can make it allocate memory and run compute. Orch reduces the risk in the following ways while keeping the setup simple:

| Measure | Effect |
|---|---|
| `rpc-server` listens on loopback only | Not reachable directly from the LAN |
| TCP proxy with `allow_hosts` | Only the listed host IPs can connect |
| Proxy accepts one client at a time | A second host cannot take over a busy worker |
| HMAC-signed beacons + cluster name | The host ignores devices outside the cluster and forged beacons |
| Timestamp window on beacons | Captured beacons cannot be replayed later |
| Daemon API on 127.0.0.1 | Other machines cannot control the host |

**Not covered in v1:** RPC traffic is **not encrypted** and the proxy does not authenticate the host cryptographically. Use Orch on trusted networks only (home or lab LAN, or USB).

---

## 12. Future work

- Weight the split by both memory and benchmark score (the faster device gets more layers, capped by its memory).
- An optional TLS tunnel or pre-shared-key handshake in the worker proxy.
- Re-plan automatically when a worker drops out.
- Model download and management on the host (Hugging Face pull).
- One-click config writers in VSCode for specific harnesses.
- Prebuilt llama.cpp binaries for common platforms, so setup is faster.

---

## Appendix: How the requirements map to this design

| Requirement (`Orch_Arch.md`) | Where it is addressed |
|---|---|
| VSCode plugin (worker/client) | [§8](#8-vscode-extension), worker mode via `/v1/worker/*` |
| Android via Termux apt package | [§9](#9-android--termux) |
| Easy connection, custom configuration | [§4.1](#41-config), [§8](#8-vscode-extension) settings, manual workers |
| Discover devices on the same network | [§4.5](#45-discovery), [§5.1](#51-discovery-beacon-udp), [§6.2](#62-discovery) |
| USB connection for phones | [§6.6](#66-usb-phone) |
| Agent harness to delegate work | [§5.4](#54-inference-endpoint-for-harnesses), [§6.4](#64-inference-through-a-harness) |
| Same llama.cpp build on all devices | [§4.3](#43-llama), `llama_tag` check in [§5.1](#51-discovery-beacon-udp) |
| Broadcast capabilities + benchmark over UDP | [§5.1](#51-discovery-beacon-udp) |
| Host picks workers and computes `--tensor-split` | [§4.6](#46-cluster), [§7](#7-tensor-split-algorithm) |
| Go for system-agnostic core | [§3](#3-one-binary-several-commands), [§4](#4-go-components) |
| Go ↔ TypeScript interface, vendor-neutral | [§4.7](#47-api), [§5.2](#52-host-http-api), [§5.3](#53-events-sse) |
