package clientname

import "testing"

func TestCanonical(t *testing.T) {
	cases := []struct {
		layer, input, want string
	}{
		{"el", "erigon", "Erigon"},
		{"el", "go-ethereum", "Geth"},
		{"el", "op-geth", "OP-Geth"},
		{"el", "nimbus-eth1", "Nimbus"},
		{"cl", "erigon", "Caplin"},
		{"cl", "TEKU", "Teku"},
		{"cl", "ethlambda", "Ethlambda"},
		{"cl", "nethermind", "Nethermind"},
		{"unknown", " custom ", "custom"},
	}
	for _, tc := range cases {
		if got := Canonical(tc.layer, tc.input); got != tc.want {
			t.Errorf("Canonical(%q, %q) = %q, want %q", tc.layer, tc.input, got, tc.want)
		}
	}
}

func TestExecutionVersionDistinguishesOPGeth(t *testing.T) {
	cases := []struct {
		name, version, want string
	}{
		{"Geth", "v1.101408.0-stable-5c2e7586", "OP-Geth"},
		{"go-ethereum", "1.101603.5", "OP-Geth"},
		{"Geth", "v1.17.4-stable", "Geth"},
		{"Geth", "v1.10140.0", "Geth"},
	}
	for _, tc := range cases {
		if got := ExecutionVersion(tc.name, tc.version); got != tc.want {
			t.Errorf("ExecutionVersion(%q, %q) = %q, want %q", tc.name, tc.version, got, tc.want)
		}
	}
}

func TestNimbusExecutionClientAlias(t *testing.T) {
	if got := ExecutionVersion("NimbusExecutionClient", ""); got != "Nimbus" {
		t.Errorf("ExecutionVersion(NimbusExecutionClient) = %q, want Nimbus", got)
	}
}

func TestRecognized(t *testing.T) {
	cases := []struct {
		layer, name string
		want        bool
	}{
		{"el", "Geth", true},
		{"el", "Nethermind", true},
		{"el", "Nimbus", true},
		{"cl", "Nimbus", true},
		{"cl", "Lighthouse", true},
		{"cl", "Caplin", true},
		{"cl", "Nethermind", true},
		{"cl", "Ethlambda", true},
		{"el", "Ethlambda", false},
		{"cl", "Besu", false},
		{"el", "Lighthouse", false},
		{"", "Geth", false},
		{"el", "OP-Geth", false},
		{"cl", "hermes", false},
		{"cl", "rust-libp2p", false},
		{"el", "", false},
		{"cl", "Other", false},
	}
	for _, tc := range cases {
		if got := Recognized(tc.layer, tc.name); got != tc.want {
			t.Errorf("Recognized(%q, %q) = %v, want %v", tc.layer, tc.name, got, tc.want)
		}
	}
}

func TestExecutionVersionXDC(t *testing.T) {
	cases := []struct {
		name, version, want string
	}{
		{"XDC", "v2.7.1-stable", "XDPoSChain"},
		{"xone", "v0.2.21-e10d1dba-25122026", "xOne"},
		{"xOnePy", "v0.1.3-016023c5-25122026", "xOnePy"},
		{"xOneTS", "v0.2.2-0204a3e6-25122026", "xOneTS"},
		{"XDC", "v3.0.0-testnet-3-audit", "XDPoSChain"},
		{"XDC", "v2.6.8", "XDPoSChain"},
		{"XDC", "v2.7.0", "XDPoSChain"},
		{"XDC", "v2.7.1-stable-68b00c7e", "XDPoSChain"},
		{"xdc", "2.7.1", "XDPoSChain"},
		{"XDC", "v1.17.11-xdc.30-6ac780e6-20261219", "XDC-Geth"},
		{"XDC", "v1.17.10-xdc.28-6ac780e6-20261219", "XDC-Geth"},
		{"XDC", "v1.17.10", "XDC"},
		{"XDC", "", "XDC"},
		{"XDC", "v3.0.0-testnet-3-audit", "XDPoSChain"},
		{"XDC", "v3.0.0", "XDPoSChain"},
		{"XDC", "v4.0.0", "XDC"},
		{"XDC", "nightly", "XDC"},
		{"Erigon", "v3.0.0", "Erigon"},
		{"Reth", "v2.0.0", "Reth"},
		{"Besu", "v2.0.0", "Besu"},
		{"Geth", "v1.17.11-xdc.30", "Geth"},
		{"Nethermind", "v1.36.0", "Nethermind"},
	}
	for _, tc := range cases {
		if got := ExecutionVersion(tc.name, tc.version); got != tc.want {
			t.Errorf("ExecutionVersion(%q, %q) = %q, want %q", tc.name, tc.version, got, tc.want)
		}
		if got := CanonicalVersion("el", tc.name, tc.version); got != tc.want {
			t.Errorf("CanonicalVersion(el, %q, %q) = %q, want %q", tc.name, tc.version, got, tc.want)
		}
	}
	for _, name := range []string{"XDPoSChain", "XDC-Geth", "XDC"} {
		if !Recognized("el", name) || Recognized("cl", name) {
			t.Errorf("Recognized(%q) wrong", name)
		}
	}
}
