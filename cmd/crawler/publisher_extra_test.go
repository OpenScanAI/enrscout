package main

import (
	"testing"

	"github.com/MysticRyuujin/enrscout/internal/snapshot"
)

func TestExtraNetworksAreExemptFromPublishGuards(t *testing.T) {
	prev := &snapshot.Manifest{Networks: map[string]snapshot.NetworkSnapshot{
		"mainnet":    {NodeCount: 10, CurrentNodeCount: 10},
		"chain-5051": {NodeCount: 100, CurrentNodeCount: 100},
	}}
	cur := &snapshot.Manifest{Networks: map[string]snapshot.NetworkSnapshot{
		"mainnet": {NodeCount: 10, CurrentNodeCount: 10},
		// chain-5051 collapsed to nothing and is not even in the manifest.
	}}
	p := &publisher{networks: []string{"mainnet"}, extraNetworks: []string{"chain-5051"}}
	if reason := belowFloor(cur, p.networks, 1); reason != "" {
		t.Errorf("floor tripped by an extra network: %s", reason)
	}
	if reason := shrankTooMuch(p.guarded(prev), cur, 50); reason != "" {
		t.Errorf("shrink guard tripped by an extra network: %s", reason)
	}
	// Guarded networks keep their protection, and no extras means the previous manifest is untouched.
	cur.Networks["mainnet"] = snapshot.NetworkSnapshot{NodeCount: 1, CurrentNodeCount: 1}
	if reason := shrankTooMuch(p.guarded(prev), cur, 50); reason == "" {
		t.Error("shrink of an advertised network was not caught")
	}
	if q := (&publisher{networks: []string{"mainnet"}}); q.guarded(prev) != prev {
		t.Error("without extras guarded must return prev unchanged")
	}
}
