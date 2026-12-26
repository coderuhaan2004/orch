package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestFixArgs(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "orch")
	os.WriteFile(bin, nil, 0o755)

	tests := []struct{ in, want []string }{
		// Termux on Android 10+: the loader's arguments.
		{[]string{"/system/bin/linker64", bin, "worker", "--name", "pixel"}, []string{bin, "worker", "--name", "pixel"}},
		{[]string{"/system/bin/linker64", bin}, []string{bin}},
		// Everywhere else: unchanged.
		{[]string{bin, "worker", "--name", "pixel"}, []string{bin, "worker", "--name", "pixel"}},
		{[]string{bin}, []string{bin}},
		{[]string{bin, "/not/a/file"}, []string{bin, "/not/a/file"}},
	}
	for _, tt := range tests {
		if got := fixArgs(tt.in); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("fixArgs(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}
