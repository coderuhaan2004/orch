package device

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"proc"
)

const MiB = 1024 * 1024

// Individual GPU (or the CPU, when the machine has no GPU)
type Device struct {
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	MemTotal uint64 `json:"mem_total"` // in bytes
	MemFree  uint64 `json:"mem_free"`  // in bytes
}

// System Info
type Info struct {
	OS      string     `json:"os"`
	Arch    string     `json:"arch"`
	Devices []Device   `json:"devices"`
	Bench   Benchmarks `json:"bench"` // zero if no benchmark was run
}

// System returns the OS and arch of this machine, with no devices. It needs
// no llama.cpp build, so it is what the build manager uses to pick flags.
// Termux reports "android" (a Go binary built for linux still runs there).
func System() Info {
	info := Info{OS: runtime.GOOS, Arch: runtime.GOARCH}
	if strings.Contains(os.Getenv("PREFIX"), "com.termux") {
		info.OS = "android"
	}
	return info
}

// GetInfo lists the devices and, if benchModel is set, runs the benchmark.
// binDir is llama.cpp's build/bin. Pass benchModel = "" for a cheap probe
// (e.g. before each beacon) and reuse a cached Benchmarks instead.
func GetInfo(ctx context.Context, binDir, benchModel string) (Info, error) {
	info := System()

	devs, err := ListDevices(ctx, binDir)
	if err != nil {
		return info, err
	}
	info.Devices = devs

	if benchModel != "" {
		bench, err := RunBenchmark(ctx, binDir, benchModel)
		if err != nil {
			return info, err
		}
		info.Bench = bench
	}
	return info, nil
}

// ListDevices lists the GPUs that llama.cpp in binDir can use. When there
// is none, the CPU is returned with system RAM (this is what rpc-server
// falls back to).
//
// binDir == "" means llama.cpp is not built yet: only the CPU is returned.
func ListDevices(ctx context.Context, binDir string) ([]Device, error) {
	if binDir == "" {
		if cpu, ok := cpuDevice(); ok {
			return []Device{cpu}, nil
		}
		return nil, nil
	}
	out, err := listOutput(ctx, binDir)
	if err != nil {
		return nil, err
	}
	devs := parseDevices(out)
	if len(devs) == 0 {
		if cpu, ok := cpuDevice(); ok {
			devs = append(devs, cpu)
		}
	}
	return devs, nil
}

// listOutput prints the device list. The host has llama-server, which has
// --list-devices. A worker builds only the RPC server (rpc-server, or
// ggml-rpc-server in newer releases): it has no such flag, but prints the
// same list, CPU included, when asked for a device that does not exist, and
// then exits with 1.
func listOutput(ctx context.Context, binDir string) ([]byte, error) {
	name, args := "llama-server", []string{"--list-devices"}
	for _, rpc := range []string{"rpc-server", "ggml-rpc-server"} {
		if _, err := os.Stat(filepath.Join(binDir, exe(name))); err == nil {
			break
		}
		name, args = rpc, []string{"--device", "orch-list-devices"}
	}
	cmd := proc.Command(ctx, filepath.Join(binDir, name), args...)
	cmd.Stderr = nil // backend start-up chatter, not wanted in the log on every beacon
	out, err := cmd.Output()
	if err != nil && (name == "llama-server" || len(parseDevices(out)) == 0) {
		return nil, fmt.Errorf("%s: list devices: %w", name, err)
	}
	return out, nil
}

func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// "  Vulkan0: Intel(R) UHD Graphics (ICL GT1) (5334 MiB, 2105 MiB free)"
var deviceLine = regexp.MustCompile(`^\s*(\S+): (.*) \((\d+) MiB, (\d+) MiB free\)\s*$`)

func parseDevices(out []byte) []Device {
	var devs []Device
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		m := deviceLine.FindStringSubmatch(sc.Text())
		if m == nil || m[1] == "CPU" { // only the RPC server lists the CPU; it is added from RAM instead
			continue
		}
		total, _ := strconv.ParseUint(m[3], 10, 64)
		free, _ := strconv.ParseUint(m[4], 10, 64)
		devs = append(devs, Device{Name: m[1], Desc: m[2], MemTotal: total * MiB, MemFree: free * MiB})
	}
	return devs
}

// TODO: Should be made OS agnostic
// cpuDevice reads system RAM from /proc/meminfo (Linux and Android).
// Other OSes return false.
func cpuDevice() (Device, bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return Device{}, false
	}
	kb := map[string]uint64{}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line) // "MemAvailable:  1234 kB"
		if len(f) >= 2 {
			v, _ := strconv.ParseUint(f[1], 10, 64)
			kb[strings.TrimSuffix(f[0], ":")] = v
		}
	}
	if kb["MemTotal"] == 0 {
		return Device{}, false
	}
	return Device{
		Name:     "CPU",
		Desc:     fmt.Sprintf("%d threads", runtime.NumCPU()),
		MemTotal: kb["MemTotal"] * 1024,
		MemFree:  kb["MemAvailable"] * 1024,
	}, true
}
