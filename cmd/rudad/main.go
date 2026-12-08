package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"ruda/chain"
	"ruda/p2p"
	"ruda/rpc"
	"ruda/wallet"
)

func main() {
	regtest := flag.Bool("regtest", false, "use the regtest network")
	datadir := flag.String("datadir", "", "data directory (default ~/.ruda/<network>)")
	p2pAddr := flag.String("p2p", "", "p2p listen address (default 0.0.0.0:<port>)")
	rpcAddr := flag.String("rpc", "", "rpc listen address (default 127.0.0.1:<port>)")
	seedsFlag := flag.String("seeds", "", "comma-separated seed peers host:port")
	flag.Parse()

	params := chain.Mainnet
	if *regtest {
		params = chain.Regtest
	}
	dir := *datadir
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Fatalf("home dir: %v", err)
		}
		dir = filepath.Join(home, ".ruda", params.Network)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		log.Fatalf("datadir: %v", err)
	}
	listenP2P := *p2pAddr
	if listenP2P == "" {
		listenP2P = fmt.Sprintf("0.0.0.0:%d", params.P2PPort)
	}
	listenRPC := *rpcAddr
	if listenRPC == "" {
		listenRPC = fmt.Sprintf("127.0.0.1:%d", params.RPCPort)
	}
	var seeds []string
	if *seedsFlag != "" {
		seeds = splitSeeds(*seedsFlag)
	} else {
		seeds = params.DefaultSeeds
	}

	log.Printf("Ruda %s starting, datadir %s", params.Network, dir)
	chainPath := filepath.Join(dir, "chain.db")
	c, err := chain.Open(params, chainPath)
	if err != nil {
		log.Fatalf("open chain: %v", err)
	}
	defer c.Close()
	log.Printf("chain height %d, tip %s", c.Height(), c.TipHash())

	w, created, err := wallet.LoadOrCreate(filepath.Join(dir, "wallet.json"))
	if err != nil {
		log.Fatalf("wallet: %v", err)
	}
	if created {
		log.Printf("new wallet created: %s", w.Primary())
	}
	token, err := rpc.LoadOrCreateToken(filepath.Join(dir, "rpc.token"))
	if err != nil {
		log.Fatalf("rpc token: %v", err)
	}
	tokenPath := filepath.Join(dir, "rpc.token")
	log.Printf("wallet address: %s", w.Primary())
	log.Printf("rpc token file: %s", tokenPath)
	log.Printf("treasury address: %s", params.TreasuryAddress)

	p2pSrv := p2p.NewServer(c, listenP2P, seeds)
	if err := p2pSrv.Start(); err != nil {
		log.Fatalf("p2p: %v", err)
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() { close(stopCh) })
	}

	rpcSrv := rpc.NewServer(c, w, p2pSrv, listenRPC, token, stop)
	if err := rpcSrv.Start(); err != nil {
		log.Fatalf("rpc: %v", err)
	}

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
		log.Printf("shutdown signal received")
	case <-stopCh:
		log.Printf("rpc stop requested")
	}
	p2pSrv.Stop()
	rpcSrv.Shutdown()
	log.Printf("stopped")
}

func splitSeeds(s string) []string {
	var out []string
	cur := ""
	for _, r := range s {
		if r == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		if r != ' ' && r != '\t' {
			cur += string(r)
		}
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
