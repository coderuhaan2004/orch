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
	b := Build{Root: t.TempDir(), Tag: "b1234"}
	if b.Ready() {
		t.Fatal("empty root must not be ready")
	}
	os.MkdirAll(b.BinDir(), 0o755)
	for _, tg := range targets {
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
	base := []string{"-DGGML_RPC=ON", "-DLLAMA_OPENSSL=OFF"}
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

func TestLatestTag(t *testing.T) {
	out := "aaa\trefs/tags/b999\nbbb\trefs/tags/b13719\nccc\trefs/tags/b1000\nddd\trefs/tags/gguf-v0.4.0\n"
	if got, err := latestTag(out); err != nil || got != "b13719" {
		t.Errorf("got %q %v, want b13719", got, err)
	}
	if _, err := latestTag(""); err == nil {
		t.Error("expected an error with no tags")
	}
}
