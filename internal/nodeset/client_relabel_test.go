package nodeset

import "testing"

// A row stored before a client-name rule existed is relabelled at publish (row build), not only at re-fingerprint.
func TestRowRelabelsStoredClient(t *testing.T) {
	n := &Node{Layer: "el", Client: "XDC", ClientVersion: "v3.0.0-testnet-3-audit"}
	if got := n.row().Client; got != "XDPoSChain" {
		t.Fatalf("row client = %q, want XDPoSChain", got)
	}
}
