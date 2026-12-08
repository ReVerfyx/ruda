package p2p

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"ruda/chain"
)

const (
	protocolVersion = 1
	maxMessageSize  = 10 * 1024 * 1024
	maxBatchBlocks  = 100
	agentName       = "rudad/0.1"
)

type Msg struct {
	Type   string   `json:"type"`
	Proto  uint32   `json:"proto,omitempty"`
	Height uint64   `json:"height,omitempty"`
	Agent  string   `json:"agent,omitempty"`
	From   uint64   `json:"from,omitempty"`
	Count  uint64   `json:"count,omitempty"`
	Blocks []string `json:"blocks,omitempty"`
	Block  string   `json:"block,omitempty"`
	Tx     string   `json:"tx,omitempty"`
}

type PeerInfo struct {
	Addr    string `json:"addr"`
	Height  uint64 `json:"height"`
	Inbound bool   `json:"inbound"`
	Agent   string `json:"agent"`
}

type peer struct {
	conn    net.Conn
	srv     *Server
	send    chan Msg
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	height  uint64
	agent   string
	inbound bool
}

func (p *peer) close() {
	p.once.Do(func() {
		close(p.done)
		p.conn.Close()
	})
}

func (p *peer) trySend(m Msg) {
	select {
	case p.send <- m:
	default:
	}
}

func (p *peer) writeLoop() {
	for {
		select {
		case <-p.done:
			return
		case m := <-p.send:
			raw, err := json.Marshal(m)
			if err != nil {
				continue
			}
			if len(raw) > maxMessageSize {
				continue
			}
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(raw)))
			p.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
			if _, err := p.conn.Write(lenBuf[:]); err != nil {
				p.close()
				return
			}
			if _, err := p.conn.Write(raw); err != nil {
				p.close()
				return
			}
		}
	}
}

type Server struct {
	chain   *chain.Chain
	listen  string
	seeds   []string
	mu      sync.Mutex
	peers   map[*peer]struct{}
	out     int
	ln      net.Listener
	stop    chan struct{}
	stopped sync.Once
	wg      sync.WaitGroup
}

func NewServer(c *chain.Chain, listen string, seeds []string) *Server {
	return &Server{
		chain:  c,
		listen: listen,
		seeds:  seeds,
		peers:  make(map[*peer]struct{}),
		stop:   make(chan struct{}),
	}
}

func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return fmt.Errorf("p2p listen: %w", err)
	}
	s.ln = ln
	s.wg.Add(2)
	go s.acceptLoop()
	go s.broadcastLoop()
	go s.dialLoop()
	log.Printf("p2p: listening on %s", s.listen)
	return nil
}

func (s *Server) Stop() {
	s.stopped.Do(func() {
		close(s.stop)
		if s.ln != nil {
			s.ln.Close()
		}
		s.mu.Lock()
		for p := range s.peers {
			p.close()
		}
		s.mu.Unlock()
	})
	s.wg.Wait()
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			select {
			case <-s.stop:
				return
			default:
				log.Printf("p2p: accept: %v", err)
				continue
			}
		}
		go s.handleConn(conn, true)
	}
}

func (s *Server) broadcastLoop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		case b := <-s.chain.Blocks():
			raw := hex.EncodeToString(b.Serialize())
			s.broadcast(Msg{Type: "block", Block: raw})
		}
	}
}

func (s *Server) broadcast(m Msg) {
	s.mu.Lock()
	peers := make([]*peer, 0, len(s.peers))
	for p := range s.peers {
		peers = append(peers, p)
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.trySend(m)
	}
}

func (s *Server) BuildBroadcastTx(tx *chain.Tx) {
	raw := hex.EncodeToString(tx.Serialize())
	s.broadcast(Msg{Type: "tx", Tx: raw})
}

func (s *Server) dialLoop() {
	s.dialSeeds()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-ticker.C:
			s.dialSeeds()
		}
	}
}

func (s *Server) dialSeeds() {
	s.mu.Lock()
	tooMany := s.out >= 8
	s.mu.Unlock()
	if tooMany {
		return
	}
	for _, seed := range s.seeds {
		select {
		case <-s.stop:
			return
		default:
		}
		if s.connected(seed) {
			continue
		}
		conn, err := net.DialTimeout("tcp", seed, 8*time.Second)
		if err != nil {
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(conn, false)
		}()
	}
}

func (s *Server) connected(addr string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.peers {
		if p.conn.RemoteAddr().String() == addr {
			return true
		}
	}
	return false
}

func (s *Server) handleConn(conn net.Conn, inbound bool) {
	p := &peer{
		conn:    conn,
		srv:     s,
		send:    make(chan Msg, 128),
		done:    make(chan struct{}),
		inbound: inbound,
	}
	go p.writeLoop()
	defer func() {
		p.close()
		s.dropPeer(p)
	}()
	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	reader := bufio.NewReader(conn)
	first := true
	p.trySend(Msg{Type: "version", Proto: protocolVersion, Height: s.chain.Height(), Agent: agentName})
	for {
		var lenBuf [4]byte
		if _, err := io.ReadFull(reader, lenBuf[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint32(lenBuf[:])
		if n == 0 || n > maxMessageSize {
			return
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(reader, buf); err != nil {
			return
		}
		var m Msg
		if err := json.Unmarshal(buf, &m); err != nil {
			return
		}
		conn.SetReadDeadline(time.Now().Add(5 * time.Minute))
		if first {
			if m.Type != "version" {
				return
			}
			first = false
		}
		s.handleMessage(p, m)
	}
}

func (s *Server) dropPeer(p *peer) {
	s.mu.Lock()
	if _, ok := s.peers[p]; ok {
		delete(s.peers, p)
		if !p.inbound {
			s.out--
		}
	}
	s.mu.Unlock()
}

func (s *Server) addPeer(p *peer) {
	s.mu.Lock()
	s.peers[p] = struct{}{}
	if !p.inbound {
		s.out++
	}
	count := len(s.peers)
	s.mu.Unlock()
	log.Printf("p2p: peer connected %s (inbound=%v), total=%d", p.conn.RemoteAddr(), p.inbound, count)
}

func (s *Server) handleMessage(p *peer, m Msg) {
	switch m.Type {
	case "version":
		already := false
		s.mu.Lock()
		_, already = s.peers[p]
		s.mu.Unlock()
		host, _, _ := net.SplitHostPort(p.conn.RemoteAddr().String())
		_ = host
		p.mu.Lock()
		p.height = m.Height
		p.agent = m.Agent
		p.mu.Unlock()
		if !already {
			s.addPeer(p)
		}
		p.trySend(Msg{Type: "verack"})
		if m.Height > s.chain.Height() {
			s.requestBlocks(p, s.chain.Height())
		}
	case "verack":
	case "getblocks":
		from := m.From
		count := m.Count
		if count == 0 || count > maxBatchBlocks {
			count = maxBatchBlocks
		}
		var blocks []string
		height := s.chain.Height()
		for i := uint64(0); i < count; i++ {
			h := from + i
			if h > height {
				break
			}
			b, err := s.chain.GetBlockByHeight(h)
			if err != nil {
				break
			}
			blocks = append(blocks, hex.EncodeToString(b.Serialize()))
		}
		p.trySend(Msg{Type: "blocks", Blocks: blocks})
	case "blocks":
		before := s.chain.Height()
		for _, raw := range m.Blocks {
			data, err := hex.DecodeString(raw)
			if err != nil {
				return
			}
			b, err := chain.DeserializeBlock(data)
			if err != nil {
				return
			}
			if err := s.chain.ProcessBlock(b); err != nil {
				if errors.Is(err, chain.ErrKnownBlock) || errors.Is(err, chain.ErrSideChain) {
					continue
				}
				return
			}
		}
		after := s.chain.Height()
		p.mu.Lock()
		peerHeight := p.height
		p.mu.Unlock()
		if after > before && after < peerHeight {
			s.requestBlocks(p, after)
		}
	case "block":
		data, err := hex.DecodeString(m.Block)
		if err != nil {
			return
		}
		b, err := chain.DeserializeBlock(data)
		if err != nil {
			return
		}
		if err := s.chain.ProcessBlock(b); err != nil {
			return
		}
	case "tx":
		data, err := hex.DecodeString(m.Tx)
		if err != nil {
			return
		}
		tx, err := chain.DeserializeTx(data)
		if err != nil {
			return
		}
		if err := s.chain.AddToMempool(tx); err != nil {
			return
		}
		s.broadcast(Msg{Type: "tx", Tx: m.Tx})
	case "ping":
		p.trySend(Msg{Type: "pong"})
	case "pong":
	}
}

func (s *Server) requestBlocks(p *peer, from uint64) {
	height := s.chain.Height()
	if from > height {
		return
	}
	start := uint64(0)
	if height >= 20 {
		start = height - 20
	}
	if from > 0 && from < start {
		start = from
	}
	p.trySend(Msg{Type: "getblocks", From: start, Count: maxBatchBlocks})
}

func (s *Server) PeerInfo() []PeerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PeerInfo, 0, len(s.peers))
	for p := range s.peers {
		p.mu.Lock()
		info := PeerInfo{
			Addr:    p.conn.RemoteAddr().String(),
			Height:  p.height,
			Inbound: p.inbound,
			Agent:   p.agent,
		}
		p.mu.Unlock()
		out = append(out, info)
	}
	return out
}

func (s *Server) PeerCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.peers)
}
