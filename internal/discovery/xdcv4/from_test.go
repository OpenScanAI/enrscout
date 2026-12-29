package xdcv4

import (
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func TestPingAdvertisesTCPAndUDP(t *testing.T) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	key, _ := crypto.GenerateKey()
	n := Listen(conn, key, nil, 31303)
	defer n.Close()
	f := n.from()
	if f.TCP != 31303 || int(f.UDP) != conn.LocalAddr().(*net.UDPAddr).Port {
		t.Fatalf("from = %+v", f)
	}
}
