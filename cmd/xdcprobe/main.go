// Command xdcprobe checks XDPoS discv4 reachability and RLPx Status classification of live nodes:
//
//	xdcprobe enode://...@ip:port [more enodes]
//
// For each enode it sends an XDPoS ping and a FINDNODE (the standard-ping result is not shown), then runs
// the RLPx Hello + eth Status fingerprint.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/p2p/enode"

	"github.com/MysticRyuujin/enrscout/internal/discovery/xdcv4"
	"github.com/MysticRyuujin/enrscout/internal/enrich"
	"github.com/MysticRyuujin/enrscout/internal/netconf"
)

func main() {
	key, _ := crypto.GenerateKey()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	d := xdcv4.Listen(conn, key, nil, 0)
	defer d.Close()
	fp, err := enrich.NewFingerprinterWithPolicy(10*time.Second, 4, key, false)
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
	local, _ := netconf.Get("xdc")
	for _, raw := range os.Args[1:] {
		n, err := enode.Parse(enode.ValidSchemes, raw)
		if err != nil {
			fmt.Println(raw, "parse:", err)
			continue
		}
		fmt.Printf("== %s@%s\n", n.ID().TerminalString(), n.IPAddr())
		t := time.Now()
		fmt.Printf("  xdc ping:     %v (%s)\n", d.Ping(n), time.Since(t).Round(time.Millisecond))
		res, err := d.Findnode(n)
		fmt.Printf("  xdc findnode: %d nodes, err=%v\n", len(res), err)
		r, err := fp.ProbeStatus(context.Background(), n, local)
		fmt.Printf("  rlpx status:  client=%q version=%q network=%q caps=%q err=%v\n", r.Client, r.Version, r.Network, r.Caps, err)
	}
}
