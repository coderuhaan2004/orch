## Device
### Functionality
1. Gets the device info:
    - Capabilities (devices and their memory)
    - Small benchmark scores (from `llama-bench`)

### Implementation
1. Capabilities: `ListDevices(ctx, binDir)`
    - Runs `<binDir>/llama-server --list-devices` (host) or, when only `ggml-rpc-server` is built (worker), `ggml-rpc-server --device orch-list-devices`, and parses each line
      `Vulkan0: Intel(R) UHD Graphics (ICL GT1) (5334 MiB, 2105 MiB free)`
        - Device name (`Vulkan0`, `CUDA0`, ...)
        - Description
        - Total and free memory (bytes)
    - llama.cpp leaves the CPU out of this list. If no GPU is found, a `CPU` device is added using
      `MemTotal` / `MemAvailable` from `/proc/meminfo` (Linux and Android only). This is the device
      `rpc-server` falls back to.
2. Benchmarks: `RunBenchmark(ctx, binDir, model)`
    - Runs `<binDir>/llama-bench -m <model> -p 128 -n 32 -r 2 -o json`
        - `pp`: prompt processing tokens/s (the `n_prompt=128` test)
        - `tg`: token generation tokens/s (the `n_gen=32` test). This is the main number for giving layers,
          because with a layer split the slowest device sets the generation speed.
    - Every device must benchmark **the same small reference model**, or the numbers cannot be compared.
    - It is expensive, so it runs once at setup and the result is cached.
    - `llama-bench` must be built: `cmake --build build --target llama-bench`.
    - Why not `speed_bench.py`: it needs a running `llama-server`, Python dependencies and a dataset download from
      Hugging Face, and it is meant for speculative decoding. That is too heavy for a per-device score.
3. `GetInfo(ctx, binDir, benchModel)` puts both together, with OS and arch from `runtime`.
   If `benchModel` is `""`, it skips the benchmark (a cheap probe, e.g. before each beacon).

### API utils (`api.go`)
- `Info.TotalFree()`: free memory summed over the devices
- `Info.Marshal()` / `Unmarshal()`: the JSON used in beacons, `/v1/status` and `state.json`
- `Handler(get)`: an `http.HandlerFunc` that serves `Info` as JSON on GET, with errors in the API's
  `{"error": {"code", "message"}}` form

### JSON
```json
{
  "os": "linux", "arch": "amd64",
  "devices": [{ "name": "Vulkan0", "desc": "Intel(R) UHD Graphics (ICL GT1)", "mem_total": 5593104384, "mem_free": 1959788544 }],
  "bench": { "pp": 250.5, "tg": 12.3 }
}
```
