## API

The only way the CLI and the VSCode extension talk to the engine. Serve it on loopback, e.g. `127.0.0.1:7700`:

```go
h, _ := host.New(cfg)
go h.Run(ctx)
s := api.New(h)
http.ListenAndServe("127.0.0.1:7700", s)
```

`api` sees the engine only through the `Engine` interface, so it can be tested with a fake engine and the engine can change without breaking clients.

All bodies are JSON. Errors: `{"error": {"code": "...", "message": "..."}}`.

### Endpoints

| Method | Path | Body | Returns |
|---|---|---|---|
| `GET` | `/v1/status` | | Cluster name, `llama_tag`, `built`, `backend`, `backends`, `build` job |
| `POST` | `/v1/llama/build` | `{"tag": "", "backend": "", "bench": false}` | `202` + job. `tag` "" = the pinned default (b6613, the last release that runs on Vulkan 1.1 GPUs), `backend` "" = configured / from GPU drivers, `bench` also builds `llama-bench`. The host builds only `llama-server` |
| `GET` | `/v1/workers` | | Live workers: `id`, `name`, `addr`, `status`, `llama_tag`, `max_mem`, `info`, `last_seen` |
| `GET` | `/v1/models` | | GGUF files in the models folder: `name`, `size` |
| `POST` | `/v1/cluster` | Selection | `201` + cluster. Plans only: devices and tensor split |
| `GET` | `/v1/cluster` | | The cluster, `404` if none |
| `POST` | `/v1/cluster/start` | | `202` + cluster. Allows the workers, then starts llama-server |
| `POST` | `/v1/cluster/stop` | | Stops llama-server, and cancels a start still in progress |

Selection:

```json
{ "model": "qwen2.5-coder-14b-q4_k_m.gguf", "worker_ids": ["w-7f3a9c"],
  "include_local": true, "ctx_size": 8192,
  "tensor_split": [0.6, 0.4], "extra_args": ["--jinja"] }
```

`tensor_split` is optional: one value per entry of the cluster's `devices`.

Cluster:

```json
{ "state": "running", "starting": false, "error": "",
  "selection": { ... },
  "members": [{ "id": "w-7f3a9c", "name": "pixel-8", "addr": "192.168.1.23:50052" }],
  "devices": [{ "member": "w-7f3a9c", "name": "CPU" }, { "member": "", "name": "CUDA0" }],
  "tensor_split": [0.3, 0.7],
  "openai_base_url": "http://127.0.0.1:8080/v1" }
```

`state`: `created` → `starting` → `running`, or `stopped` / `error`. `starting: true` covers the whole start, including workers building llama.cpp, so poll `GET /v1/cluster` until it is `false`.

### Long work

Building and starting take minutes, so they return `202` at once and run in the background. Poll `GET /v1/status` (`build.running`, `build.error`) or `GET /v1/cluster` (`starting`, `error`). A second request while one runs gets `409`.

### Not exposed

`host.New`, `Run` and `Close` belong to the program that serves the API, not to clients.
