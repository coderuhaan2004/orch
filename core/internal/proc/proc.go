// Package proc starts programs. It is os/exec plus the one thing Termux on
// Android 10+ needs.
//
// Android 10+ refuses to execute files in an app's data folder, which is
// where Termux keeps every program ($PREFIX/bin/git, cmake, our llama.cpp
// build). Termux works around it with termux-exec, a library preloaded into
// C programs that runs them through the system loader instead:
//
//	/system/bin/linker64 /data/.../usr/bin/git clone ...
//
// Go makes system calls itself and skips that library, so proc does the same.
package proc

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// Log receives the stderr of every program started with Command, and the
// stdout of the long-running ones (builds, servers). The orch command sets
// it to the terminal plus the log file.
var Log io.Writer = os.Stderr

// Command is exec.CommandContext that also works in Termux. Its stderr goes
// to Log, so failures are in the log file.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	if runtime.GOOS == "android" && needsLinker() {
		if path, err := exec.LookPath(name); err == nil && strings.HasPrefix(path, "/data/") {
			argv := append(viaLinker(path, linker()), args...)
			cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
		}
	}
	cmd.Stderr = Log
	return cmd
}

// viaLinker is the start of the command line that runs path through the
// loader. A script runs its interpreter instead, through the loader too when
// the interpreter is itself in /data/ (e.g. Termux's sh).
func viaLinker(path, linker string) []string {
	f, err := os.Open(path)
	if err != nil {
		return []string{linker, path}
	}
	head := make([]byte, 256)
	n, _ := f.Read(head)
	f.Close()
	head = head[:n]
	if !bytes.HasPrefix(head, []byte("#!")) {
		return []string{linker, path} // ELF program
	}
	line, _, _ := bytes.Cut(head[2:], []byte("\n"))
	interp := strings.Fields(string(line)) // "#!/path/sh -e" -> [/path/sh -e]
	if len(interp) == 0 {
		return []string{linker, path}
	}
	argv := append(interp[:1:1], interp[1:]...)
	argv = append(argv, path)
	if strings.HasPrefix(interp[0], "/data/") {
		argv = append([]string{linker}, argv...)
	}
	return argv
}

func linker() string {
	if strings.HasSuffix(runtime.GOARCH, "64") {
		return "/system/bin/linker64"
	}
	return "/system/bin/linker"
}

var (
	sdkOnce sync.Once
	sdk     int
)

// needsLinker is true from Android 10 (SDK 29), which added the restriction
// and lets the loader run programs. Unknown versions are taken as recent.
func needsLinker() bool {
	sdkOnce.Do(func() {
		out, err := exec.Command("/system/bin/getprop", "ro.build.version.sdk").Output()
		if err == nil {
			sdk, _ = strconv.Atoi(strings.TrimSpace(string(out)))
		}
	})
	return sdk == 0 || sdk >= 29
}

// Tail keeps the last part of what is written to it, so an error can carry
// the program's last lines ("fatal: ...") and not only "exit status 1".
type Tail struct {
	mu  sync.Mutex
	buf []byte
}

const tailSize = 1500

func (t *Tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if len(t.buf) > tailSize {
		t.buf = t.buf[len(t.buf)-tailSize:]
	}
	return len(p), nil
}

// Wrap adds the last lines to err, or returns err as is when there are none.
func (t *Tail) Wrap(err error) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.TrimSpace(string(t.buf))
	if err == nil || s == "" {
		return err
	}
	if len(t.buf) == tailSize { // cut at a line start
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		}
	}
	return fmt.Errorf("%w:\n%s", err, s)
}
