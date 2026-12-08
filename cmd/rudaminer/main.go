package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"math/big"
	"os"
	"path/filepath"
	"runtime"

	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ruda/chain"
	"ruda/rpcclient"
)

type template struct {
	Height      uint64   `json:"height"`
	PrevHash    string   `json:"prevhash"`
	Time        uint32   `json:"time"`
	Bits        uint32   `json:"bits"`
	Target      string   `json:"target"`
	Subsidy     uint64   `json:"subsidy"`
	Fund        uint64   `json:"fund"`
	Fees        uint64   `json:"fees"`
	MinerReward uint64   `json:"miner_reward"`
	Treasury    string   `json:"treasury"`
	Txs         []string `json:"txs"`
}

type job struct {
	block   *chain.Block
	header  [80]byte
	target  [32]byte
	bits    uint32
	height  uint64
	reward  uint64
	txCount int
}

func main() {
	rpcURL := flag.String("rpc", "http://127.0.0.1:9332", "rpc url")
	tokenFlag := flag.String("token", "", "rpc token")
	tokenFile := flag.String("token-file", "", "file with rpc token")
	address := flag.String("address", "", "mining payout address (R...)")
	threads := flag.Int("threads", runtime.NumCPU(), "mining threads")
	regtest := flag.Bool("regtest", false, "use regtest defaults")
	refresh := flag.Duration("refresh", 25*time.Second, "template refresh interval")
	flag.Parse()

	if *address == "" {
		fmt.Fprintln(os.Stderr, "usage: rudaminer -address R... [-rpc URL] [-token-file PATH] [-threads N]")
		os.Exit(2)
	}
	minerAddr, err := chain.ParseAddress(*address)
	if err != nil {
		log.Fatalf("mining address: %v", err)
	}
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
	var hashesTotal atomic.Uint64
	log.Printf("rudaminer: %s, %d threads, payout %s", net, *threads, minerAddr)

	go func() {
		last := uint64(0)
		for range time.Tick(10 * time.Second) {
			cur := hashesTotal.Load()
			rate := float64(cur-last) / 10
			last = cur
			log.Printf("hashrate %.2f MH/s, total %.2f M hashes", rate/1e6, float64(cur)/1e6)
		}
	}()

	for {
		var tmpl template
		if err := client.Call("getblocktemplate", nil, &tmpl); err != nil {
			log.Printf("getblocktemplate: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		j, err := buildJob(&tmpl, minerAddr)
		if err != nil {
			log.Printf("job: %v", err)
			time.Sleep(3 * time.Second)
			continue
		}
		log.Printf("mining height %d, %d txs, reward %s RDA, bits %08x", j.height, j.txCount, formatRDA(j.reward), j.bits)
		nonce, ok := mine(j, *threads, *refresh, &hashesTotal)
		if !ok {
			continue
		}
		j.block.Header.Nonce = nonce
		raw := hex.EncodeToString(j.block.Serialize())
		var res map[string]any
		if err := client.Call("submitblock", []any{raw}, &res); err != nil {
			log.Printf("submitblock error: %v", err)
			continue
		}
		if accepted, _ := res["accepted"].(bool); accepted {
			log.Printf("BLOCK FOUND height=%d hash=%s nonce=%d", j.height, j.block.ID(), nonce)
		} else {
			log.Printf("block rejected: %v", res["error"])
		}
	}
}

func buildJob(t *template, minerAddr chain.Address) (*job, error) {
	prev, err := chain.HashFromString(t.PrevHash)
	if err != nil {
		return nil, fmt.Errorf("prevhash: %w", err)
	}
	treasury, err := chain.ParseAddress(t.Treasury)
	if err != nil {
		return nil, fmt.Errorf("treasury: %w", err)
	}
	extra := make([]byte, 8)
	if _, err := rand.Read(extra); err != nil {
		return nil, err
	}
	outs := []chain.TxOut{{Value: t.MinerReward, Addr: minerAddr}}
	if t.Fund > 0 {
		outs = append(outs, chain.TxOut{Value: t.Fund, Addr: treasury})
	}
	coinbase := &chain.Tx{
		Version: chain.TxVersion,
		Ins: []chain.TxIn{{
			PrevIndex: chain.CoinbaseIndex,
			Sig:       chain.BuildCoinbaseData(t.Height, extra, ""),
		}},
		Outs: outs,
	}
	txs := []*chain.Tx{coinbase}
	for _, raw := range t.Txs {
		data, err := hex.DecodeString(raw)
		if err != nil {
			return nil, err
		}
		tx, err := chain.DeserializeTx(data)
		if err != nil {
			return nil, err
		}
		txs = append(txs, tx)
	}
	txids := make([]chain.Hash, len(txs))
	for i, tx := range txs {
		txids[i] = tx.ID()
	}
	merkle := chain.MerkleRoot(txids)
	hdr := chain.NewBlockHeader(prev, merkle, t.Time, t.Bits)
	headerBytes := hdr.Serialize()
	if len(headerBytes) != 80 {
		return nil, fmt.Errorf("bad header size")
	}
	targetInt, ok := new(big.Int).SetString(t.Target, 16)
	if !ok {
		return nil, fmt.Errorf("bad target")
	}
	target := [32]byte{}
	targetInt.FillBytes(target[:])
	block := &chain.Block{Header: hdr, Txs: txs}
	var hb [80]byte
	copy(hb[:], headerBytes)
	return &job{
		block:   block,
		header:  hb,
		target:  target,
		bits:    t.Bits,
		height:  t.Height,
		reward:  t.MinerReward,
		txCount: len(txs),
	}, nil
}

var foundNonce atomic.Uint64

func mine(j *job, threads int, timeout time.Duration, hashesTotal *atomic.Uint64) (uint32, bool) {
	if threads < 1 {
		threads = 1
	}
	foundNonce.Store(0)
	var found atomic.Bool
	var wg sync.WaitGroup
	deadline := time.Now().Add(timeout)
	stop := make(chan struct{})
	var stopOnce sync.Once
	signalStop := func() { stopOnce.Do(func() { close(stop) }) }
	for t := 0; t < threads; t++ {
		wg.Add(1)
		go func(tid int) {
			defer wg.Done()
			var buf [80]byte
			var localHashes uint64
			step := uint32(threads)
			nonce := uint32(tid)
			for {
				if localHashes%16384 == 0 {
					select {
					case <-stop:
						hashesTotal.Add(localHashes)
						return
					default:
					}
					if time.Now().After(deadline) {
						hashesTotal.Add(localHashes)
						return
					}
				}
				buf = j.header
				binary.LittleEndian.PutUint32(buf[76:80], nonce)
				h1 := sha256.Sum256(buf[:])
				h2 := sha256.Sum256(h1[:])
				localHashes++
				if bytes.Compare(h2[:], j.target[:]) <= 0 {
					foundNonce.Store(uint64(nonce))
					found.Store(true)
					signalStop()
					hashesTotal.Add(localHashes)
					return
				}
				if nonce > 0xffffffff-step {
					hashesTotal.Add(localHashes)
					return
				}
				nonce += step
			}
		}(t)
	}
	wg.Wait()
	if found.Load() {
		return uint32(foundNonce.Load()), true
	}
	return 0, false
}

func formatRDA(grains uint64) string {
	whole := grains / chain.GrainsPerCoin
	frac := grains % chain.GrainsPerCoin
	s := fmt.Sprintf("%d.%08d", whole, frac)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	return s
}

