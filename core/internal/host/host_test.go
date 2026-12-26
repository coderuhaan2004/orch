package host

import (
	"context"
	"testing"
	"time"

	"device"
	"worker"
)

// A worker's beacon on loopback shows up in Workers, and other clusters are ignored.
func TestRunRegistersWorkers(t *testing.T) {
	h, err := New(Config{Cluster: "home", ListenAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go h.Run(ctx)

	b, err := worker.NewBeacon(h.beacon.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	info := &device.Info{Devices: []device.Device{{Name: "CUDA0"}}}
	b.Send(worker.Message{Type: worker.MsgInfo, Cluster: "other", ID: "x", Name: "x"})
	b.Send(worker.Message{Type: worker.MsgInfo, Cluster: "home", ID: "w1", Name: "pc", RPCPort: 50052, Status: "idle", Info: info})

	deadline := time.Now().Add(2 * time.Second)
	for len(h.Workers()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	ws := h.Workers()
	if len(ws) != 1 || ws[0].ID != "w1" {
		t.Fatalf("got %+v, want only w1", ws)
	}
	if got := ws[0].RPCAddr(); got != "127.0.0.1:50052" {
		t.Errorf("RPCAddr = %s", got)
	}
}
