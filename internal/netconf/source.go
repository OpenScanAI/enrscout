package netconf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/p2p/enode"
)

// SourceNetwork is one entry of a SkyNet-style GET /api/v1/networks response.
type SourceNetwork struct {
	Network     string   `json:"network"`
	ChainID     uint64   `json:"chainId"`
	Name        string   `json:"name"`
	GenesisHash *string  `json:"genesisHash"`
	NodeCount   uint64   `json:"nodeCount"`
	Bootnodes   []string `json:"bootnodes"` // present only for authenticated calls
}

type sourceResponse struct {
	Success  bool            `json:"success"`
	Networks []SourceNetwork `json:"networks"`
}

const (
	sourceTimeout  = 15 * time.Second
	sourceAttempts = 3
	sourceMaxBody  = 8 << 20
)

// sourceRetryDelay is a variable so tests do not sleep.
var sourceRetryDelay = 2 * time.Second

// Names become state paths and metric labels, so they are restricted.
var sourceNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// LoadSource fetches the network list from an http(s) base URL (the /api/v1/networks path is added
// unless present) or reads it from a file. The token, if any, is sent as a bearer header to http(s)
// sources only and is never logged. Each attempt has a 15s timeout, with 3 attempts.
func LoadSource(ctx context.Context, location, token string) ([]SourceNetwork, error) {
	var lastErr error
	for attempt := 1; attempt <= sourceAttempts; attempt++ {
		nets, err := loadSourceOnce(ctx, location, token)
		if err == nil {
			return nets, nil
		}
		lastErr = err
		if attempt < sourceAttempts {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(sourceRetryDelay * time.Duration(attempt)):
			}
		}
	}
	return nil, fmt.Errorf("network source %s unreachable after %d attempts: %w", redactURL(location), sourceAttempts, lastErr)
}

func redactURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Scheme != "" {
		u.User = nil
		u.RawQuery = ""
		return u.String()
	}
	return raw
}

func loadSourceOnce(ctx context.Context, location, token string) ([]SourceNetwork, error) {
	var body []byte
	if u, err := url.Parse(location); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
		if !strings.HasSuffix(strings.TrimRight(u.Path, "/"), "/networks") {
			u.Path = strings.TrimRight(u.Path, "/") + "/api/v1/networks"
		}
		ctx, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, errors.New(redactErr(err))
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		if body, err = io.ReadAll(io.LimitReader(resp.Body, sourceMaxBody)); err != nil {
			return nil, err
		}
	} else {
		var err error
		if body, err = os.ReadFile(location); err != nil {
			return nil, err
		}
	}
	return parseSource(body)
}

func redactErr(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Op + ": " + ue.Err.Error()
	}
	return err.Error()
}

func parseSource(body []byte) ([]SourceNetwork, error) {
	var r sourceResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("parse network source: %w", err)
	}
	if !r.Success {
		return nil, errors.New("network source reported success=false")
	}
	if len(r.Networks) == 0 {
		return nil, errors.New("network source lists no networks")
	}
	return r.Networks, nil
}

// UseSource replaces the built-in registry with exactly the source's networks. Call it once at
// startup, before any network is used and before concurrent users start.
//
// A network's NetworkID is its chainId (XDC's network id equals its chain id). Chain ids 50 and 51
// inherit the built-in XDC data (known fork hash, genesis, bootnodes); any source value wins over
// the built-in genesis. A source without a genesis accepts any genesis for its network id.
//
// ponytail: loaded once at startup, so a restart picks up new networks. Upgrade path: re-fetch on a
// timer and swap the registry under a lock, which needs every registry reader to take that lock.
func UseSource(src []SourceNetwork) error {
	static := map[uint64]*Network{}
	for _, n := range registry {
		if n.static() {
			static[n.NetworkID] = n
		}
	}
	seen := map[string]bool{}
	out := make([]*Network, 0, len(src))
	for _, s := range src {
		if !sourceNameRE.MatchString(s.Network) {
			return fmt.Errorf("network source: invalid network name %q", s.Network)
		}
		if seen[s.Network] {
			return fmt.Errorf("network source: duplicate network %q", s.Network)
		}
		seen[s.Network] = true
		if s.ChainID == 0 {
			return fmt.Errorf("network source: network %q has no chainId", s.Network)
		}
		n := &Network{Name: s.Network, NetworkID: s.ChainID, genesisDifficulty: 1, SourceNodeCount: s.NodeCount}
		boots := slices.Clone(s.Bootnodes)
		if st := static[s.ChainID]; st != nil {
			n.genesisHash = st.genesisHash
			n.knownForkHashes = slices.Clone(st.knownForkHashes)
			boots = append(boots, st.bootnodes...)
		}
		if s.GenesisHash != nil && *s.GenesisHash != "" {
			b, ok := parseHash32(*s.GenesisHash)
			if !ok {
				return fmt.Errorf("network source: network %q has invalid genesisHash", s.Network)
			}
			n.genesisHash = b
		}
		var bad int
		have := map[string]bool{}
		for _, raw := range boots {
			raw = strings.TrimSpace(raw)
			if _, err := enode.Parse(enode.ValidSchemes, raw); err != nil {
				bad++
				continue
			}
			if !have[raw] {
				have[raw] = true
				n.bootnodes = append(n.bootnodes, raw)
			}
		}
		if bad > 0 {
			slog.Warn("network source: skipped invalid bootnodes", "network", s.Network, "count", bad)
		}
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].NetworkID != out[j].NetworkID {
			return out[i].NetworkID < out[j].NetworkID
		}
		return out[i].Name < out[j].Name
	})
	registry = out
	return nil
}

func parseHash32(raw string) (common.Hash, bool) {
	raw = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(raw)), "0x")
	if len(raw) != 64 {
		return common.Hash{}, false
	}
	b, err := common.ParseHexOrString("0x" + raw)
	if err != nil || len(b) != 32 {
		return common.Hash{}, false
	}
	return common.BytesToHash(b), true
}

// advertiserEligible: an advertiser identity needs a genesis (its Status must carry one) and a
// bootnode to join the DHT. A network lacking either stays registered, so its nodes still classify
// by Status, and its bootnodes (if any) are crawled through another network's walker.
func (n *Network) advertiserEligible() bool {
	return n.static() && n.genesisHash != (common.Hash{}) && len(n.bootnodes) > 0
}

// SelectAdvertiserNetworks picks at most max eligible networks: chain ids 50 and 51 (XDC mainnet and
// apothem) always, then the most populated by source node count. The result is in chain id order, so
// port assignment is stable. It returns all eligible networks when max is not positive.
func SelectAdvertiserNetworks(max int) []string {
	var eligible []*Network
	for _, n := range registry {
		if n.advertiserEligible() {
			eligible = append(eligible, n)
		}
	}
	forced := func(n *Network) bool { return n.NetworkID == 50 || n.NetworkID == 51 }
	ranked := slices.Clone(eligible)
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if forced(a) != forced(b) {
			return forced(a)
		}
		if a.SourceNodeCount != b.SourceNodeCount {
			return a.SourceNodeCount > b.SourceNodeCount
		}
		return a.NetworkID < b.NetworkID
	})
	if max > 0 && len(ranked) > max {
		keep := max
		for i, n := range ranked {
			if forced(n) && i >= keep {
				keep = i + 1
			}
		}
		ranked = ranked[:keep]
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].NetworkID < ranked[j].NetworkID })
	out := make([]string, len(ranked))
	for i, n := range ranked {
		out[i] = n.Name
	}
	return out
}

// ExtraBootnodes are the bootnodes of every registered network outside skip, so networks without an
// advertiser are still crawled.
func ExtraBootnodes(skip []string) []*enode.Node {
	var out []*enode.Node
	have := map[enode.ID]bool{}
	for _, n := range registry {
		if slices.Contains(skip, n.Name) {
			continue
		}
		for _, raw := range n.bootnodes {
			if node, err := enode.Parse(enode.ValidSchemes, raw); err == nil && !have[node.ID()] {
				have[node.ID()] = true
				out = append(out, node)
			}
		}
	}
	return out
}

// ApplySource loads a network source and makes it the whole registry. The caller passes the bearer
// token from NETWORK_SOURCE_TOKEN; an unreachable source is an error, never a fallback to Ethereum.
func ApplySource(ctx context.Context, location, token string) error {
	src, err := LoadSource(ctx, location, token)
	if err != nil {
		return err
	}
	return UseSource(src)
}

// SourceTokenEnv names the environment variable holding the bearer token.
const SourceTokenEnv = "NETWORK_SOURCE_TOKEN"
