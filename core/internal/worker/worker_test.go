package worker

import (
	"context"
	"net"
	"testing"
)

// A fake host on loopback receives the beacon and replies to its source address.
func TestWaitForHost(t *testing.T) {
	for name, reply := range map[string]Message{
		"allow":  {Type: MsgAllow, Cluster: "home", LlamaTag: "b1234"},
		"reject": {Type: MsgReject, Cluster: "home", Reason: "full"},
	} {
		t.Run(name, func(t *testing.T) {
			host, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer host.Close()

			b, err := NewBeacon(host.LocalAddr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			w := &Worker{cfg: Config{Cluster: "home"}, beacon: b}

			if err := b.Send(w.infoMessage()); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 64*1024)
			_, from, err := host.ReadFromUDP(buf)
			if err != nil {
				t.Fatal(err)
			}

			// A message from another cluster must be ignored.
			other := &Beacon{conn: host, host: from}
			other.Send(Message{Type: MsgAllow, Cluster: "other"})
			other.Send(reply)

			m, err := w.waitForHost(context.Background())
			if (reply.Type == MsgAllow) != (err == nil) {
				t.Errorf("reply %s: got err %v", reply.Type, err)
			}
			if reply.Type == MsgAllow && m.LlamaTag != "b1234" {
				t.Errorf("tag = %q, want b1234", m.LlamaTag)
			}
		})
	}
}
