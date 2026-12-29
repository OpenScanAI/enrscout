package netconf

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/forkid"
)

func TestXDCClassification(t *testing.T) {
	if got := Classify(forkid.ID{Hash: [4]byte{0x44, 0xf5, 0x26, 0x82}, Next: 99999999999}); got != "xdc" {
		t.Errorf("Classify(xdc forkid) = %q", got)
	}
	if got := Classify(forkid.ID{Hash: [4]byte{1, 2, 3, 4}}); got != "" {
		t.Errorf("Classify(unknown) = %q", got)
	}
	for name, tc := range map[string]struct {
		id      uint64
		genesis string
	}{
		"xdc":     {50, "0x4a9d748bd78a8d0385b67788c2435dcdb914f98a96250b68863a1f8b7642d6b1"},
		"apothem": {51, "0xbdea512b4f12ff1135ec92c00dc047ffb93890c2ea1aa0eefe9b013d80640075"},
	} {
		if got := ClassifyStatus(tc.id, common.HexToHash(tc.genesis)); got != name {
			t.Errorf("ClassifyStatus(%d) = %q, want %q", tc.id, got, name)
		}
		if got := ClassifyStatus(tc.id, common.Hash{1}); got != "" {
			t.Errorf("wrong genesis classified as %q", got)
		}
	}
	if got := ClassifyStatus(1, common.HexToHash("0x4a9d748bd78a8d0385b67788c2435dcdb914f98a96250b68863a1f8b7642d6b1")); got != "" {
		t.Errorf("xdc genesis with mainnet id classified as %q", got)
	}
	if _, err := ParseNetworkList("mainnet,xdc,apothem"); err != nil {
		t.Error(err)
	}
	if got := Names()[:3]; got[0] != "mainnet" || got[1] != "hoodi" || got[2] != "sepolia" {
		t.Errorf("Ethereum networks must stay first, got %v", got)
	}
}

// Every public netconf entry point must tolerate a network with no ChainConfig and no CL.
func TestEveryNetworkSupportsEveryPublicFunction(t *testing.T) {
	at := time.Now()
	for _, name := range Names() {
		n, err := Get(name)
		if err != nil {
			t.Fatal(err)
		}
		id := n.CurrentForkIDAt(at)
		n.RefreshClassifyWindowAt(at)
		n.Matches(id)
		n.IsCurrentForkAt("44f52682", at)
		n.GenesisHash()
		if n.GenesisDifficulty().Sign() <= 0 {
			t.Errorf("%s: non-positive genesis difficulty", name)
		}
		IsCurrentForkAt(name, "44f52682", at)
		IsCanonicalForkCompatibleAt(name, "44f52682", 0, at)
		RowForkCurrentAt("el", name, "44f52682", 0, at)
		RowForkCurrentAt("cl", name, "44f52682", 0, at)
		IsCurrentCLForkAt(name, "44f52682", at)
		if _, _, err := ForkEraTokenAt(at, name); err != nil {
			t.Errorf("%s: ForkEraTokenAt: %v", name, err)
		}
		if _, _, err := ForkEraTokenAt(at); err != nil {
			t.Errorf("ForkEraTokenAt(all): %v", err)
		}
		target, err := ForkTargetAt(name, at)
		if err != nil {
			t.Errorf("%s: ForkTargetAt: %v", name, err)
		}
		if _, err := LayerForkTargetsAt(name, at); err != nil {
			t.Errorf("%s: LayerForkTargetsAt: %v", name, err)
		}
		if _, err := ScheduleAt(name, at); err != nil {
			t.Errorf("%s: ScheduleAt: %v", name, err)
		}
		ReadinessAt(target, name, ReadinessEvidence{}, at)
		NoticesAt(name, at)
		ClientReleasesAt(name, target)
		CancelledForkActivatedBetween(name, "el", at.Add(-time.Hour), at)
		_ = HasCL(name)
		_, _ = CLForkStateAt(name, at)
		_, _ = SecondsPerSlot(name)
		if nodes, err := Bootnodes(name); err != nil || len(nodes) == 0 {
			t.Errorf("%s: Bootnodes: %d, %v", name, len(nodes), err)
		}
		_, _ = CLBootnodes(name)
	}
	for _, name := range []string{"xdc", "apothem"} {
		if HasCL(name) {
			t.Errorf("%s must have no CL", name)
		}
		if nodes, err := CLBootnodes(name); err != nil || len(nodes) != 0 {
			t.Errorf("%s CLBootnodes = %d, %v", name, len(nodes), err)
		}
		if got := ForkTargetPhase(t, name, at); got != PhaseNone {
			t.Errorf("%s fork phase = %v, want none", name, got)
		}
	}
	xdc, _ := Get("xdc")
	if xdc.CurrentForkID().Hash != [4]byte{0x44, 0xf5, 0x26, 0x82} {
		t.Errorf("xdc current fork id = %v", xdc.CurrentForkID())
	}
	if apothem, _ := Get("apothem"); apothem.CurrentForkID() != (forkid.ID{}) {
		t.Errorf("apothem current fork id = %v", apothem.CurrentForkID())
	}
}

func ForkTargetPhase(t *testing.T, name string, at time.Time) string {
	t.Helper()
	target, err := ForkTargetAt(name, at)
	if err != nil {
		t.Fatal(err)
	}
	return target.Phase()
}

func forkidWith(a, b, c, d byte) forkid.ID { return forkid.ID{Hash: [4]byte{a, b, c, d}} }
