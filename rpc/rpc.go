package rpc

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ruda/chain"
	"ruda/p2p"
	"ruda/wallet"
)

type Server struct {
	chain     *chain.Chain
	wallet    *wallet.Wallet
	p2p       *p2p.Server
	token     string
	listen    string
	stopFunc  func()
	httpSrv   *http.Server
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	ID      json.RawMessage `json:"id,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

func LoadOrCreateToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err == nil {
		t := strings.TrimSpace(string(raw))
		if len(t) >= 32 {
			return t, nil
		}
	}
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	token := hex.EncodeToString(buf)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		return "", err
	}
	return token, nil
}

func NewServer(c *chain.Chain, w *wallet.Wallet, p *p2p.Server, listen, token string, stopFunc func()) *Server {
	return &Server{chain: c, wallet: w, p2p: p, listen: listen, token: token, stopFunc: stopFunc}
}

func (s *Server) Start() error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handle)
	s.httpSrv = &http.Server{
		Addr:         s.listen,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
	}
	go func() {
		if err := s.httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			fmt.Fprintf(os.Stderr, "rpc: %v\n", err)
		}
	}()
	fmt.Printf("rpc: listening on %s (token file required)\n", s.listen)
	return nil
}

func (s *Server) Shutdown() error {
	if s.httpSrv == nil {
		return nil
	}
	return s.httpSrv.Close()
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	auth := r.Header.Get("Authorization")
	token := strings.TrimPrefix(auth, "Bearer ")
	if token == "" {
		token = r.Header.Get("X-Auth-Token")
	}
	if token != s.token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req request
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	if err := dec.Decode(&req); err != nil {
		writeError(w, nil, -32700, "parse error")
		return
	}
	result, rerr := s.dispatch(req.Method, req.Params)
	if rerr != nil {
		writeError(w, req.ID, rerr.Code, rerr.Message)
		return
	}
	resp := response{JSONRPC: "2.0", ID: req.ID, Result: result}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(resp)
}

func writeError(w http.ResponseWriter, id json.RawMessage, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (s *Server) dispatch(method string, params json.RawMessage) (any, *rpcError) {
	var args []json.RawMessage
	if len(params) > 0 {
		if err := json.Unmarshal(params, &args); err != nil {
			return nil, &rpcError{-32602, "params must be an array"}
		}
	}
	switch method {
	case "getinfo":
		return s.getInfo()
	case "getblockcount":
		return s.chain.Height(), nil
	case "getbestblockhash":
		return s.chain.TipHash().String(), nil
	case "getblockhash":
		var height uint64
		if err := decodeArgs(args, &height); err != nil {
			return nil, &rpcError{-32602, err.Error()}
		}
		h, ok := s.chain.GetHashByHeight(height)
		if !ok {
			return nil, &rpcError{-8, "block height out of range"}
		}
		return h.String(), nil
	case "getblock":
		return s.getBlock(args)
	case "getrawmempool":
		ids := s.chain.Mempool().IDs()
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = id.String()
		}
		return out, nil
	case "getrawtransaction", "gettx":
		return s.getTx(args)
	case "getbalance":
		addrs := s.wallet.Addresses()
		if len(args) > 0 {
			var addrStr string
			if err := json.Unmarshal(args[0], &addrStr); err != nil {
				return nil, &rpcError{-32602, "address must be a string"}
			}
			addr, err := chain.ParseAddress(addrStr)
			if err != nil {
				return nil, &rpcError{-5, err.Error()}
			}
			addrs = []chain.Address{addr}
		}
		grains, err := s.chain.Balance(addrs, 1)
		if err != nil {
			return nil, &rpcError{-1, err.Error()}
		}
		return map[string]any{"grains": grains, "rda": FormatAmount(grains)}, nil
	case "getutxos":
		return s.getUTXOs(args)
	case "getnewaddress":
		addr, err := s.wallet.NewAddress()
		if err != nil {
			return nil, &rpcError{-1, err.Error()}
		}
		return addr, nil
	case "listaddresses":
		return s.wallet.AddressStrings(), nil
	case "importkey":
		var seedHex string
		if err := decodeArgs(args, &seedHex); err != nil {
			return nil, &rpcError{-32602, err.Error()}
		}
		addr, err := s.wallet.ImportKey(seedHex)
		if err != nil {
			return nil, &rpcError{-5, err.Error()}
		}
		return addr, nil
	case "sendtoaddress":
		return s.sendToAddress(args)
	case "sendrawtransaction":
		return s.sendRawTransaction(args)
	case "getblocktemplate":
		return s.getBlockTemplate()
	case "submitblock":
		return s.submitBlock(args)
	case "validateaddress":
		var addrStr string
		if err := decodeArgs(args, &addrStr); err != nil {
			return nil, &rpcError{-32602, err.Error()}
		}
		addr, err := chain.ParseAddress(addrStr)
		if err != nil {
			return map[string]any{"isvalid": false, "error": err.Error()}, nil
		}
		return map[string]any{"isvalid": true, "address": addr.String()}, nil
	case "getpeerinfo":
		if s.p2p == nil {
			return []p2p.PeerInfo{}, nil
		}
		return s.p2p.PeerInfo(), nil
	case "getmininginfo":
		tmpl, err := s.chain.BlockTemplate()
		if err != nil {
			return nil, &rpcError{-1, err.Error()}
		}
		return map[string]any{
			"height":   tmpl.Height,
			"bits":     tmpl.Bits,
			"target":   fmt.Sprintf("%064x", tmpl.Target),
			"subsidy":  FormatAmount(tmpl.Subsidy),
			"fund":     FormatAmount(tmpl.Fund),
			"network":  s.chain.Params().Network,
			"mempool":  s.chain.Mempool().Len(),
		}, nil
	case "stop":
		if s.stopFunc != nil {
			go s.stopFunc()
		}
		return "stopping", nil
	case "help":
		return []string{
			"getinfo", "getblockcount", "getbestblockhash", "getblockhash", "getblock",
			"getrawmempool", "getrawtransaction", "gettx", "getbalance", "getutxos", "getnewaddress",
			"listaddresses", "importkey", "sendtoaddress", "sendrawtransaction", "getblocktemplate",
			"submitblock", "validateaddress", "getpeerinfo", "getmininginfo", "stop",
		}, nil
	default:
		return nil, &rpcError{-32601, "method not found: " + method}
	}
}

func (s *Server) getInfo() (any, *rpcError) {
	height, hash := s.chain.Height(), s.chain.TipHash()
	difficulty := 0.0
	if b, err := s.chain.GetBlockByHash(hash); err == nil {
		if t, err := chain.CompactToTarget(b.Header.Bits); err == nil && t.Sign() > 0 {
			if limit, err := chain.CompactToTarget(s.chain.Params().InitialBits); err == nil && limit.Sign() > 0 {
				ratio := new(big.Rat).SetFrac(limit, t)
				difficulty, _ = ratio.Float64()
			}
		}
	}
	peers := 0
	if s.p2p != nil {
		peers = s.p2p.PeerCount()
	}
	return map[string]any{
		"network":    s.chain.Params().Network,
		"height":     height,
		"bestblock":  hash.String(),
		"difficulty": difficulty,
		"peers":      peers,
		"mempool":    s.chain.Mempool().Len(),
		"version":    "rudad 0.1",
		"time":       time.Now().Unix(),
	}, nil
}

func (s *Server) getBlock(args []json.RawMessage) (any, *rpcError) {
	var idStr string
	if len(args) < 1 {
		return nil, &rpcError{-32602, "getblock <hash|height> [verbose]"}
	}
	if err := json.Unmarshal(args[0], &idStr); err != nil {
		var height uint64
		if err := json.Unmarshal(args[0], &height); err != nil {
			return nil, &rpcError{-32602, "argument must be a hash or height"}
		}
		h, ok := s.chain.GetHashByHeight(height)
		if !ok {
			return nil, &rpcError{-8, "block not found"}
		}
		idStr = h.String()
	}
	hash, err := chain.HashFromString(idStr)
	if err != nil {
		if height, convErr := parseUint(idStr); convErr == nil {
			if h, ok := s.chain.GetHashByHeight(height); ok {
				hash = h
				err = nil
			}
		}
	}
	if err != nil {
		return nil, &rpcError{-8, "block not found"}
	}
	block, err := s.chain.GetBlockByHash(hash)
	if err != nil {
		return nil, &rpcError{-8, "block not found"}
	}
	height, _, _ := s.chain.Store().GetBlockIndex(hash)
	verbose := true
	if len(args) > 1 {
		_ = json.Unmarshal(args[1], &verbose)
	}
	if !verbose {
		return hex.EncodeToString(block.Serialize()), nil
	}
	txids := make([]string, len(block.Txs))
	for i, tx := range block.Txs {
		txids[i] = tx.ID().String()
	}
	return map[string]any{
		"hash":       hash.String(),
		"height":     height,
		"time":       block.Header.Time,
		"bits":       block.Header.Bits,
		"nonce":      block.Header.Nonce,
		"prev":       block.Header.PrevHash.String(),
		"merkle":     block.Header.MerkleRoot.String(),
		"txcount":    len(block.Txs),
		"tx":         txids,
		"size":       len(block.Serialize()),
	}, nil
}

func (s *Server) getTx(args []json.RawMessage) (any, *rpcError) {
	var idStr string
	if err := decodeArgs(args, &idStr); err != nil {
		return nil, &rpcError{-32602, err.Error()}
	}
	id, err := chain.HashFromString(idStr)
	if err != nil {
		return nil, &rpcError{-8, "invalid txid"}
	}
	view := func(tx *chain.Tx) map[string]any {
		ins := make([]map[string]any, len(tx.Ins))
		for i, in := range tx.Ins {
			ins[i] = map[string]any{"txid": in.PrevTx.String(), "vout": in.PrevIndex}
		}
		outs := make([]map[string]any, len(tx.Outs))
		for i, out := range tx.Outs {
			outs[i] = map[string]any{"value_rda": FormatAmount(out.Value), "grains": out.Value, "address": out.Addr.String()}
		}
		return map[string]any{"txid": tx.ID().String(), "hex": hex.EncodeToString(tx.Serialize()), "vin": ins, "vout": outs}
	}
	for _, tx := range s.chain.Mempool().All() {
		if tx.ID() == id {
			res := view(tx)
			res["mempool"] = true
			return res, nil
		}
	}
	return nil, &rpcError{-5, "transaction not found (only mempool lookup is supported)"}
}

func (s *Server) getUTXOs(args []json.RawMessage) (any, *rpcError) {
	if len(args) < 1 {
		return nil, &rpcError{-32602, "address required"}
	}
	var addrStr string
	if err := json.Unmarshal(args[0], &addrStr); err != nil {
		return nil, &rpcError{-32602, "address must be a string"}
	}
	addr, err := chain.ParseAddress(addrStr)
	if err != nil {
		return nil, &rpcError{-5, err.Error()}
	}
	minConf := uint64(1)
	if len(args) > 1 {
		var n uint64
		if err := json.Unmarshal(args[1], &n); err != nil {
			return nil, &rpcError{-32602, "minconf must be a number"}
		}
		minConf = n
	}
	utxos, err := s.chain.SpendableUTXOs([]chain.Address{addr}, minConf)
	if err != nil {
		return nil, &rpcError{-1, err.Error()}
	}
	out := make([]map[string]any, 0, len(utxos))
	var total uint64
	for _, u := range utxos {
		out = append(out, map[string]any{
			"txid":     u.Op.TxID.String(),
			"vout":     u.Op.Index,
			"grains":   u.UTXO.Value,
			"value":    FormatAmount(u.UTXO.Value),
			"height":   u.UTXO.Height,
			"coinbase": u.UTXO.Coinbase,
		})
		total += u.UTXO.Value
	}
	return map[string]any{"address": addr.String(), "utxos": out, "count": len(out), "grains": total, "rda": FormatAmount(total)}, nil
}

func (s *Server) sendToAddress(args []json.RawMessage) (any, *rpcError) {
	var addrStr, amountStr string
	if len(args) < 2 {
		return nil, &rpcError{-32602, "sendtoaddress <address> <amount>"}
	}
	if err := json.Unmarshal(args[0], &addrStr); err != nil {
		return nil, &rpcError{-32602, "address must be a string"}
	}
	if err := unmarshalAmount(args[1], &amountStr); err != nil {
		return nil, &rpcError{-32602, err.Error()}
	}
	addr, err := chain.ParseAddress(addrStr)
	if err != nil {
		return nil, &rpcError{-5, err.Error()}
	}
	amount, err := ParseAmount(amountStr)
	if err != nil {
		return nil, &rpcError{-5, err.Error()}
	}
	txid, err := s.wallet.Send(s.chain, addr, amount)
	if err != nil {
		return nil, &rpcError{-4, err.Error()}
	}
	if s.p2p != nil {
		if tx, err := findMempoolTx(s.chain, txid); err == nil {
			s.p2p.BuildBroadcastTx(tx)
		}
	}
	return txid.String(), nil
}

func (s *Server) sendRawTransaction(args []json.RawMessage) (any, *rpcError) {
	var raw string
	if err := decodeArgs(args, &raw); err != nil {
		return nil, &rpcError{-32602, err.Error()}
	}
	data, err := hex.DecodeString(raw)
	if err != nil {
		return nil, &rpcError{-22, "invalid hex"}
	}
	tx, err := chain.DeserializeTx(data)
	if err != nil {
		return nil, &rpcError{-22, err.Error()}
	}
	if err := s.chain.AddToMempool(tx); err != nil {
		return nil, &rpcError{-26, err.Error()}
	}
	if s.p2p != nil {
		s.p2p.BuildBroadcastTx(tx)
	}
	return tx.ID().String(), nil
}

func (s *Server) getBlockTemplate() (any, *rpcError) {
	tmpl, err := s.chain.BlockTemplate()
	if err != nil {
		return nil, &rpcError{-1, err.Error()}
	}
	txs := make([]string, len(tmpl.Txs))
	for i, tx := range tmpl.Txs {
		txs[i] = hex.EncodeToString(tx.Serialize())
	}
	return map[string]any{
		"height":       tmpl.Height,
		"prevhash":     tmpl.PrevHash.String(),
		"time":         tmpl.Time,
		"bits":         tmpl.Bits,
		"target":       fmt.Sprintf("%064x", tmpl.Target),
		"subsidy":      tmpl.Subsidy,
		"fund":         tmpl.Fund,
		"fees":         tmpl.Fees,
		"miner_reward": tmpl.MinerReward,
		"treasury":     tmpl.Treasury.String(),
		"txs":          txs,
	}, nil
}

func (s *Server) submitBlock(args []json.RawMessage) (any, *rpcError) {
	var raw string
	if err := decodeArgs(args, &raw); err != nil {
		return nil, &rpcError{-32602, err.Error()}
	}
	data, err := hex.DecodeString(raw)
	if err != nil {
		return nil, &rpcError{-22, "invalid hex"}
	}
	block, err := chain.DeserializeBlock(data)
	if err != nil {
		return nil, &rpcError{-22, err.Error()}
	}
	if err := s.chain.ProcessBlock(block); err != nil {
		if err == chain.ErrKnownBlock {
			return map[string]any{"accepted": true, "known": true, "hash": block.ID().String()}, nil
		}
		return map[string]any{"accepted": false, "error": err.Error()}, nil
	}
	return map[string]any{"accepted": true, "hash": block.ID().String(), "height": s.chain.Height()}, nil
}

func decodeArgs(args []json.RawMessage, dst ...any) error {
	if len(args) < len(dst) {
		return fmt.Errorf("expected %d arguments, got %d", len(dst), len(args))
	}
	for i, d := range dst {
		if err := json.Unmarshal(args[i], d); err != nil {
			return fmt.Errorf("argument %d: %w", i, err)
		}
	}
	return nil
}

func parseUint(s string) (uint64, error) {
	var v uint64
	_, err := fmt.Sscanf(s, "%d", &v)
	return v, err
}

func findMempoolTx(c *chain.Chain, id chain.Hash) (*chain.Tx, error) {
	for _, tx := range c.Mempool().All() {
		if tx.ID() == id {
			return tx, nil
		}
	}
	return nil, fmt.Errorf("tx not found")
}

func unmarshalAmount(raw json.RawMessage, out *string) error {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		*out = s
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(raw, &n); err == nil {
		*out = n.String()
		return nil
	}
	return fmt.Errorf("amount must be a string or number")
}

// ParseAmount converts a decimal RDA string to grains with 8 decimals, exactly.
func ParseAmount(s string) (uint64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty amount")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("amount must be positive")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid amount")
	}
	whole := parts[0]
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > 8 {
		return 0, fmt.Errorf("at most 8 decimal places allowed")
	}
	for len(frac) < 8 {
		frac += "0"
	}
	w := new(big.Int)
	if whole == "" {
		whole = "0"
	}
	if _, ok := w.SetString(whole, 10); !ok {
		return 0, fmt.Errorf("invalid amount")
	}
	f := new(big.Int)
	if _, ok := f.SetString(frac, 10); !ok {
		return 0, fmt.Errorf("invalid amount")
	}
	total := new(big.Int).Mul(w, new(big.Int).SetUint64(chain.GrainsPerCoin))
	total.Add(total, f)
	if !total.IsUint64() || total.Uint64() > chain.MaxMoney {
		return 0, fmt.Errorf("amount out of range")
	}
	return total.Uint64(), nil
}

// FormatAmount converts grains to a decimal RDA string with 8 decimals trimmed.
func FormatAmount(grains uint64) string {
	whole := grains / chain.GrainsPerCoin
	frac := grains % chain.GrainsPerCoin
	s := fmt.Sprintf("%d.%08d", whole, frac)
	s = strings.TrimRight(s, "0")
	s = strings.TrimRight(s, ".")
	if s == "" {
		return "0"
	}
	return s
}
