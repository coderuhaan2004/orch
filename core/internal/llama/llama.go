package llama

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"device"
)

const repoURL = "https://github.com/ggml-org/llama.cpp"

// Binary names of recent llama.cpp releases.
const (
	RPCServer   = "ggml-rpc-server"
	LlamaServer = "llama-server"
	LlamaBench  = "llama-bench"
)

// targets are the only binaries Orch needs.
var targets = []string{RPCServer, LlamaServer, LlamaBench}

// Build is one pinned llama.cpp build. Each tag lives in its own folder,
// so it is cloned and built only once:
//
//	<Root>/<Tag>/             git clone --branch <Tag>
//	<Root>/<Tag>/build/bin/   ggml-rpc-server, llama-server, llama-bench
//	<Root>/current            the last tag built
type Build struct {
	Root    string    // e.g. ~/.local/share/orch/llama.cpp
	Tag     string    // a llama.cpp release tag, e.g. "b13719"; every device uses the same one
	Backend string    // one of Backends, chosen by the user; "" = pick from the GPU drivers
	Log     io.Writer // output of git and cmake; nil = os.Stdout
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
	if b.Tag == "" {
		return false
	}
	for _, t := range targets {
		if _, err := os.Stat(filepath.Join(b.BinDir(), exe(t))); err != nil {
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
	if b.Ready() {
		return b.BinDir(), b.setCurrent()
	}
	if b.Log == nil {
		b.Log = os.Stdout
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
	build := append([]string{"--build", "build", "--config", "Release", "-j", strconv.Itoa(runtime.NumCPU()), "--target"}, targets...)
	if err := b.run(ctx, src, "cmake", build...); err != nil {
		return "", fmt.Errorf("cmake build: %w\n\n%s", err, Help(sys.OS, backend))
	}
	if !b.Ready() {
		return "", fmt.Errorf("build finished but binaries are missing in %s", b.BinDir())
	}
	return b.BinDir(), b.setCurrent()
}

// LatestTag asks GitHub for the newest release tag ("b<number>").
// It only lists tags, nothing is downloaded.
func LatestTag(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "ls-remote", "--tags", "--refs", repoURL).Output()
	if err != nil {
		return "", fmt.Errorf("list llama.cpp releases: %w", err)
	}
	return latestTag(string(out))
}

// latestTag picks the highest "refs/tags/b<number>" in git ls-remote output.
func latestTag(out string) (string, error) {
	best := -1
	for _, line := range strings.Split(out, "\n") {
		_, ref, ok := strings.Cut(line, "refs/tags/b")
		if !ok {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(ref)); err == nil && n > best {
			best = n
		}
	}
	if best < 0 {
		return "", fmt.Errorf("no llama.cpp release tag found")
	}
	return "b" + strconv.Itoa(best), nil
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
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdout, cmd.Stderr = b.Log, b.Log
	return cmd.Run()
}
