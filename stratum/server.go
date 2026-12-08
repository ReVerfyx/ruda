// Package stratum implements a Stratum v1 mining pool server for Ruda.
// Miners connect with standard SHA-256d Stratum clients (cgminer/bfgminer and
// compatible GPU miners). The pool is "solo": the coinbase pays the address
// supplied as the mining username, so there is no pool ledger.
package stratum

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ruda/chain"
	"ruda/rpcclient"
)

const (
	coinbaseExtraOffset = 4 + 1 + 32 + 4 + 1 + 8 // version, vin count, prevout, sig len, height
	extranonce1Size     = 4
	extranonce2Size     = 4
	jobRefreshInterval  = 4 * time.Second
)

var diff1Target = new(big.Int).Lsh(big.NewInt(0xffff), 208)

// Template is a parsed getblocktemplate result.
type Template struct {
	Height      uint64
	Prev        chain.Hash
	Time        uint32
	Bits        uint32
	MinerReward uint64
	Fund        uint64
	Treasury    chain.Address
	Txs         []*chain.Tx
	Branch      []chain.Hash
	Target      *big.Int
	ShareTarget *big.Int
}

type templateRPC struct {
	Height      uint64   `json:"height"`
	PrevHash    string   `json:"prevhash"`
	Time        uint32   `json:"time"`
	Bits        uint32   `json:"bits"`
	Subsidy     uint64   `json:"subsidy"`
	Fund        uint64   `json:"fund"`
	Fees        uint64   `json:"fees"`
	MinerReward uint64   `json:"miner_reward"`
	Treasury    string   `json:"treasury"`
	Txs         []string `json:"txs"`
}

// Job is a per-connection mining job. Its coinbase pays the miner directly.
type Job struct {
	ID      string
	Tmpl    *Template
	Payout  chain.Address // coinbase payout (pool address in shared mode)
	Worker  chain.Address // authorized worker, for share credit and logs
	Coinb1  []byte
	Coinb2  []byte
	Xn1     []byte
	Xn2Size int
	Branch  []chain.Hash
	Created time.Time
}

// Config configures the pool server.
type Config struct {
	Listen        string
	StatsListen   string
	RPC           *rpcclient.Client
	ShareFactor   int64
	PayoutAddress string // shared pool: coinbase pays this address
	StatePath     string // shared pool: JSON ledger path
	Maturity      uint64 // coinbase maturity for pool payouts
	MinPayout     uint64 // grains
	Name          string
}

// Server is a Stratum v1 pool server.
type Server struct {
	cfg Config
	ln  net.Listener

	mu     sync.RWMutex
	tmpl   *Template
	conns  map[*conn]struct{}
	jobSeq uint64
	xnSeq  uint32

	started  time.Time
	accepted atomic.Uint64
	rejected atomic.Uint64
	blocks   atomic.Uint64
	ledger   *Ledger

	refresh chan struct{}
}

type conn struct {
	srv *Server
	nc  net.Conn
	br  *bufio.Reader
	bw  *bufio.Writer
	wmu sync.Mutex
	id  uint64

	xn1        []byte
	xn2size    int
	authorized bool
	address    chain.Address

	mu        sync.Mutex
	connected time.Time
	job       *Job
	seen      map[string]struct{}
	sharesOK uint64
	sharesNo uint64
}

// New creates a pool server.
func New(cfg Config) *Server {
	if cfg.ShareFactor < 1 {
		cfg.ShareFactor = 16
	}
	s := &Server{
		cfg:     cfg,
		conns:   make(map[*conn]struct{}),
		started: time.Now(),
		refresh: make(chan struct{}, 1),
	}
	if cfg.PayoutAddress != "" {
		payout, err := chain.ParseAddress(cfg.PayoutAddress)
		if err != nil {
			log.Fatalf("shared pool payout address: %v", err)
		}
		send := func(addr string, grains uint64) (string, error) {
			var txid string
			if err := cfg.RPC.Call("sendtoaddress", []any{addr, formatGrains(grains)}, &txid); err != nil {
				return "", err
			}
			return txid, nil
		}
		ledger, err := NewLedger(cfg.StatePath, payout, cfg.Maturity, cfg.MinPayout, send)
		if err != nil {
			log.Fatalf("shared pool ledger: %v", err)
		}
		s.ledger = ledger
	}
	return s
}

// Run starts listening and blocks.
func (s *Server) Run() error {
	ln, err := net.Listen("tcp", s.cfg.Listen)
	if err != nil {
		return err
	}
	s.ln = ln
	log.Printf("stratum pool listening on %s", s.cfg.Listen)

	if s.cfg.StatsListen != "" {
		go s.serveStats(s.cfg.StatsListen)
	}
	go s.pollLoop()

	for {
		nc, err := ln.Accept()
		if err != nil {
			return err
		}
		id := uint64(time.Now().UnixNano())
		c := &conn{
			srv:     s,
			nc:      nc,
			br:      bufio.NewReaderSize(nc, 1<<20),
			bw:      bufio.NewWriterSize(nc, 1<<20),
			id:      id,
			xn2size:   extranonce2Size,
			seen:      make(map[string]struct{}),
			connected: time.Now(),
		}
		s.mu.Lock()
		s.conns[c] = struct{}{}
		s.mu.Unlock()
		go s.handle(c)
	}
}

// Addr returns the listening address (useful with ":0").
func (s *Server) Addr() string {
	if s.ln == nil {
		return ""
	}
	return s.ln.Addr().String()
}

func (s *Server) pollLoop() {
	t := time.NewTicker(jobRefreshInterval)
	defer t.Stop()
	for {
		s.pollOnce()
		select {
		case <-t.C:
		case <-s.refresh:
		}
	}
}

func (s *Server) pollOnce() {
	tmpl, err := s.fetchTemplate()
	if err != nil {
		log.Printf("getblocktemplate: %v", err)
		return
	}
	s.mu.Lock()
	old := s.tmpl
	s.tmpl = tmpl
	s.mu.Unlock()
	if s.ledger != nil {
		s.ledger.Settle(tmpl.Height)
	}
	if old != nil && old.Prev == tmpl.Prev && old.Height == tmpl.Height {
		return
	}
	log.Printf("new job template height=%d bits=%08x txs=%d", tmpl.Height, tmpl.Bits, len(tmpl.Txs))
	s.broadcast()
}

func (s *Server) fetchTemplate() (*Template, error) {
	var raw templateRPC
	if err := s.cfg.RPC.Call("getblocktemplate", nil, &raw); err != nil {
		return nil, err
	}
	prev, err := chain.HashFromString(raw.PrevHash)
	if err != nil {
		return nil, fmt.Errorf("prevhash: %w", err)
	}
	treasury, err := chain.ParseAddress(raw.Treasury)
	if err != nil {
		return nil, fmt.Errorf("treasury: %w", err)
	}
	txs := make([]*chain.Tx, 0, len(raw.Txs))
	for _, h := range raw.Txs {
		b, err := hex.DecodeString(h)
		if err != nil {
			return nil, fmt.Errorf("tx hex: %w", err)
		}
		tx, err := chain.DeserializeTx(b)
		if err != nil {
			return nil, fmt.Errorf("tx decode: %w", err)
		}
		txs = append(txs, tx)
	}
	target, err := chain.CompactToTarget(raw.Bits)
	if err != nil {
		return nil, fmt.Errorf("bits: %w", err)
	}
	share := new(big.Int).Mul(target, big.NewInt(s.cfg.ShareFactor))
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	if share.Cmp(max) > 0 {
		// On very easy targets (regtest) an easier share target cannot be
		// represented; fall back to network difficulty.
		share.Set(target)
	}
	return &Template{
		Height:      raw.Height,
		Prev:        prev,
		Time:        raw.Time,
		Bits:        raw.Bits,
		MinerReward: raw.MinerReward,
		Fund:        raw.Fund,
		Treasury:    treasury,
		Txs:         txs,
		Branch:      merkleBranch(txs),
		Target:      target,
		ShareTarget: share,
	}, nil
}

// merkleBranch returns the sibling hashes on the path of the coinbase leaf
// (index 0) through the block merkle tree, given the non-coinbase transactions.
func merkleBranch(txs []*chain.Tx) []chain.Hash {
	if len(txs) == 0 {
		return nil
	}
	rest := make([]chain.Hash, len(txs))
	for i, tx := range txs {
		rest[i] = tx.ID()
	}
	var branch []chain.Hash
	for len(rest) > 0 {
		branch = append(branch, rest[0])
		tail := rest[1:]
		if len(tail)%2 == 1 {
			tail = append(tail, tail[len(tail)-1])
		}
		next := make([]chain.Hash, len(tail)/2)
		for i := 0; i < len(tail); i += 2 {
			buf := make([]byte, 0, 64)
			buf = append(buf, tail[i][:]...)
			buf = append(buf, tail[i+1][:]...)
			next[i/2] = chain.DoubleSHA256(buf)
		}
		rest = next
	}
	return branch
}

func (s *Server) broadcast() {
	s.mu.RLock()
	tmpl := s.tmpl
	list := make([]*conn, 0, len(s.conns))
	for c := range s.conns {
		list = append(list, c)
	}
	s.mu.RUnlock()
	if tmpl == nil {
		return
	}
	for _, c := range list {
		if c.isAuthorized() {
			c.sendJob(tmpl)
		}
	}
}

func (s *Server) nextXn1() []byte {
	v := atomic.AddUint32(&s.xnSeq, 1)
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func (s *Server) handle(c *conn) {
	defer func() {
		c.nc.Close()
		s.mu.Lock()
		delete(s.conns, c)
		s.mu.Unlock()
		log.Printf("stratum: disconnect %s", c.nc.RemoteAddr())
	}()
	log.Printf("stratum: connect %s", c.nc.RemoteAddr())

	for {
		line, err := c.br.ReadBytes('\n')
		if err != nil {
			return
		}
		line = bytesTrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var req struct {
			ID     json.RawMessage   `json:"id"`
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			c.replyError(nil, 20, "parse error")
			continue
		}
		c.dispatch(req.ID, req.Method, req.Params)
	}
}

func bytesTrimSpace(b []byte) []byte {
	for len(b) > 0 && (b[len(b)-1] == '\n' || b[len(b)-1] == '\r' || b[len(b)-1] == ' ' || b[len(b)-1] == '\t') {
		b = b[:len(b)-1]
	}
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t') {
		b = b[1:]
	}
	return b
}

func (c *conn) isAuthorized() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.authorized
}

func (c *conn) dispatch(id json.RawMessage, method string, params []json.RawMessage) {
	switch method {
	case "mining.subscribe":
		if c.xn1 == nil {
			c.xn1 = c.srv.nextXn1()
		}
		sub := hex.EncodeToString(c.xn1)
		result := []any{
			[]any{
				[]any{"mining.notify", sub},
				[]any{"mining.set_difficulty", sub},
			},
			sub,
			c.xn2size,
		}
		c.reply(id, result)
	case "mining.authorize":
		var user, pass string
		if len(params) > 0 {
			_ = json.Unmarshal(params[0], &user)
		}
		if len(params) > 1 {
			_ = json.Unmarshal(params[1], &pass)
		}
		addr, ok := parseWorker(user, pass)
		if !ok {
			c.replyError(id, 24, "authorize: username must be a Ruda address")
			return
		}
		c.mu.Lock()
		c.authorized = true
		c.address = addr
		c.mu.Unlock()
		c.reply(id, true)
		c.sendDifficulty()
		c.srv.mu.RLock()
		tmpl := c.srv.tmpl
		c.srv.mu.RUnlock()
		if tmpl != nil {
			c.sendJob(tmpl)
		}
	case "mining.submit":
		c.handleSubmit(id, params)
	case "mining.extranonce.subscribe":
		c.reply(id, true)
	case "mining.suggest_difficulty":
		c.reply(id, true)
	case "mining.configure":
		c.reply(id, map[string]any{"version-rolling": false})
	case "mining.get_transactions":
		c.reply(id, []string{})
	default:
		c.replyError(id, -32601, "method not found: "+method)
	}
}

func parseWorker(user, pass string) (chain.Address, bool) {
	candidates := []string{user}
	if i := strings.IndexByte(user, '.'); i > 0 {
		candidates = append([]string{user[:i]}, candidates...)
	}
	candidates = append(candidates, pass)
	for _, s := range candidates {
		if addr, err := chain.ParseAddress(strings.TrimSpace(s)); err == nil {
			return addr, true
		}
	}
	return chain.Address{}, false
}

func (c *conn) sendDifficulty() {
	c.srv.mu.RLock()
	tmpl := c.srv.tmpl
	c.srv.mu.RUnlock()
	if tmpl == nil {
		return
	}
	diff := difficultyFor(tmpl.ShareTarget)
	c.send(map[string]any{
		"id":     nil,
		"method": "mining.set_difficulty",
		"params": []any{diff},
	})
}

func difficultyFor(target *big.Int) float64 {
	if target == nil || target.Sign() <= 0 {
		return 1
	}
	r := new(big.Rat).SetFrac(diff1Target, target)
	f, _ := r.Float64()
	if f <= 0 {
		return 1
	}
	return f
}

func (c *conn) sendJob(tmpl *Template) {
	c.mu.Lock()
	addr := c.address
	xn1 := c.xn1
	c.mu.Unlock()
	if addr == (chain.Address{}) || xn1 == nil {
		return
	}
	id := fmt.Sprintf("%d-%d", tmpl.Height, atomic.AddUint64(&c.srv.jobSeq, 1))
	payout := addr
	if c.srv.ledger != nil {
		payout = c.srv.ledger.Payout()
	}
	job, err := newJob(id, tmpl, payout, addr, xn1)
	if err != nil {
		log.Printf("stratum: build job: %v", err)
		return
	}
	c.mu.Lock()
	c.job = job
	c.seen = make(map[string]struct{})
	c.mu.Unlock()

	branches := make([]string, len(job.Branch))
	for i, b := range job.Branch {
		branches[i] = b.String()
	}
	params := []any{
		job.ID,
		stratumPrev(tmpl.Prev),
		hex.EncodeToString(job.Coinb1),
		hex.EncodeToString(job.Coinb2),
		branches,
		fmt.Sprintf("%08x", uint32(1)),
		fmt.Sprintf("%08x", tmpl.Bits),
		fmt.Sprintf("%08x", tmpl.Time),
		true,
	}
	c.send(map[string]any{"id": nil, "method": "mining.notify", "params": params})
}

func newJob(id string, tmpl *Template, payout, worker chain.Address, xn1 []byte) (*Job, error) {
	sig := chain.BuildCoinbaseData(tmpl.Height, make([]byte, extranonce1Size+extranonce2Size), "")
	outs := []chain.TxOut{{Value: tmpl.MinerReward, Addr: payout}}
	if tmpl.Fund > 0 {
		outs = append(outs, chain.TxOut{Value: tmpl.Fund, Addr: tmpl.Treasury})
	}
	tx := &chain.Tx{
		Version: chain.TxVersion,
		Ins:     []chain.TxIn{{PrevIndex: chain.CoinbaseIndex, Sig: sig}},
		Outs:    outs,
	}
	raw := tx.Serialize()
	end := coinbaseExtraOffset + extranonce1Size + extranonce2Size
	if len(raw) < end {
		return nil, fmt.Errorf("short coinbase")
	}
	return &Job{
		ID:      id,
		Tmpl:    tmpl,
		Payout:  payout,
		Worker:  worker,
		Coinb1:  append([]byte(nil), raw[:coinbaseExtraOffset]...),
		Coinb2:  append([]byte(nil), raw[end:]...),
		Xn1:     append([]byte(nil), xn1...),
		Xn2Size: extranonce2Size,
		Branch:  tmpl.Branch,
		Created: time.Now(),
	}, nil
}

func (j *Job) buildBlock(xn2 []byte, ntime, nonce uint32) (*chain.Block, chain.Hash, error) {
	if len(xn2) != j.Xn2Size {
		return nil, chain.Hash{}, fmt.Errorf("bad extranonce2 size")
	}
	raw := make([]byte, 0, len(j.Coinb1)+len(j.Xn1)+len(xn2)+len(j.Coinb2))
	raw = append(raw, j.Coinb1...)
	raw = append(raw, j.Xn1...)
	raw = append(raw, xn2...)
	raw = append(raw, j.Coinb2...)
	cb, err := chain.DeserializeTx(raw)
	if err != nil {
		return nil, chain.Hash{}, fmt.Errorf("coinbase: %w", err)
	}
	root := cb.ID()
	for _, b := range j.Branch {
		buf := make([]byte, 0, 64)
		buf = append(buf, root[:]...)
		buf = append(buf, b[:]...)
		root = chain.DoubleSHA256(buf)
	}
	hdr := chain.NewBlockHeader(j.Tmpl.Prev, root, ntime, j.Tmpl.Bits)
	hdr.Nonce = nonce
	block := &chain.Block{Header: hdr, Txs: append([]*chain.Tx{cb}, j.Tmpl.Txs...)}
	if got := block.ComputeMerkleRoot(); got != root {
		return nil, chain.Hash{}, fmt.Errorf("merkle branch self-check: branch %s block %s", root, got)
	}
	return block, hdr.Hash(), nil
}

func (c *conn) handleSubmit(id json.RawMessage, params []json.RawMessage) {
	if len(params) < 5 {
		c.replyError(id, 20, "submit: expected 5 params")
		return
	}
	var user, jobID, xn2hex, ntimeHex, nonceHex string
	_ = json.Unmarshal(params[0], &user)
	_ = json.Unmarshal(params[1], &jobID)
	_ = json.Unmarshal(params[2], &xn2hex)
	_ = json.Unmarshal(params[3], &ntimeHex)
	_ = json.Unmarshal(params[4], &nonceHex)

	c.mu.Lock()
	authorized := c.authorized
	job := c.job
	c.mu.Unlock()
	if !authorized {
		c.replyError(id, 24, "unauthorized worker")
		return
	}
	if job == nil || job.ID != jobID {
		c.replyError(id, 21, "job not found")
		return
	}
	if len(xn2hex) != job.Xn2Size*2 || len(ntimeHex) != 8 || len(nonceHex) != 8 {
		c.replyError(id, 20, "bad submit field size")
		return
	}
	xn2, err := hex.DecodeString(xn2hex)
	if err != nil {
		c.replyError(id, 20, "bad extranonce2")
		return
	}
	nt, err1 := strconv.ParseUint(ntimeHex, 16, 32)
	n, err2 := strconv.ParseUint(nonceHex, 16, 32)
	if err1 != nil || err2 != nil {
		c.replyError(id, 20, "bad ntime/nonce")
		return
	}
	ntime := uint32(nt)
	nonce := uint32(n)

	now := uint32(time.Now().Unix())
	if ntime < job.Tmpl.Time {
		c.replyError(id, 20, "ntime too old")
		return
	}
	if ntime > now+7200 {
		c.replyError(id, 20, "ntime too far in the future")
		return
	}

	key := xn2hex + ":" + ntimeHex + ":" + nonceHex
	c.mu.Lock()
	if _, dup := c.seen[key]; dup {
		c.mu.Unlock()
		c.replyError(id, 22, "duplicate share")
		return
	}
	c.seen[key] = struct{}{}
	c.mu.Unlock()

	block, hash, err := job.buildBlock(xn2, ntime, nonce)
	if err != nil {
		c.rejectShare(id, 20, err.Error())
		return
	}
	hv := chain.HashToBig(hash)
	if hv.Cmp(job.Tmpl.ShareTarget) > 0 {
		c.rejectShare(id, 23, "low difficulty share")
		return
	}

	c.reply(id, true)
	c.mu.Lock()
	c.sharesOK++
	c.mu.Unlock()
	c.srv.accepted.Add(1)
	if c.srv.ledger != nil {
		c.srv.ledger.AddShare(job.Worker)
	}

	if hv.Cmp(job.Tmpl.Target) <= 0 {
		raw := hex.EncodeToString(block.Serialize())
		var res map[string]any
		err := c.srv.cfg.RPC.Call("submitblock", []any{raw}, &res)
		if err != nil {
			log.Printf("pool: submitblock: %v", err)
			return
		}
		if accepted, _ := res["accepted"].(bool); accepted {
			c.srv.blocks.Add(1)
			if c.srv.ledger != nil {
				c.srv.ledger.RecordBlock(job.Tmpl.Height, hash.String(), job.Tmpl.MinerReward)
			}
			log.Printf("pool: BLOCK height=%d hash=%s miner=%s", job.Tmpl.Height, hash, job.Worker)
			select {
			case c.srv.refresh <- struct{}{}:
			default:
			}
		} else {
			msg, _ := res["error"].(string)
			if strings.Contains(msg, "side chain") {
				log.Printf("pool: stale block height=%d hash=%s", job.Tmpl.Height, hash)
			} else {
				log.Printf("pool: block rejected height=%d hash=%s: %v", job.Tmpl.Height, hash, res["error"])
			}
		}
	}
}

func (c *conn) rejectShare(id json.RawMessage, code int, msg string) {
	c.mu.Lock()
	c.sharesNo++
	c.mu.Unlock()
	c.srv.rejected.Add(1)
	c.replyError(id, code, msg)
}

func stratumPrev(h chain.Hash) string {
	b := make([]byte, 32)
	copy(b, h[:])
	for i := 0; i < 32; i += 4 {
		b[i], b[i+1], b[i+2], b[i+3] = b[i+3], b[i+2], b[i+1], b[i]
	}
	return hex.EncodeToString(b)
}

func (c *conn) reply(id json.RawMessage, result any) {
	if id == nil {
		id = json.RawMessage("null")
	}
	msg := map[string]any{"id": id, "result": result, "error": nil}
	c.send(msg)
}

func (c *conn) replyError(id json.RawMessage, code int, message string) {
	if id == nil {
		id = json.RawMessage("null")
	}
	msg := map[string]any{"id": id, "result": nil, "error": []any{code, message, nil}}
	c.send(msg)
}

func (c *conn) send(v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	if _, err := c.bw.Write(data); err != nil {
		return
	}
	if err := c.bw.WriteByte('\n'); err != nil {
		return
	}
	_ = c.bw.Flush()
}

func shareHashrate(tmpl *Template, shares uint64, elapsed float64) float64 {
	if tmpl == nil || shares == 0 || elapsed <= 0 {
		return 0
	}
	target := new(big.Int).Add(tmpl.ShareTarget, big.NewInt(1))
	num := new(big.Float).SetInt(new(big.Int).Lsh(big.NewInt(1), 256))
	perShare, _ := new(big.Float).Quo(num, new(big.Float).SetInt(target)).Float64()
	return perShare * float64(shares) / elapsed
}

func (s *Server) serveStats(addr string) {
	mux := http.NewServeMux()
	mux.HandleFunc("/stats", func(w http.ResponseWriter, r *http.Request) {
		s.mu.RLock()
		tmpl := s.tmpl
		conns := make([]map[string]any, 0, len(s.conns))
		for c := range s.conns {
			c.mu.Lock()
			elapsed := time.Since(c.connected).Seconds()
			if elapsed < 1 {
				elapsed = 1
			}
			conns = append(conns, map[string]any{
				"miner":         c.address.String(),
				"authorized":    c.authorized,
				"shares_ok":     c.sharesOK,
				"shares_bad":    c.sharesNo,
				"connected_sec": int64(elapsed),
				"hashrate":      shareHashrate(tmpl, c.sharesOK, elapsed),
			})
			c.mu.Unlock()
		}
		s.mu.RUnlock()
		uptime := time.Since(s.started).Seconds()
		if uptime < 1 {
			uptime = 1
		}
		out := map[string]any{
			"name":            s.cfg.Name,
			"uptime_sec":      int64(uptime),
			"connections":     len(conns),
			"shares_accepted": s.accepted.Load(),
			"shares_rejected": s.rejected.Load(),
			"blocks_found":    s.blocks.Load(),
			"hashrate":        shareHashrate(tmpl, s.accepted.Load(), uptime),
			"miners":          conns,
		}
		if s.ledger != nil {
			out["shared"] = s.ledger.Stats()
		}
		if tmpl != nil {
			out["height"] = tmpl.Height
			out["prevhash"] = tmpl.Prev.String()
			out["bits"] = fmt.Sprintf("%08x", tmpl.Bits)
			out["share_target"] = fmt.Sprintf("%064x", tmpl.ShareTarget)
			out["network_target"] = fmt.Sprintf("%064x", tmpl.Target)
			out["difficulty"] = difficultyFor(tmpl.Target)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	log.Printf("pool stats on http://%s/stats", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Printf("stats server: %v", err)
	}
}
