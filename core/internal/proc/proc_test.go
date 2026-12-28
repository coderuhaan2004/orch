package proc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestTail(t *testing.T) {
	var tl Tail
	if err := tl.Wrap(nil); err != nil {
		t.Errorf("nil error must stay nil, got %v", err)
	}
	tl.Write([]byte("Cloning...\nfatal: Remote branch b0 not found\n"))
	got := tl.Wrap(errors.New("exit status 128")).Error()
	if got != "exit status 128:\nCloning...\nfatal: Remote branch b0 not found" {
		t.Errorf("got %q", got)
	}
	// Long output keeps only the end, cut at a line start.
	var long Tail
	for i := 0; i < 500; i++ {
		long.Write([]byte("compiling something.cpp\n"))
	}
	long.Write([]byte("error: boom\n"))
	got = long.Wrap(errors.New("exit status 2")).Error()
	if !strings.HasSuffix(got, "error: boom") || len(got) > tailSize+50 || !strings.Contains(got, ":\ncompiling something.cpp\n") {
		t.Errorf("got %d bytes: %q…", len(got), got[:80])
	}
}
