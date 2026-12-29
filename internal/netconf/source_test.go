package netconf

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

func restoreRegistry(t *testing.T) {
	t.Helper()
	saved := registry
	t.Cleanup(func() { registry = saved })
	old := sourceRetryDelay
	sourceRetryDelay = time.Millisecond
	t.Cleanup(func() { sourceRetryDelay = old })
}

const goodEnode = "enode://053ba696174e7f115e38f0e3963d0035ac20dc18e9a5c5873f9e90fe338d777f726d68d053c987416ec0bd97d4d818c59a8a23bc9ea854069ea2310846e27e7d@162.250.189.221:30303"
const otherEnode = "enode://0857894c01314e75520fbdb7e37869666f230c8ab96c0e3067561077209e8f48a9cefb3a71c3c8094448629c152f22c2e5e66bb7ed2c38bfbd9f24941f571beb@103.7.54.103:30303"
const custGenesis = "0x" + "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff"

const sampleJSON = `{"success":true,"generatedAt":"2026-12-29T00:00:00Z","networks":[
 {"network":"mainnet","chainId":50,"name":"XDC Mainnet","genesisHash":null,"nodeCount":32},
 {"network":"apothem","chainId":51,"name":"XDC Apothem","genesisHash":"0xbdea512b4f12ff1135ec92c00dc047ffb93890c2ea1aa0eefe9b013d80640075","nodeCount":10,"bootnodes":["` + otherEnode + `","enode://bad","` + goodEnode + `"]},
 {"network":"chain-5051","chainId":5051,"name":"QNet","genesisHash":"` + custGenesis + `","nodeCount":50,"bootnodes":["` + goodEnode + `"]},
 {"network":"chain-5150","chainId":5150,"name":"nogenesis","genesisHash":null,"nodeCount":99,"bootnodes":["` + goodEnode + `"]},
 {"network":"devnet","chainId":551,"name":"dev","genesisHash":null,"nodeCount":1}]}`

func TestLoadSourceAuthHeader(t *testing.T) {
	for _, token := range []string{"", "s3cret"} {
		var gotAuth, gotPath string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
			_, _ = w.Write([]byte(sampleJSON))
		}))
		nets, err := LoadSource(context.Background(), srv.URL, token)
		srv.Close()
		if err != nil || len(nets) != 5 {
			t.Fatalf("LoadSource: %d, %v", len(nets), err)
		}
		want := ""
		if token != "" {
			want = "Bearer " + token
		}
		if gotAuth != want || gotPath != "/api/v1/networks" {
			t.Errorf("auth %q path %q, want %q /api/v1/networks", gotAuth, gotPath, want)
		}
		if nets[0].Bootnodes != nil || nets[0].GenesisHash != nil {
			t.Errorf("mainnet entry should carry no bootnodes/genesis: %+v", nets[0])
		}
	}
}

func TestLoadSourceFileAndFailure(t *testing.T) {
	restoreRegistry(t)
	path := filepath.Join(t.TempDir(), "n.json")
	if err := os.WriteFile(path, []byte(sampleJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if nets, err := LoadSource(context.Background(), path, "tok"); err != nil || len(nets) != 5 {
		t.Fatalf("file source: %d, %v", len(nets), err)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()
	before := Names()
	err := ApplySource(context.Background(), srv.URL, "s3cret")
	if err == nil || calls.Load() != 3 {
		t.Fatalf("down source: err=%v calls=%d, want an error after 3 attempts", err, calls.Load())
	}
	if contains := slices.Equal(before, Names()); !contains {
		t.Error("registry changed despite a failed source")
	}
	for _, bad := range []string{`{"success":false,"networks":[]}`, `{"success":true,"networks":[]}`, `nope`} {
		if _, err := parseSource([]byte(bad)); err == nil {
			t.Errorf("parseSource(%q) accepted", bad)
		}
	}
}

func TestUseSourceMergesStaticXDCByChainID(t *testing.T) {
	restoreRegistry(t)
	src, err := parseSource([]byte(sampleJSON))
	if err != nil {
		t.Fatal(err)
	}
	if err := UseSource(src); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mainnet", "apothem", "devnet", "chain-5051", "chain-5150"}; !slices.Equal(Names(), want) {
		t.Fatalf("Names() = %v, want %v (chain id order, no Ethereum networks)", Names(), want)
	}
	m, _ := Get("mainnet")
	if m.NetworkID != 50 || m.GenesisHash() != common.HexToHash("0x4a9d748bd78a8d0385b67788c2435dcdb914f98a96250b68863a1f8b7642d6b1") {
		t.Errorf("mainnet not merged with static XDC: %d %s", m.NetworkID, m.GenesisHash())
	}
	if got := Classify(forkidWith(0x44, 0xf5, 0x26, 0x82)); got != "mainnet" {
		t.Errorf("Classify(44f52682) = %q", got)
	}
	if nodes, err := Bootnodes("mainnet"); err != nil || len(nodes) != 60 {
		t.Errorf("mainnet bootnodes = %d, %v, want the 60 static ones", len(nodes), err)
	}
	// Source ∪ static, deduped, bad enode skipped: 28 static apothem + otherEnode + goodEnode.
	if nodes, err := Bootnodes("apothem"); err != nil || len(nodes) != 30 {
		t.Errorf("apothem bootnodes = %d, %v, want 30", len(nodes), err)
	}
	if _, err := Get("xdc"); err == nil {
		t.Error("built-in xdc name must not be registered when a source is used")
	}
	if _, err := Get("hoodi"); err == nil {
		t.Error("Ethereum networks must not be registered when a source is used")
	}
	if got := Classify(forkidWith(1, 2, 3, 4)); got != "" {
		t.Errorf("unknown fork hash classified as %q", got)
	}
}

func TestSourceStatusClassification(t *testing.T) {
	restoreRegistry(t)
	src, _ := parseSource([]byte(sampleJSON))
	if err := UseSource(src); err != nil {
		t.Fatal(err)
	}
	other := common.Hash{0xaa}
	for _, tc := range []struct {
		id      uint64
		genesis common.Hash
		want    string
	}{
		{5051, common.HexToHash(custGenesis), "chain-5051"},
		{5051, other, ""},           // has a genesis: it must match
		{5150, other, "chain-5150"}, // no genesis: any genesis accepted
		{5150, common.Hash{}, "chain-5150"},
		{50, common.HexToHash("0x4a9d748bd78a8d0385b67788c2435dcdb914f98a96250b68863a1f8b7642d6b1"), "mainnet"},
		{50, other, ""},
		{9999, other, ""},
	} {
		if got := ClassifyStatus(tc.id, tc.genesis); got != tc.want {
			t.Errorf("ClassifyStatus(%d, %x) = %q, want %q", tc.id, tc.genesis[:2], got, tc.want)
		}
	}
	for _, name := range Names() {
		n, _ := Get(name)
		n.CurrentForkID()
		if _, err := ScheduleAt(name, time.Now()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSelectAdvertiserNetworks(t *testing.T) {
	restoreRegistry(t)
	src, _ := parseSource([]byte(sampleJSON))
	if err := UseSource(src); err != nil {
		t.Fatal(err)
	}
	// Eligible (genesis + bootnodes): mainnet (static), apothem (static), chain-5051. chain-5150 has no genesis, devnet neither.
	if got := SelectAdvertiserNetworks(8); !slices.Equal(got, []string{"mainnet", "apothem", "chain-5051"}) {
		t.Errorf("max 8 = %v", got)
	}
	if got := SelectAdvertiserNetworks(3); len(got) != 3 {
		t.Errorf("max 3 = %v", got)
	}
	// Mainnet and apothem are always included, even above the cap.
	if got := SelectAdvertiserNetworks(1); !slices.Equal(got, []string{"mainnet", "apothem"}) {
		t.Errorf("max 1 = %v", got)
	}
	if extra := ExtraBootnodes([]string{"mainnet", "apothem", "chain-5051"}); len(extra) != 1 {
		t.Errorf("extra bootnodes (chain-5150, deduped against nothing else) = %d", len(extra))
	}
	if err := UseSource([]SourceNetwork{{Network: "../x", ChainID: 1}}); err == nil {
		t.Error("unsafe network name accepted")
	}
	if err := UseSource([]SourceNetwork{{Network: "a", ChainID: 1}, {Network: "a", ChainID: 2}}); err == nil {
		t.Error("duplicate name accepted")
	}
}

func TestBuiltinRegistryUnchangedWithoutSource(t *testing.T) {
	if want := []string{"mainnet", "hoodi", "sepolia", "xdc", "apothem"}; !slices.Equal(Names(), want) {
		t.Errorf("default registry = %v, want %v", Names(), want)
	}
}
