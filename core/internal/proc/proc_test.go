package proc

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestViaLinker(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(content), 0o755)
		return p
	}
	elf := write("git", "\x7fELF...")
	sysScript := write("a.sh", "#!/system/bin/sh\necho hi\n")
	termuxScript := write("b.sh", "#!/data/data/com.termux/files/usr/bin/sh -e\necho hi\n")
	const ld = "/system/bin/linker64"

	tests := []struct {
		path string
		want []string
	}{
		{elf, []string{ld, elf}},
		{sysScript, []string{"/system/bin/sh", sysScript}},
		{termuxScript, []string{ld, "/data/data/com.termux/files/usr/bin/sh", "-e", termuxScript}},
	}
	for _, tt := range tests {
		if got := viaLinker(tt.path, ld); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("viaLinker(%s) = %q, want %q", filepath.Base(tt.path), got, tt.want)
		}
	}
}

// Off Android, Command is exactly exec.CommandContext.
func TestCommandElsewhere(t *testing.T) {
	cmd := Command(context.Background(), "sh", "-c", "echo ok")
	out, err := cmd.Output()
	if err != nil || string(out) != "ok\n" {
		t.Fatalf("got %q %v", out, err)
	}
}
