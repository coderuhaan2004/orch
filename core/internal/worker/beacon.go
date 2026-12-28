package worker

import (
	"encoding/json"
	"net"
	"time"

	"device"
)

// MessageType says what a UDP message is for.
type MessageType string

const (
	MsgInfo   MessageType = "info"   // worker to host, every 2 s
	MsgAllow  MessageType = "allow"  // host to worker: build LlamaTag if needed, then start rpc-server
	MsgReject MessageType = "reject" // host to worker: do not start rpc-server
)

// Message is the one JSON datagram format used in both directions.
type Message struct {
	V       int         `json:"v"`
	Type    MessageType `json:"type"`
	Cluster string      `json:"cluster"`
	TS      int64       `json:"ts"`

	// On MsgInfo: the tag the worker has built ("" = none yet).
	// On MsgAllow: the tag the worker must run.
	LlamaTag string `json:"llama_tag,omitempty"`

	// Set on MsgInfo.
	ID       string       `json:"id,omitempty"`
	Name     string       `json:"name,omitempty"`
	RPCPort  int          `json:"rpc_port,omitempty"`
	Status   string       `json:"status,omitempty"`   // "idle" | "busy"
	Interval int          `json:"interval,omitempty"` // seconds until the next beacon; host expires after 3 missed
	MaxMem   uint64       `json:"max_mem,omitempty"`  // bytes offered to the pool, 0 = no limit
	Info     *device.Info `json:"info,omitempty"`

	// On MsgReject: why the host refused. On MsgInfo with status "failed":
	// why the worker stopped.
	Reason string `json:"reason,omitempty"`
}

// Beacon sends messages to the host and receives its replies on the same
// UDP socket, so the host can answer to the address the beacon came from.
type Beacon struct {
	conn *net.UDPConn
	host *net.UDPAddr
}

// NewBeacon opens a UDP socket on a random local port.
// hostAddr is usually the broadcast address "255.255.255.255:7701".
func NewBeacon(hostAddr string) (*Beacon, error) {
	host, err := net.ResolveUDPAddr("udp4", hostAddr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", nil)
	if err != nil {
		return nil, err
	}
	return &Beacon{conn: conn, host: host}, nil
}

// ListenBeacon opens the host's side: a UDP socket bound to addr
// (usually ":7701") that receives beacons and answers with SendTo.
func ListenBeacon(addr string) (*Beacon, error) {
	local, err := net.ResolveUDPAddr("udp4", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", local)
	if err != nil {
		return nil, err
	}
	return &Beacon{conn: conn}, nil
}

// LocalAddr is the address the socket is bound to.
func (b *Beacon) LocalAddr() *net.UDPAddr { return b.conn.LocalAddr().(*net.UDPAddr) }

// Send sends m to the host address given to NewBeacon.
func (b *Beacon) Send(m Message) error { return b.SendTo(m, b.host) }

// SendTo sends m to any address, e.g. the host answering a worker.
func (b *Beacon) SendTo(m Message, to *net.UDPAddr) error {
	m.V = 1
	m.TS = time.Now().Unix()
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	_, err = b.conn.WriteToUDP(data, to)
	return err
}

// Receive blocks until a valid message arrives. Datagrams that are not
// valid JSON are skipped. Close the beacon to unblock it.
func (b *Beacon) Receive() (Message, *net.UDPAddr, error) {
	buf := make([]byte, 64*1024)
	for {
		n, from, err := b.conn.ReadFromUDP(buf)
		if err != nil {
			return Message{}, nil, err
		}
		var m Message
		if json.Unmarshal(buf[:n], &m) == nil {
			return m, from, nil
		}
	}
}

func (b *Beacon) Close() error { return b.conn.Close() }
