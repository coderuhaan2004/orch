package device

import (
	"reflect"
	"testing"
)

// Format comes from llama.cpp common/arg.cpp: "  %s: %s (%zu MiB, %zu MiB free)\n".
// If a new llama_tag changes it, these tests should fail.
func TestParseDevices(t *testing.T) {
	tests := []struct {
		name string
		out  string
		want []Device
	}{
		{
			name: "description with its own parentheses",
			out:  "Available devices:\n  Vulkan0: Intel(R) UHD Graphics (ICL GT1) (5334 MiB, 2105 MiB free)\n",
			want: []Device{{Name: "Vulkan0", Desc: "Intel(R) UHD Graphics (ICL GT1)", MemTotal: 5334 * MiB, MemFree: 2105 * MiB}},
		},
		{
			name: "several devices keep their order",
			out: "Available devices:\n" +
				"  CUDA0: NVIDIA GeForce RTX 3060 (12288 MiB, 11000 MiB free)\n" +
				"  CUDA1: NVIDIA GeForce RTX 3090 (24576 MiB, 24000 MiB free)\n",
			want: []Device{
				{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 3060", MemTotal: 12288 * MiB, MemFree: 11000 * MiB},
				{Name: "CUDA1", Desc: "NVIDIA GeForce RTX 3090", MemTotal: 24576 * MiB, MemFree: 24000 * MiB},
			},
		},
		{
			name: "no devices",
			out:  "Available devices:\n  (none)\n",
			want: nil,
		},
		{
			name: "noise lines are ignored",
			out: "ggml_vulkan: Found 1 Vulkan devices:\n\n" +
				"Available devices:\n" +
				"  Metal: Apple M2 (16384 MiB, 12000 MiB free)\n" +
				"some trailing log line\n",
			want: []Device{{Name: "Metal", Desc: "Apple M2", MemTotal: 16384 * MiB, MemFree: 12000 * MiB}},
		},
		{
			name: "RPC server list, CPU left out",
			out: "error: unknown device: orch-list-devices\navailable devices:\n" +
				"  Vulkan0: Intel(R) UHD Graphics (ICL GT1) (5334 MiB, 2690 MiB free)\n" +
				"  CPU: Intel(R) Core(TM) i5-1035G1 CPU @ 1.00GHz (7112 MiB, 7112 MiB free)\n",
			want: []Device{{Name: "Vulkan0", Desc: "Intel(R) UHD Graphics (ICL GT1)", MemTotal: 5334 * MiB, MemFree: 2690 * MiB}},
		},
		{
			name: "windows line endings",
			out:  "Available devices:\r\n  CUDA0: NVIDIA GeForce RTX 4070 (12282 MiB, 10900 MiB free)\r\n",
			want: []Device{{Name: "CUDA0", Desc: "NVIDIA GeForce RTX 4070", MemTotal: 12282 * MiB, MemFree: 10900 * MiB}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseDevices([]byte(tt.out))
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseBench(t *testing.T) {
	ok := `[{"n_prompt":128,"n_gen":0,"avg_ts":250.5},{"n_prompt":0,"n_gen":32,"avg_ts":12.3}]`
	got, err := parseBench([]byte(ok))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Benchmarks{PP: 250.5, TG: 12.3}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}

	for name, out := range map[string]string{
		"missing tg":   `[{"n_prompt":128,"n_gen":0,"avg_ts":250.5}]`,
		"invalid json": `not json`,
	} {
		if _, err := parseBench([]byte(out)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
