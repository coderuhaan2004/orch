package cluster

import (
	"reflect"
	"strings"
	"testing"

	"device"
)

const GiB = 1024 * device.MiB

func member(id string, max uint64, free ...uint64) Member {
	m := Member{ID: id, Name: id, Addr: id + ":50052", MaxMem: max}
	for i, f := range free {
		m.Info.Devices = append(m.Info.Devices, device.Device{Name: "GPU" + string(rune('0'+i)), MemFree: f})
	}
	return m
}

func TestSplit(t *testing.T) {
	gpu := []device.Device{{Name: "CUDA0", MemFree: 8 * GiB}}
	cpu := []device.Device{{Name: "CPU", MemFree: 16 * GiB}}

	tests := []struct {
		name      string
		model     uint64
		sel       Selection
		members   []Member
		local     []device.Device
		wantDevs  []Device
		wantSplit []float64 // nil = must fail
	}{
		{"split by free memory", 4 * GiB, Selection{IncludeLocal: true},
			[]Member{member("a", 0, 8*GiB)}, gpu,
			[]Device{{"a", "GPU0"}, {"", "CUDA0"}}, []float64{0.5, 0.5}},
		{"host GPU excluded gets 0", 4 * GiB, Selection{},
			[]Member{member("a", 0, 6*GiB), member("b", 0, 2*GiB)}, gpu,
			[]Device{{"a", "GPU0"}, {"b", "GPU0"}, {"", "CUDA0"}}, []float64{0.75, 0.25, 0}},
		{"host CPU is not an entry", 4 * GiB, Selection{IncludeLocal: true},
			[]Member{member("a", 0, 6*GiB)}, cpu,
			[]Device{{"a", "GPU0"}}, []float64{1}},
		{"max_mem caps the worker", 4 * GiB, Selection{IncludeLocal: true},
			[]Member{member("a", 8*GiB, 16*GiB)}, gpu,
			[]Device{{"a", "GPU0"}, {"", "CUDA0"}}, []float64{0.5, 0.5}},
		{"does not fit", 10 * GiB, Selection{},
			[]Member{member("a", 0, 4*GiB, 4*GiB)}, nil, nil, nil},
		{"manual split over memory", 4 * GiB, Selection{TensorSplit: []float64{1, 0}},
			[]Member{member("a", 0, 2*GiB), member("b", 0, 8*GiB)}, nil, nil, nil},
		{"manual split of wrong length", GiB, Selection{TensorSplit: []float64{1}},
			[]Member{member("a", 0, GiB, GiB)}, nil, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			devs, ts, err := split(tt.model, tt.sel, tt.members, tt.local)
			if tt.wantSplit == nil {
				if err == nil {
					t.Errorf("expected an error, got split %v", ts)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(devs, tt.wantDevs) || !reflect.DeepEqual(ts, tt.wantSplit) {
				t.Errorf("got %v %v, want %v %v", devs, ts, tt.wantDevs, tt.wantSplit)
			}
		})
	}
}

func TestArgs(t *testing.T) {
	cfg := Config{ModelPath: "/m/q.gguf", Host: "127.0.0.1", Port: 8080, TensorSplit: []float64{0.6, 0.4}}
	sel := Selection{CtxSize: 4096, ExtraArgs: []string{"--jinja"}}
	got := strings.Join(args(cfg, sel, []Member{member("a", 0), member("b", 0)}), " ")
	want := "-m /m/q.gguf --host 127.0.0.1 --port 8080 -ngl 999 --rpc a:50052,b:50052 --tensor-split 0.6,0.4 --ctx-size 4096 --jinja"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestDeviceList(t *testing.T) {
	members := []Member{{ID: "w1", Addr: "10.0.0.2:50052"}, {ID: "w2", Addr: "10.0.0.3:50052"}}
	devs := []Device{{Member: "w1", Name: "Vulkan0"}, {Member: "w2", Name: "CPU"}, {Name: "Vulkan0"}}
	if got, want := deviceList(devs, members), "RPC[10.0.0.2:50052],RPC[10.0.0.3:50052],Vulkan0"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	two := []Device{{Member: "w1", Name: "CUDA0"}, {Member: "w1", Name: "CUDA1"}}
	if got := deviceList(two, members); got != "" {
		t.Errorf("a worker with two devices must give no list, got %q", got)
	}
}
