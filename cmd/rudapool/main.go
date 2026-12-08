// Command rudapool runs a Stratum v1 mining pool for Ruda.
// The pool is solo-style: each miner's coinbase pays the Ruda address used as
// the mining username.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"ruda/rpc"
	"ruda/rpcclient"
	"ruda/stratum"
)

func main() {
	listen := flag.String("listen", "0.0.0.0:3333", "stratum listen address")
	stats := flag.String("stats", "127.0.0.1:3334", "stats HTTP listen address (empty to disable)")
	rpcURL := flag.String("rpc", "http://127.0.0.1:9332", "node rpc url")
	tokenFlag := flag.String("token", "", "rpc token")
	tokenFile := flag.String("token-file", "", "file with rpc token")
	regtest := flag.Bool("regtest", false, "use regtest defaults")
	shareFactor := flag.Int64("share-factor", 16, "share target = network target * factor")
	payout := flag.String("address", "", "shared pool: coinbase payout address (default: new node wallet address)")
	shared := flag.Bool("shared", false, "shared pool with share ledger and payouts")
	state := flag.String("state", "pool-ledger.json", "shared pool ledger JSON path")
	maturity := flag.Uint64("maturity", 100, "coinbase maturity for payouts")
	minPayout := flag.String("min-payout", "0.0005", "minimum payout in RDA")
	name := flag.String("name", "ruda", "pool name for stats")
	flag.Parse()

	net := "mainnet"
	if *regtest {
		net = "regtest"
		if *rpcURL == "http://127.0.0.1:9332" {
			*rpcURL = "http://127.0.0.1:19332"
		}
	}
	token := *tokenFlag
	if token == "" {
		path := *tokenFile
		if path == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				log.Fatalf("home: %v", err)
			}
			path = filepath.Join(home, ".ruda", net, "rpc.token")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			log.Fatalf("token: %v", err)
		}
		token = strings.TrimSpace(string(raw))
	}

	client := rpcclient.New(*rpcURL, token)
	cfg := stratum.Config{
		Listen:      *listen,
		StatsListen: *stats,
		RPC:         client,
		ShareFactor: *shareFactor,
		Maturity:    *maturity,
		Name:        *name,
	}
	if *shared {
		addr := strings.TrimSpace(*payout)
		if addr == "" {
			var prev struct {
				Payout string `json:"payout"`
			}
			if raw, err := os.ReadFile(*state); err == nil && json.Unmarshal(raw, &prev) == nil {
				addr = prev.Payout
			}
		}
		if addr == "" {
			if err := client.Call("getnewaddress", nil, &addr); err != nil {
				log.Fatalf("getnewaddress: %v", err)
			}
		}
		grains, err := rpc.ParseAmount(*minPayout)
		if err != nil {
			log.Fatalf("min-payout: %v", err)
		}
		cfg.PayoutAddress = addr
		cfg.StatePath = *state
		cfg.MinPayout = grains
	}
	srv := stratum.New(cfg)
	fmt.Printf("rudapool: %s, node %s, stratum %s, stats %s, shared=%v\n", net, *rpcURL, *listen, *stats, *shared)
	if err := srv.Run(); err != nil {
		log.Fatalf("pool: %v", err)
	}
}
