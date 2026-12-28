package llama

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// A tag that is already built is reused: no git or cmake is run.
func TestEnsureReusesBuild(t *testing.T) {
	b := Build{Root: t.TempDir(), Tag: "b1234", Targets: Targets(false, false)}
	if b.Ready() {
		t.Fatal("empty root must not be ready")
	}
	os.MkdirAll(b.BinDir(), 0o755)
	for _, tg := range b.Targets {
		os.WriteFile(filepath.Join(b.BinDir(), exe(tg)), nil, 0o755)
	}

	t.Setenv("PATH", "") // git and cmake cannot be found
	bin, err := b.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if bin != b.BinDir() {
		t.Errorf("bin = %s, want %s", bin, b.BinDir())
	}
	if got := Current(b.Root); got != "b1234" {
		t.Errorf("Current = %q", got)
	}
}

func TestCurrentEmpty(t *testing.T) {
	if got := Current(t.TempDir()); got != "" {
		t.Errorf("Current = %q, want empty", got)
	}
}

func TestCmakeFlags(t *testing.T) {
	base := []string{"-DGGML_RPC=ON", "-DLLAMA_CURL=OFF", "-DLLAMA_OPENSSL=OFF"}
	tests := []struct {
		os, backend string
		want        []string // nil = must fail
	}{
		{"linux", "cuda", append(base, "-DGGML_CUDA=ON")},
		{"windows", "vulkan", append(base, "-DGGML_VULKAN=ON")},
		{"android", "vulkan", append(base, "-DGGML_VULKAN=ON")},
		{"darwin", "metal", base},
		{"darwin", "cpu", append(base, "-DGGML_METAL=OFF")},
		{"android", "cpu", base},
		{"darwin", "cuda", nil},
		{"linux", "metal", nil},
		{"linux", "rocm", nil},
	}
	for _, tt := range tests {
		got, err := cmakeFlags(tt.os, tt.backend)
		if tt.want == nil {
			if err == nil {
				t.Errorf("%s/%s: expected an error", tt.os, tt.backend)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s/%s: got %v %v, want %v", tt.os, tt.backend, got, err, tt.want)
		}
	}
}

func TestChooseBackend(t *testing.T) {
	if b, note := ChooseBackend("linux", "vulkan"); b != "vulkan" || note != "" {
		t.Errorf("user choice must win, got %s %q", b, note)
	}
	if b, _ := ChooseBackend("darwin", ""); b != "metal" {
		t.Errorf("macOS: got %s", b)
	}
	// Every supported pair, and every no-driver fallback, has instructions.
	for _, os := range []string{"linux", "windows", "android", "darwin"} {
		for _, b := range Backends {
			if _, err := cmakeFlags(os, b); err == nil && Help(os, b) == "" {
				t.Errorf("no help for %s/%s", os, b)
			}
		}
		if gpuHelp(os) == "" {
			t.Errorf("no gpu help for %s", os)
		}
	}
}

func TestTargets(t *testing.T) {
	for _, c := range []struct {
		host, bench bool
		want        []string
	}{
		{false, false, []string{RPCServer}},
		{true, false, []string{LlamaServer}},
		{false, true, []string{RPCServer, LlamaBench}},
		{true, true, []string{LlamaServer, LlamaBench}},
	} {
		if got := Targets(c.host, c.bench); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Targets(%v, %v) = %v, want %v", c.host, c.bench, got, c.want)
		}
	}
}

// A build with only the RPC server is not ready for a host or for benchmarks.
func TestReadyNeedsEveryTarget(t *testing.T) {
	root := t.TempDir()
	w := Build{Root: root, Tag: "b1", Targets: Targets(false, false)}
	os.MkdirAll(w.BinDir(), 0o755)
	os.WriteFile(filepath.Join(w.BinDir(), exe(RPCServer)), nil, 0o755)
	if !w.Ready() {
		t.Fatal("worker build must be ready")
	}
	for _, ts := range [][]string{Targets(true, false), Targets(false, true), nil} {
		if (Build{Root: root, Tag: "b1", Targets: ts}).Ready() {
			t.Errorf("targets %v must not be ready", ts)
		}
	}
}

// Newer releases name the RPC server ggml-rpc-server; both are found.
func TestRPCServerNames(t *testing.T) {
	for _, name := range []string{RPCServer, rpcServerNew} {
		b := Build{Root: t.TempDir(), Tag: "b1", Targets: Targets(false, false)}
		os.MkdirAll(filepath.Join(b.SrcDir(), "tools", "rpc"), 0o755)
		os.WriteFile(filepath.Join(b.SrcDir(), "tools", "rpc", "CMakeLists.txt"), []byte("set(TARGET "+name+")\n"), 0o644)
		if got := b.cmakeTargets(); !reflect.DeepEqual(got, []string{name}) {
			t.Errorf("cmake targets = %v, want [%s]", got, name)
		}
		os.MkdirAll(b.BinDir(), 0o755)
		os.WriteFile(filepath.Join(b.BinDir(), exe(name)), nil, 0o755)
		if !b.Ready() {
			t.Errorf("%s build must be ready", name)
		}
		if got := Bin(b.BinDir(), RPCServer); got != filepath.Join(b.BinDir(), name) {
			t.Errorf("Bin = %s, want %s", got, name)
		}
	}
}
