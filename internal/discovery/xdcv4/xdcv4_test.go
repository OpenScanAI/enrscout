package xdcv4

import (
	"net"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/p2p/discover/v4wire"
	"github.com/ethereum/go-ethereum/p2p/enode"
)

func TestEncodeDecodeKinds(t *testing.T) {
	key, _ := crypto.GenerateKey()
	for _, kind := range []byte{PingXDC, PingLegacy} {
		pkt, hash, err := encode(key, kind, &v4wire.Ping{Version: 4, Expiration: uint64(time.Now().Add(time.Minute).Unix())})
		if err != nil {
			t.Fatal(err)
		}
		k, body, pub, h, err := decode(pkt)
		if err != nil || k != kind || string(h) != string(hash) || !pub.Equal(&key.PublicKey) {
			t.Fatalf("kind %d: got kind %d err %v", kind, k, err)
		}
		var ping v4wire.Ping
		if err := rlpDecode(body, &ping); err != nil || ping.Version != 4 {
			t.Fatalf("body: %v %+v", err, ping)
		}
	}
}

// fakeXDC answers like XDPoSChain: type-5 ping -> pong plus a ping back, findnode -> neighbors.
func fakeXDC(t *testing.T, neighbor *enode.Node) (*enode.Node, func()) {
	t.Helper()
	key, _ := crypto.GenerateKey()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	addr := conn.LocalAddr().(*net.UDPAddr)
	go func() {
		buf := make([]byte, 1280)
		for {
			n, from, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			kind, _, _, hash, err := decode(buf[:n])
			if err != nil {
				continue
			}
			exp := uint64(time.Now().Add(time.Minute).Unix())
			switch kind {
			case PingXDC: // a type-1 ping is ignored, like the real client
				pong, _, _ := encode(key, Pong, &v4wire.Pong{ReplyTok: hash, Expiration: exp})
				conn.WriteToUDP(pong, from)
				ping, _, _ := encode(key, PingXDC, &v4wire.Ping{Version: 4, Expiration: exp})
				conn.WriteToUDP(ping, from)
			case Findnode:
				nb := v4wire.Neighbors{Expiration: exp, Nodes: []v4wire.Node{{
					IP: neighbor.IP(), UDP: uint16(neighbor.UDP()), TCP: uint16(neighbor.TCP()), ID: v4wire.EncodePubkey(neighbor.Pubkey()),
				}}}
				pkt, _, _ := encode(key, Neighbors, &nb)
				conn.WriteToUDP(pkt, from)
			}
		}
	}()
	return enode.NewV4(&key.PublicKey, addr.IP, addr.Port, addr.Port), func() { conn.Close() }
}

func TestPingBondAndFindnode(t *testing.T) {
	nk, _ := crypto.GenerateKey()
	neighbor := enode.NewV4(&nk.PublicKey, net.IPv4(8, 8, 8, 8), 30303, 30303)
	remote, stop := fakeXDC(t, neighbor)
	defer stop()

	key, _ := crypto.GenerateKey()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	n := Listen(conn, key, nil, 0)
	defer n.Close()
	if err := n.Ping(remote); err != nil {
		t.Fatalf("ping: %v", err)
	}
	res, err := n.Findnode(remote)
	if err != nil || len(res) != 1 || res[0].ID() != neighbor.ID() {
		t.Fatalf("findnode: %v %v", res, err)
	}
	// A silent remote times out.
	silent, stop2 := fakeXDC(t, neighbor)
	stop2()
	if err := n.Ping(silent); err == nil {
		t.Error("ping to a closed port succeeded")
	}
}
