package llama

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"device"
	"proc"
)

const repoURL = "https://github.com/ggml-org/llama.cpp"

// DefaultTag is the llama.cpp release every device builds unless the user
// pins another. From b6615 on, the Vulkan backend uses buffer device
// addresses: GPUs whose driver is only Vulkan 1.1 (e.g. Mali-G68) report the
// feature but have no vkGetBufferDeviceAddress, and the RPC server crashes on
// its first GPU buffer. b6613 is the last release without it, so it works on
// almost every Vulkan device.
const DefaultTag = "b6613"

// Binary names.
const (
	RPCServer   = "rpc-server"
	LlamaServer = "llama-server"
	LlamaBench  = "llama-bench"
)

// rpcServerNew is the RPC server's name in newer releases.
const rpcServerNew = "ggml-rpc-server"

// Bin returns the path of a built binary. The RPC server is found under
// either of its names.
func Bin(binDir, name string) string {
	if name == RPCServer {
		if _, err := os.Stat(filepath.Join(binDir, exe(rpcServerNew))); err == nil {
			return filepath.Join(binDir, rpcServerNew)
		}
	}
	return filepath.Join(binDir, name)
}

// Targets returns the binaries a device builds. A worker only needs
// the RPC server (it links nothing but ggml); the host only llama-server.
// llama-bench is added only when the device will benchmark.
func Targets(host, bench bool) []string {
	t := []string{RPCServer}
	if host {
		t = []string{LlamaServer}
	}
	if bench {
		t = append(t, LlamaBench)
	}
	return t
}

// Build is one pinned llama.cpp build. Each tag lives in its own folder,
// so it is cloned and built only once:
//
//	<Root>/<Tag>/             git clone --branch <Tag>
//	<Root>/<Tag>/build/bin/   the Targets
//	<Root>/current            the last tag built
//
// A target missing from an existing build is added to it, without cloning
// again.
type Build struct {
	Root    string    // e.g. ~/.local/share/orch/llama.cpp
	Tag     string    // a llama.cpp release tag, e.g. "b13719"; every device uses the same one
	Backend string    // one of Backends, chosen by the user; "" = pick from the GPU drivers
	Targets []string  // binaries to build, from Targets()
	Log     io.Writer // output of git and cmake; nil = proc.Log
}

func (b Build) SrcDir() string { return filepath.Join(b.Root, b.Tag) }

func (b Build) BinDir() string {
	bin := filepath.Join(b.SrcDir(), "build", "bin")
	// Visual Studio builds go one folder deeper.
	if st, err := os.Stat(filepath.Join(bin, "Release")); err == nil && st.IsDir() {
		return filepath.Join(bin, "Release")
	}
	return bin
}

// Ready reports whether every target of this tag is already built.
func (b Build) Ready() bool {
	if b.Tag == "" || len(b.Targets) == 0 {
		return false
	}
	for _, t := range b.Targets {
		if _, err := os.Stat(exe(Bin(b.BinDir(), t))); err != nil {
			return false
		}
	}
	return true
}

// Ensure clones and builds the tag unless it is already built, and returns
// the bin folder.
func (b Build) Ensure(ctx context.Context) (string, error) {
	if b.Tag == "" {
		return "", fmt.Errorf("no llama.cpp tag given")
	}
	if len(b.Targets) == 0 {
		return "", fmt.Errorf("no llama.cpp targets given")
	}
	if b.Ready() {
		return b.BinDir(), b.setCurrent()
	}
	if b.Log == nil {
		b.Log = proc.Log
	}
	src := b.SrcDir()

	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		os.RemoveAll(src) // left over from a failed clone
		if err := os.MkdirAll(b.Root, 0o755); err != nil {
			return "", err
		}
		if err := b.run(ctx, b.Root, "git", "clone", "--depth", "1", "--branch", b.Tag, repoURL, src); err != nil {
			os.RemoveAll(src)
			return "", fmt.Errorf("clone llama.cpp %s: %w", b.Tag, err)
		}
	}

	// The cmake flags depend on the OS and the backend.
	sys := device.System()
	backend, note := ChooseBackend(sys.OS, b.Backend)
	if note != "" {
		fmt.Fprintln(b.Log, note)
	}
	flags, err := cmakeFlags(sys.OS, backend)
	if err != nil {
		return "", err
	}
	fmt.Fprintf(b.Log, "building llama.cpp %s for %s/%s, backend %s\n", b.Tag, sys.OS, sys.Arch, backend)

	// A missing driver or toolchain shows up as a cmake error; add how to fix it.
	configure := append([]string{"-B", "build", "-DCMAKE_BUILD_TYPE=Release"}, flags...)
	if err := b.run(ctx, src, "cmake", configure...); err != nil {
		return "", fmt.Errorf("cmake configure: %w\n\n%s", err, Help(sys.OS, backend))
	}
	build := append([]string{"--build", "build", "--config", "Release", "-j", strconv.Itoa(runtime.NumCPU()), "--target"}, b.cmakeTargets()...)
	if err := b.run(ctx, src, "cmake", build...); err != nil {
		return "", fmt.Errorf("cmake build: %w\n\n%s", err, Help(sys.OS, backend))
	}
	if !b.Ready() {
		return "", fmt.Errorf("build finished but binaries are missing in %s", b.BinDir())
	}
	return b.BinDir(), b.setCurrent()
}

// cmakeTargets names the targets as this tag's source does.
func (b Build) cmakeTargets() []string {
	data, _ := os.ReadFile(filepath.Join(b.SrcDir(), "tools", "rpc", "CMakeLists.txt"))
	renamed := strings.Contains(string(data), rpcServerNew)
	var t []string
	for _, name := range b.Targets {
		if name == RPCServer && renamed {
			name = rpcServerNew
		}
		t = append(t, name)
	}
	return t
}

// Current returns the last tag built under root, or "" if none.
func Current(root string) string {
	data, err := os.ReadFile(filepath.Join(root, "current"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (b Build) setCurrent() error {
	return os.WriteFile(filepath.Join(b.Root, "current"), []byte(b.Tag+"\n"), 0o644)
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (b Build) run(ctx context.Context, dir, bin string, args ...string) error {
	fmt.Fprintf(b.Log, "$ %s %s\n", bin, strings.Join(args, " "))
	cmd := proc.Command(ctx, bin, args...)
	cmd.Dir = dir
	var tail proc.Tail
	out := io.MultiWriter(b.Log, &tail)
	cmd.Stdout, cmd.Stderr = out, out
	return tail.Wrap(cmd.Run())
}
