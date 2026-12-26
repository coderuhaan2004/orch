package device

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
)

// Benchmarks holds tokens/s on a small reference model
type Benchmarks struct {
	PP float64 `json:"pp"` // prompt processing, tokens/s
	TG float64 `json:"tg"` // token generation, tokens/s
}

// Kept small so setup finishes in seconds even on phones.
var benchArgs = []string{"-p", "128", "-n", "32", "-r", "2", "-o", "json"}

// RunBenchmark runs `llama-bench -m <model> -p 128 -n 32 -r 2 -o json`.
// llama-bench offloads all layers by default (-ngl 99), so it measures the
// same device rpc-server would use.
func RunBenchmark(ctx context.Context, binDir, model string) (Benchmarks, error) {
	args := append([]string{"-m", model}, benchArgs...)
	out, err := exec.CommandContext(ctx, filepath.Join(binDir, "llama-bench"), args...).Output()
	if err != nil {
		return Benchmarks{}, fmt.Errorf("llama-bench: %w", err)
	}
	return parseBench(out)
}

// llama-bench -o json prints one entry per test: pp has n_gen == 0, tg has n_prompt == 0.
/*
	[
		{ "model_type": "qwen2 0.5B Q4_K_M", "n_prompt": 128, "n_gen": 0,  "avg_ns": 511000000, "avg_ts": 250.5, "stddev_ts": 3.1, ... },
		{ "model_type": "qwen2 0.5B Q4_K_M", "n_prompt": 0,   "n_gen": 32, "avg_ns": 2600000000, "avg_ts": 12.3, "stddev_ts": 0.2, ... }
	]
*/
func parseBench(out []byte) (Benchmarks, error) {
	var tests []struct {
		NPrompt int     `json:"n_prompt"`
		NGen    int     `json:"n_gen"`
		AvgTS   float64 `json:"avg_ts"`
	}
	if err := json.Unmarshal(out, &tests); err != nil {
		return Benchmarks{}, fmt.Errorf("parse llama-bench output: %w", err)
	}
	var b Benchmarks
	for _, t := range tests {
		switch {
		case t.NPrompt > 0 && t.NGen == 0:
			b.PP = t.AvgTS
		case t.NGen > 0 && t.NPrompt == 0:
			b.TG = t.AvgTS
		}
	}
	if b.PP == 0 || b.TG == 0 {
		return b, fmt.Errorf("llama-bench output is missing pp or tg results")
	}
	return b, nil
}
