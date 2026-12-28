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

orch builds llama.cpp on each device for its own GPU, so each device needs `git`, `cmake`, a C++ compiler and Python 3. The `.deb` packages install them; elsewhere, install them first:

| System | Command |
|---|---|
| Debian / Ubuntu | `sudo apt install git cmake build-essential python3` |
| Fedora | `sudo dnf install git cmake gcc-c++ python3` |
| macOS | `xcode-select --install && brew install cmake python` |
| Windows | `winget install Git.Git Kitware.CMake Python.Python.3.12 Microsoft.VisualStudio.2022.BuildTools` (select "Desktop development with C++") |
| Termux | `pkg install git cmake clang make python` |

If a build fails, `orch` adds what to install for your GPU to the error.

## Logs

`orch daemon` and `orch worker` write everything, including the output of `git`, `cmake`, `ggml-rpc-server` and `llama-server`, to the terminal and to `logs/orch-daemon.log` or `logs/orch-worker.log` in the folder they are started from (`--log-dir` to change it). When a worker fails, it also sends the error to the host, which logs it and stops `orch start` with it.

## Use

```sh
orch daemon                 # on the host
orch worker                 # on every other device
orch build                  # on the host: latest llama.cpp
orch workers
orch create --model qwen2.5-coder-14b-q4_k_m.gguf --workers pixel-8,desktop --local
orch start                  # prints the OpenAI-compatible URL
```
