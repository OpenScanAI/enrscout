// Package xdcv4 is a minimal discv4 client for XDPoSChain's discovery variant.
//
// XDPoSChain (v2.x) kept go-ethereum 1.8-era discovery but moved the Ping packet from type 1 to
// type 5 (type 1 is "not used by XDPoS discovery v4"); Pong=2, Findnode=3 and Neighbors=4 are
// unchanged, and it has no EIP-868 ENR support. go-ethereum's discover package hard-codes type 1
// and cannot be configured, so this package speaks the variant directly using go-ethereum's v4wire
// payload types, instead of forking the whole discv4 table (v4_udp.go).
//
// It is a crawler, not a DHT member: it keeps no routing table, answers only pings (which the
// remote's endpoint proof requires), and walks the network with FINDNODE queries to random targets.
// Payload encoding follows go-ethereum's v4wire (LGPL-3.0, compatible with this project's licence).
package xdcv4

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/p2p/discover/v4wire"
	"github.com/ethereum/go-ethereum/p2p/enode"
	"github.com/ethereum/go-ethereum/rlp"
)

// Packet types of the XDPoS variant.
const (
	PingLegacy = 1 // standard geth ping; answered if a GP5 peer sends it to us
	Pong       = 2
	Findnode   = 3
	Neighbors  = 4
	PingXDC    = 5
)

const (
	headSize      = 32 + 65 // hash + signature
	expiration    = 20 * time.Second
	respTimeout   = 1 * time.Second
	bondWait      = 1500 * time.Millisecond
	bondValidity  = 20 * time.Minute
	maxKnown      = 20000
	requeryAfter  = 30 * time.Second
	queryWorkers  = 8
	neighborLimit = 16
)

// ErrTimeout is returned when the remote does not answer.
var ErrTimeout = errors.New("xdcv4: no response")

type pending struct {
	id      enode.ID
	kind    byte
	token   []byte // ping hash, for pong
	ch      chan any
	expires time.Time
}

type known struct {
	n         *enode.Node
	lastQuery time.Time
}

// Node is one XDPoS discv4 endpoint on its own UDP socket.
type Node struct {
	conn *net.UDPConn
	priv *ecdsa.PrivateKey
	tcp  uint16 // RLPx port advertised in our pings, so busy XDC peers can dial us back (inbound fingerprint)

	mu       sync.Mutex
	waiting  []*pending
	pongedUs map[enode.ID]time.Time // they answered our ping
	pingedUs map[enode.ID]time.Time // they pinged us (their side's proof for our findnode)
	known    map[enode.ID]*known
	order    []enode.ID
	cursor   int

	out  chan *enode.Node
	quit chan struct{}
	once sync.Once
	wg   sync.WaitGroup
}

// Listen starts the endpoint on conn and walks from the bootnodes. The Node owns conn.
// tcp is the identity's RLPx listen port (0 = none) advertised in each ping's From endpoint.
func Listen(conn *net.UDPConn, key *ecdsa.PrivateKey, bootnodes []*enode.Node, tcp int) *Node {
	n := &Node{
		conn: conn, priv: key, tcp: uint16(tcp),
		pongedUs: map[enode.ID]time.Time{}, pingedUs: map[enode.ID]time.Time{},
		known: map[enode.ID]*known{}, out: make(chan *enode.Node, 1024), quit: make(chan struct{}),
	}
	for _, b := range bootnodes {
		n.add(b)
	}
	n.wg.Add(2)
	go n.readLoop()
	go n.walkLoop()
	return n
}

func (n *Node) Close() {
	n.once.Do(func() {
		close(n.quit)
		n.conn.Close()
		n.wg.Wait()
		close(n.out)
	})
}

// Iterator adapts the discovered-node stream to enode.Iterator.
func (n *Node) Iterator() enode.Iterator { return &iter{n: n} }

type iter struct {
	n   *Node
	cur *enode.Node
}

func (i *iter) Next() bool {
	select {
	case c, ok := <-i.n.out:
		i.cur = c
		return ok
	case <-i.n.quit:
		return false
	}
}
func (i *iter) Node() *enode.Node { return i.cur }
func (i *iter) Close()            { i.n.Close() }

// RequestENR always fails: XDPoSChain v2 has no ENR support.
func (n *Node) RequestENR(*enode.Node) (*enode.Node, error) {
	return nil, errors.New("xdcv4: no ENR support")
}

func (n *Node) add(x *enode.Node) {
	if x == nil || x.IPAddr().IsUnspecified() || !x.IPAddr().IsValid() || x.UDP() == 0 {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if _, ok := n.known[x.ID()]; ok || len(n.known) >= maxKnown {
		return
	}
	n.known[x.ID()] = &known{n: x}
	n.order = append(n.order, x.ID())
}

// Ping sends an XDPoS ping and waits for the matching pong.
func (n *Node) Ping(x *enode.Node) error {
	addr := &net.UDPAddr{IP: x.IP(), Port: x.UDP()}
	to := v4wire.Endpoint{IP: x.IP(), UDP: uint16(x.UDP()), TCP: uint16(x.TCP())}
	req := &v4wire.Ping{
		Version: 4, From: n.from(), To: to,
		Expiration: uint64(time.Now().Add(expiration).Unix()),
	}
	pkt, hash, err := encode(n.priv, PingXDC, req)
	if err != nil {
		return err
	}
	w := n.expect(x.ID(), Pong, hash)
	defer n.unexpect(w)
	if _, err := n.conn.WriteToUDP(pkt, addr); err != nil {
		return err
	}
	select {
	case <-w.ch:
		n.mu.Lock()
		n.pongedUs[x.ID()] = time.Now()
		n.mu.Unlock()
		return nil
	case <-time.After(respTimeout):
		return ErrTimeout
	case <-n.quit:
		return net.ErrClosed
	}
}

// Findnode bonds if needed and asks x for the nodes closest to a random target.
func (n *Node) Findnode(x *enode.Node) ([]*enode.Node, error) {
	n.mu.Lock()
	bonded := time.Since(n.pongedUs[x.ID()]) < bondValidity && time.Since(n.pingedUs[x.ID()]) < bondValidity
	n.mu.Unlock()
	if !bonded {
		if err := n.Ping(x); err != nil {
			return nil, err
		}
		// The remote pings back before it accepts FINDNODE from us; handleRead answers that ping.
		deadline := time.Now().Add(bondWait)
		for time.Now().Before(deadline) {
			n.mu.Lock()
			got := time.Since(n.pingedUs[x.ID()]) < bondValidity
			n.mu.Unlock()
			if got {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	var target v4wire.Pubkey
	if _, err := rand.Read(target[:]); err != nil {
		return nil, err
	}
	pkt, _, err := encode(n.priv, Findnode, &v4wire.Findnode{Target: target, Expiration: uint64(time.Now().Add(expiration).Unix())})
	if err != nil {
		return nil, err
	}
	w := n.expect(x.ID(), Neighbors, nil)
	defer n.unexpect(w)
	if _, err := n.conn.WriteToUDP(pkt, &net.UDPAddr{IP: x.IP(), Port: x.UDP()}); err != nil {
		return nil, err
	}
	var res []*enode.Node
	timeout := time.After(respTimeout)
	for len(res) < neighborLimit {
		select {
		case v := <-w.ch:
			res = append(res, v.([]*enode.Node)...)
		case <-timeout:
			if len(res) == 0 {
				return nil, ErrTimeout
			}
			return res, nil
		case <-n.quit:
			return res, net.ErrClosed
		}
	}
	return res, nil
}

func (n *Node) expect(id enode.ID, kind byte, token []byte) *pending {
	w := &pending{id: id, kind: kind, token: token, ch: make(chan any, 8), expires: time.Now().Add(time.Minute)}
	n.mu.Lock()
	n.waiting = append(n.waiting, w)
	n.mu.Unlock()
	return w
}

func (n *Node) unexpect(w *pending) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for i, x := range n.waiting {
		if x == w {
			n.waiting = append(n.waiting[:i], n.waiting[i+1:]...)
			return
		}
	}
}

func (n *Node) deliver(id enode.ID, kind byte, token []byte, v any) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, w := range n.waiting {
		if w.id == id && w.kind == kind && (w.token == nil || bytes.Equal(w.token, token)) {
			select {
			case w.ch <- v:
			default:
			}
		}
	}
}

func (n *Node) readLoop() {
	defer n.wg.Done()
	buf := make([]byte, 1280)
	for {
		nr, from, err := n.conn.ReadFromUDP(buf)
		if err != nil {
			select {
			case <-n.quit:
				return
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		n.handle(buf[:nr], from)
	}
}

func (n *Node) handle(pkt []byte, from *net.UDPAddr) {
	kind, body, pub, hash, err := decode(pkt)
	if err != nil {
		return
	}
	id := enode.PubkeyToIDV4(pub)
	switch kind {
	case PingXDC, PingLegacy:
		var req v4wire.Ping
		if rlpDecode(body, &req) != nil || v4wire.Expired(req.Expiration) {
			return
		}
		reply, _, err := encode(n.priv, Pong, &v4wire.Pong{
			To: v4wire.NewEndpoint(from.AddrPort(), req.From.TCP), ReplyTok: hash,
			Expiration: uint64(time.Now().Add(expiration).Unix()),
		})
		if err == nil {
			_, _ = n.conn.WriteToUDP(reply, from)
		}
		n.mu.Lock()
		n.pingedUs[id] = time.Now()
		n.mu.Unlock()
	case Pong:
		var req v4wire.Pong
		if rlpDecode(body, &req) != nil || v4wire.Expired(req.Expiration) {
			return
		}
		n.deliver(id, Pong, req.ReplyTok, struct{}{})
	case Neighbors:
		var req v4wire.Neighbors
		if rlpDecode(body, &req) != nil || v4wire.Expired(req.Expiration) {
			return
		}
		var nodes []*enode.Node
		for _, rn := range req.Nodes {
			key, err := v4wire.DecodePubkey(crypto.S256(), rn.ID)
			if err != nil || rn.UDP <= 1024 || len(rn.IP) == 0 || rn.IP.IsUnspecified() {
				continue
			}
			nodes = append(nodes, enode.NewV4(key, rn.IP, int(rn.TCP), int(rn.UDP)))
		}
		n.deliver(id, Neighbors, nil, nodes)
	}
}

// walkLoop feeds known nodes round-robin to a pool of FINDNODE workers.
func (n *Node) walkLoop() {
	defer n.wg.Done()
	work := make(chan *enode.Node)
	var wg sync.WaitGroup
	for i := 0; i < queryWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for x := range work {
				res, err := n.Findnode(x)
				if err != nil {
					slog.Debug("xdc discv4 findnode failed", "node", x.ID().TerminalString(), "err", err)
					continue
				}
				for _, r := range res {
					n.add(r)
					select {
					case n.out <- r:
					default: // consumer is behind; the node stays in the known set
					}
				}
			}
		}()
	}
	defer func() { close(work); wg.Wait() }()
	for {
		x := n.next()
		if x == nil {
			select {
			case <-time.After(200 * time.Millisecond):
				continue
			case <-n.quit:
				return
			}
		}
		select {
		case work <- x:
		case <-n.quit:
			return
		}
	}
}

// next returns the next node not queried for requeryAfter, or nil.
func (n *Node) next() *enode.Node {
	n.mu.Lock()
	defer n.mu.Unlock()
	for range n.order {
		if n.cursor >= len(n.order) {
			n.cursor = 0
		}
		k := n.known[n.order[n.cursor]]
		n.cursor++
		if time.Since(k.lastQuery) >= requeryAfter {
			k.lastQuery = time.Now()
			return k.n
		}
	}
	return nil
}

func rlpDecode(b []byte, v any) error {
	return rlp.NewStream(bytes.NewReader(b), 0).Decode(v)
}

// encode builds hash || signature || type || rlp(body), as v4wire.Encode does but with an explicit type.
func encode(priv *ecdsa.PrivateKey, kind byte, req any) (pkt, hash []byte, err error) {
	b := new(bytes.Buffer)
	b.Write(make([]byte, headSize))
	b.WriteByte(kind)
	if err := rlp.Encode(b, req); err != nil {
		return nil, nil, fmt.Errorf("encode: %w", err)
	}
	pkt = b.Bytes()
	sig, err := crypto.Sign(crypto.Keccak256(pkt[headSize:]), priv)
	if err != nil {
		return nil, nil, err
	}
	copy(pkt[32:], sig)
	hash = crypto.Keccak256(pkt[32:])
	copy(pkt, hash)
	return pkt, hash, nil
}

func decode(pkt []byte) (kind byte, body []byte, pub *ecdsa.PublicKey, hash []byte, err error) {
	if len(pkt) < headSize+1 {
		return 0, nil, nil, nil, errors.New("too small")
	}
	hash, sig, sigdata := pkt[:32], pkt[32:headSize], pkt[headSize:]
	if !bytes.Equal(hash, crypto.Keccak256(pkt[32:])) {
		return 0, nil, nil, nil, errors.New("bad hash")
	}
	raw, err := crypto.Ecrecover(crypto.Keccak256(sigdata), sig)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	pub, err = crypto.UnmarshalPubkey(raw)
	if err != nil {
		return 0, nil, nil, nil, err
	}
	return sigdata[0], sigdata[1:], pub, hash, nil
}

// from is our ping's From endpoint: unspecified IP (the remote uses the packet source), this socket's
// UDP port and the identity's RLPx TCP port. TCP 0 would leave XDPoSChain peers nothing to dial back.
func (n *Node) from() v4wire.Endpoint {
	var udp uint16
	if a, ok := n.conn.LocalAddr().(*net.UDPAddr); ok {
		udp = uint16(a.Port)
	}
	return v4wire.Endpoint{IP: net.IPv4zero.To4(), UDP: udp, TCP: n.tcp}
}
