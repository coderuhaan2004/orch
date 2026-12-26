# orch
A llama-rpc-server orchestrator.

## Install

One line on Linux, macOS and Termux. It picks the right file for your OS and CPU:

```sh
curl -fsSL https://raw.githubusercontent.com/coderuhaan2004/orch/main/install.sh | sh
```

Or download from the [latest release](https://github.com/coderuhaan2004/orch/releases/latest) by name, `orch-<os>-<arch>`:

| Device | File | Install |
|---|---|---|
| Android (Termux) | `orch-android-arm64.deb` | `apt install ./orch-android-arm64.deb` |
| Debian / Ubuntu x86-64 | `orch-linux-amd64.deb` | `sudo apt install ./orch-linux-amd64.deb` |
| Debian / Ubuntu ARM64, Raspberry Pi | `orch-linux-arm64.deb` | `sudo apt install ./orch-linux-arm64.deb` |
| Other Linux | `orch-linux-amd64`, `orch-linux-arm64` | `chmod +x` and put it on your `PATH` |
| macOS | `orch-darwin-arm64` (Apple silicon), `orch-darwin-amd64` (Intel) | `chmod +x` and put it on your `PATH` |
| Windows | `orch-windows-amd64.exe`, `orch-windows-arm64.exe` | run it from PowerShell |

orch builds llama.cpp on each device for its own GPU, so each device needs `git`, `cmake` and a C++ compiler. The `.deb` packages install them; elsewhere, `orch build` tells you what is missing.

## Use

```sh
orch daemon                 # on the host
orch worker                 # on every other device
orch build                  # on the host: latest llama.cpp
orch workers
orch create --model qwen2.5-coder-14b-q4_k_m.gguf --workers pixel-8,desktop --local
orch start                  # prints the OpenAI-compatible URL
```
