// Command rudacpu is a small CPU SHA-256d miner for the Ruda Stratum pool.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ruda/chain"
)

const version = "1.0.0"

var diff1 = new(big.Int).Lsh(big.NewInt(0xffff), 208)

type client struct {
	conn    net.Conn
	br      *bufio.Reader
	wmu     sync.Mutex
	addr    string
	threads int

	xn1     []byte
	xn2size int

	dmu  sync.Mutex
	diff *big.Int

	jobSeq  atomic.Uint64
	submit  atomic.Uint64
	hashes  atomic.Uint64
	shares  atomic.Uint64
	stop    chan struct{}
	stopMu  sync.Mutex
	lastJob string
}

func main() {
	pool := flag.String("o", "pool.ruda.work.gd:3333", "pool URL or host:port")
	addr := flag.String("u", "", "payout address R...")
	_ = flag.String("p", "x", "password (ignored by Ruda solo pool)")
	threads := flag.Int("t", runtime.NumCPU(), "CPU threads")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "RudaMiner %s — CPU SHA-256d\n\n", version)
		fmt.Fprintf(os.Stderr, "Usage: ruda-miner -o stratum+tcp://HOST:PORT -u R... [-t THREADS]\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *addr == "" {
		flag.Usage()
		os.Exit(2)
	}
	if _, err := chain.ParseAddress(*addr); err != nil {
		log.Fatalf("bad payout address: %v", err)
	}
	if *threads < 1 {
		*threads = 1
	}
	if *threads > 256 {
		*threads = 256
	}
	host := normalizePool(*pool)
	log.Printf("RudaMiner %s | pool %s | payout %s | threads %d", version, host, *addr, *threads)

	for {
		if err := run(host, *addr, *threads); err != nil {
			log.Printf("connection lost: %v; reconnecting in 5s", err)
		}
		time.Sleep(5 * time.Second)
	}
}

func normalizePool(raw string) string {
	s := strings.TrimSpace(raw)
	for _, prefix := range []string{"stratum+tcp://", "stratum://", "tcp://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	s = strings.TrimSuffix(s, "/")
	if _, _, err := net.SplitHostPort(s); err != nil {
		if strings.Count(s, ":") == 0 {
			s += ":3333"
		}
	}
	return s
}

func run(host, addr string, threads int) error {
	conn, err := net.DialTimeout("tcp", host, 10*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	c := &client{
		conn:    conn,
		br:      bufio.NewReaderSize(conn, 1<<20),
		addr:    addr,
		threads: threads,
	}
	defer c.stopWorkers()
	log.Printf("connected to %s", host)

	if err := c.handshake(); err != nil {
		return err
	}
	_ = conn.SetReadDeadline(time.Time{})

	statsDone := make(chan struct{})
	defer close(statsDone)
	go c.statsLoop(statsDone)

	for {
		line, err := c.br.ReadBytes('\n')
		if err != nil {
			return err
		}
		var msg struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
			Result json.RawMessage   `json:"result"`
			Error  json.RawMessage   `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if msg.Method != "" {
			switch msg.Method {
			case "mining.set_difficulty":
				var d float64
				if len(msg.Params) > 0 && json.Unmarshal(msg.Params[0], &d) == nil {
					c.setDifficulty(d)
					log.Printf("share difficulty %.8f", d)
				}
			case "mining.notify":
				c.handleNotify(msg.Params)
			}
			continue
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			log.Printf("submit rejected: %s", msg.Error)
		}
	}
}

func (c *client) handshake() error {
	_ = c.conn.SetDeadline(time.Now().Add(15 * time.Second))
	c.send(map[string]any{"id": 1, "method": "mining.subscribe", "params": []any{"ruda-miner/" + version}})
	if err := c.readUntil(1); err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	if c.xn1 == nil {
		return fmt.Errorf("subscribe: no extranonce1")
	}
	c.send(map[string]any{"id": 2, "method": "mining.authorize", "params": []any{c.addr, "x"}})
	if err := c.readUntil(2); err != nil {
		return fmt.Errorf("authorize: %w", err)
	}
	log.Printf("authorized as %s (extranonce1=%x)", c.addr, c.xn1)
	return nil
}

func (c *client) send(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.conn.Write(append(data, '\n'))
}

func (c *client) readUntil(id int) error {
	for {
		line, err := c.br.ReadBytes('\n')
		if err != nil {
			return err
		}
		var msg struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
			Result json.RawMessage   `json:"result"`
			Error  json.RawMessage   `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			return fmt.Errorf("rpc error: %s", msg.Error)
		}
		if string(msg.ID) != strconv.Itoa(id) {
			if msg.Method == "mining.set_difficulty" && len(msg.Params) > 0 {
				var d float64
				if json.Unmarshal(msg.Params[0], &d) == nil {
					c.setDifficulty(d)
				}
			}
			continue
		}
		if id == 1 {
			var arr []json.RawMessage
			if err := json.Unmarshal(msg.Result, &arr); err != nil || len(arr) < 3 {
				return fmt.Errorf("bad subscribe result")
			}
			var xn1 string
			if err := json.Unmarshal(arr[1], &xn1); err != nil {
				return fmt.Errorf("extranonce1: %w", err)
			}
			if err := json.Unmarshal(arr[2], &c.xn2size); err != nil {
				return fmt.Errorf("extranonce2 size: %w", err)
			}
			b, err := hex.DecodeString(xn1)
			if err != nil {
				return fmt.Errorf("extranonce1 hex: %w", err)
			}
			c.xn1 = b
		}
		return nil
	}
}

func (c *client) setDifficulty(d float64) {
	if d <= 0 {
		return
	}
	rat := new(big.Rat).SetFloat64(d)
	if rat == nil || rat.Sign() <= 0 {
		return
	}
	num := new(big.Int).Mul(new(big.Int).Set(diff1), rat.Denom())
	target := new(big.Int).Quo(num, rat.Num())
	c.dmu.Lock()
	c.diff = target
	c.dmu.Unlock()
}

func (c *client) shareTarget() *big.Int {
	c.dmu.Lock()
	defer c.dmu.Unlock()
	if c.diff == nil {
		return nil
	}
	return new(big.Int).Set(c.diff)
}

func (c *client) handleNotify(params []json.RawMessage) {
	if len(params) < 8 {
		return
	}
	var jobID, prevHex, cb1Hex, cb2Hex, verHex, bitsHex, ntHex string
	var branches []string
	_ = json.Unmarshal(params[0], &jobID)
	_ = json.Unmarshal(params[1], &prevHex)
	_ = json.Unmarshal(params[2], &cb1Hex)
	_ = json.Unmarshal(params[3], &cb2Hex)
	_ = json.Unmarshal(params[4], &branches)
	_ = json.Unmarshal(params[5], &verHex)
	_ = json.Unmarshal(params[6], &bitsHex)
	_ = json.Unmarshal(params[7], &ntHex)

	prevBytes, err := hex.DecodeString(prevHex)
	if err != nil || len(prevBytes) != 32 {
		return
	}
	prevWords := make([]byte, 32)
	for i := 0; i < 32; i += 4 {
		prevWords[i], prevWords[i+1], prevWords[i+2], prevWords[i+3] = prevBytes[i+3], prevBytes[i+2], prevBytes[i+1], prevBytes[i]
	}
	var prev chain.Hash
	copy(prev[:], prevWords)

	cb1, err := hex.DecodeString(cb1Hex)
	if err != nil {
		return
	}
	cb2, err := hex.DecodeString(cb2Hex)
	if err != nil {
		return
	}
	var br []chain.Hash
	for _, h := range branches {
		b, err := hex.DecodeString(h)
		if err != nil || len(b) != 32 {
			return
		}
		var v chain.Hash
		copy(v[:], b)
		br = append(br, v)
	}
	ver64, _ := strconv.ParseUint(verHex, 16, 32)
	nt64, _ := strconv.ParseUint(ntHex, 16, 32)
	bits64, _ := strconv.ParseUint(bitsHex, 16, 32)

	target := c.shareTarget()
	if target == nil {
		target = new(big.Int).Set(diff1)
		if bt, err := chain.CompactToTarget(uint32(bits64)); err == nil {
			target = bt
		}
	}

	c.stopWorkers()
	stop := make(chan struct{})
	c.stopMu.Lock()
	c.stop = stop
	c.stopMu.Unlock()
	gen := c.jobSeq.Add(1)
	c.lastJob = jobID
	log.Printf("new job %s | txs %d | threads %d", jobID, len(br), c.threads)
	for w := 0; w < c.threads; w++ {
		go c.mine(gen, stop, jobID, prev, cb1, cb2, br, uint32(ver64), uint32(bits64), uint32(nt64), target, w)
	}
}

func (c *client) stopWorkers() {
	c.stopMu.Lock()
	if c.stop != nil {
		close(c.stop)
		c.stop = nil
	}
	c.stopMu.Unlock()
}

func (c *client) mine(gen uint64, stop <-chan struct{}, jobID string, prev chain.Hash, cb1, cb2 []byte, branch []chain.Hash, ver, bits, ntime uint32, target *big.Int, worker int) {
	for round := uint64(worker); ; round += uint64(c.threads) {
		xn2 := make([]byte, c.xn2size)
		var xb [8]byte
		binary.BigEndian.PutUint64(xb[:], round)
		copy(xn2, xb[8-len(xn2):])
		raw := make([]byte, 0, len(cb1)+len(c.xn1)+len(xn2)+len(cb2))
		raw = append(raw, cb1...)
		raw = append(raw, c.xn1...)
		raw = append(raw, xn2...)
		raw = append(raw, cb2...)
		root := chain.DoubleSHA256(raw)
		for _, b := range branch {
			buf := make([]byte, 0, 64)
			buf = append(buf, root[:]...)
			buf = append(buf, b[:]...)
			root = chain.DoubleSHA256(buf)
		}
		hdr := chain.NewBlockHeader(prev, root, ntime, bits)
		hdr.Version = ver
		var hb [80]byte
		copy(hb[:], hdr.Serialize())
		for nonce := uint32(0); ; nonce++ {
			if nonce%8192 == 0 {
				select {
				case <-stop:
					return
				default:
				}
				if c.jobSeq.Load() != gen {
					return
				}
			}
			binary.LittleEndian.PutUint32(hb[76:80], nonce)
			h := chain.DoubleSHA256(hb[:])
			c.hashes.Add(1)
			if chain.HashToBig(h).Cmp(target) > 0 {
				continue
			}
			if c.jobSeq.Load() != gen {
				return
			}
			id := c.submit.Add(1) + 100
			c.send(map[string]any{
				"id":     id,
				"method": "mining.submit",
				"params": []any{c.addr, jobID, hex.EncodeToString(xn2), fmt.Sprintf("%08x", ntime), fmt.Sprintf("%08x", nonce)},
			})
			n := c.shares.Add(1)
			log.Printf("share #%d submitted (job %s nonce=%08x)", n, jobID, nonce)
		}
	}
}

func (c *client) statsLoop(done <-chan struct{}) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	last := c.hashes.Load()
	lastAt := time.Now()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			now := time.Now()
			cur := c.hashes.Load()
			rate := float64(cur-last) / now.Sub(lastAt).Seconds()
			last, lastAt = cur, now
			log.Printf("hashrate %s | shares %d | job %s", humanRate(rate), c.shares.Load(), c.lastJob)
		}
	}
}

func humanRate(h float64) string {
	units := []string{"H/s", "kH/s", "MH/s", "GH/s", "TH/s"}
	i := 0
	for h >= 1000 && i < len(units)-1 {
		h /= 1000
		i++
	}
	return fmt.Sprintf("%.2f %s", h, units[i])
}
