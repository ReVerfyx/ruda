// Command stratumtest is a minimal CPU Stratum client used to verify the pool.
// It is a test tool, not a production miner.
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
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"ruda/chain"
)

var diff1 = new(big.Int).Lsh(big.NewInt(0xffff), 208)

type client struct {
	conn net.Conn
	br   *bufio.Reader
	wmu  sync.Mutex
	addr string

	xn1     []byte
	xn2size int

	dmu  sync.Mutex
	diff *big.Int

	jobSeq     atomic.Uint64
	stop       chan struct{}
	stopMu     sync.Mutex
	shares     atomic.Uint64
	maxSubmits uint64
}

func main() {
	pool := flag.String("pool", "127.0.0.1:13333", "pool address")
	addr := flag.String("address", "", "payout address R...")
	timeout := flag.Duration("timeout", 30*time.Second, "run time")
	maxSubmits := flag.Uint64("max-submits", 0, "exit after N submitted shares (0 = unlimited)")
	flag.Parse()
	if *addr == "" {
		fmt.Fprintln(os.Stderr, "usage: stratumtest -address R... [-pool host:port]")
		os.Exit(2)
	}
	if _, err := chain.ParseAddress(*addr); err != nil {
		log.Fatalf("address: %v", err)
	}
	c, err := net.DialTimeout("tcp", *pool, 10*time.Second)
	if err != nil {
		log.Fatalf("dial: %v", err)
	}
	defer c.Close()
	cl := &client{conn: c, br: bufio.NewReaderSize(c, 1<<20), addr: *addr, maxSubmits: *maxSubmits}
	log.Printf("connected to %s, payout %s", *pool, *addr)

	cl.send(map[string]any{"id": 1, "method": "mining.subscribe", "params": []any{}})
	cl.readUntil(1)
	if cl.xn1 == nil {
		log.Fatalf("subscribe failed")
	}
	cl.send(map[string]any{"id": 2, "method": "mining.authorize", "params": []any{*addr, "x"}})

	deadline := time.Now().Add(*timeout)
	_ = c.SetReadDeadline(deadline)
	for {
		if cl.maxSubmits > 0 && cl.shares.Load() >= cl.maxSubmits {
			time.Sleep(500 * time.Millisecond)
			log.Printf("reached max submits: shares=%d", cl.shares.Load())
			return
		}
		line, err := cl.br.ReadBytes('\n')
		if err != nil {
			if cl.shares.Load() > 0 {
				log.Printf("done: shares=%d", cl.shares.Load())
				return
			}
			log.Fatalf("read: %v", err)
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
					cl.setDifficulty(d)
					log.Printf("difficulty %.8f", d)
				}
			case "mining.notify":
				cl.handleNotify(msg.Params)
			}
			continue
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			log.Printf("submit error: %s", msg.Error)
		} else if string(msg.ID) == "2" {
			log.Printf("authorized")
		}
	}
}

func (c *client) send(v any) {
	data, _ := json.Marshal(v)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, _ = c.conn.Write(append(data, '\n'))
}

func (c *client) readUntil(id int) {
	for {
		line, err := c.br.ReadBytes('\n')
		if err != nil {
			log.Fatalf("read: %v", err)
		}
		var msg struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
			Result []json.RawMessage `json:"result"`
			Error  json.RawMessage   `json:"error"`
		}
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if len(msg.Error) > 0 && string(msg.Error) != "null" {
			log.Fatalf("rpc error: %s", msg.Error)
		}
		if string(msg.ID) == strconv.Itoa(id) {
			if id == 1 {
				if len(msg.Result) < 3 {
					log.Fatalf("bad subscribe result")
				}
				var xn1 string
				if err := json.Unmarshal(msg.Result[1], &xn1); err != nil {
					log.Fatalf("extranonce1: %v", err)
				}
				if err := json.Unmarshal(msg.Result[2], &c.xn2size); err != nil {
					log.Fatalf("extranonce2 size: %v", err)
				}
				b, err := hex.DecodeString(xn1)
				if err != nil {
					log.Fatalf("extranonce1 hex: %v", err)
				}
				c.xn1 = b
				log.Printf("subscribed: extranonce1=%s xn2size=%d", xn1, c.xn2size)
			}
			return
		}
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
	if c.diff != nil {
		return new(big.Int).Set(c.diff)
	}
	return nil
}

func (c *client) handleNotify(params []json.RawMessage) {
	if len(params) < 8 {
		return
	}
	if c.maxSubmits > 0 && c.shares.Load() >= c.maxSubmits {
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

	target := c.shareTarget()
	if target == nil {
		bits, _ := strconv.ParseUint(bitsHex, 16, 32)
		target = new(big.Int).Set(diff1)
		if bt, err := chain.CompactToTarget(uint32(bits)); err == nil {
			target = bt
		}
	}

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

	cb1, _ := hex.DecodeString(cb1Hex)
	cb2, _ := hex.DecodeString(cb2Hex)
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

	c.stopMu.Lock()
	if c.stop != nil {
		close(c.stop)
	}
	stop := make(chan struct{})
	c.stop = stop
	c.stopMu.Unlock()

	gen := c.jobSeq.Add(1)
	log.Printf("job %s height-unknown bits=%s ntime=%s txs=%d", jobID, bitsHex, ntHex, len(br))
	for w := 0; w < 2; w++ {
		go c.mine(gen, stop, jobID, prev, cb1, cb2, br, uint32(ver64), uint32(bits64), uint32(nt64), target, w)
	}
}

func (c *client) mine(gen uint64, stop <-chan struct{}, jobID string, prev chain.Hash, cb1, cb2 []byte, branch []chain.Hash, ver, bits, ntime uint32, target *big.Int, worker int) {
	for round := uint64(worker); ; round += 2 {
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
		base := hdr.Serialize()
		var hb [80]byte
		copy(hb[:], base)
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
			if chain.HashToBig(h).Cmp(target) > 0 {
				continue
			}
			c.send(map[string]any{
				"id":     1000 + c.shares.Load(),
				"method": "mining.submit",
				"params": []any{c.addr, jobID, hex.EncodeToString(xn2), fmt.Sprintf("%08x", ntime), fmt.Sprintf("%08x", nonce)},
			})
			n := c.shares.Add(1)
			log.Printf("share #%d submitted (nonce=%08x xn2=%x)", n, nonce, xn2)
			if c.maxSubmits > 0 && n >= c.maxSubmits {
				go func() {
					time.Sleep(700 * time.Millisecond)
					_ = c.conn.Close()
				}()
				return
			}
		}
	}
}
