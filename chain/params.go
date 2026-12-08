package chain

const (
	CoinName    = "Ruda"
	CoinTicker  = "RDA"
	GrainsPerCoin = uint64(100_000_000)
)

// Params holds every consensus-critical network constant.
type Params struct {
	Network          string
	P2PPort          int
	RPCPort          int
	TargetSpacing    int64 // seconds between blocks
	RetargetInterval int64 // blocks between difficulty adjustments
	InitialBits      uint32
	HalvingInterval  uint64
	InitialSubsidy   uint64 // grains per block at height 1
	GenesisTime      uint32
	GenesisMessage   string
	TreasuryAddress  string // premine and community-fund address
	Premine          uint64 // grains paid in the genesis block
	FundPercent      uint64 // percent of block subsidy sent to TreasuryAddress
	CoinbaseMaturity uint64 // blocks before a coinbase output can be spent
	MinFee           uint64 // grains, minimum fee per transaction
	MaxBlockBytes    int
	MaxReorg         uint64
	AllowMinDifficulty bool // regtest: accept InitialBits on every block
	FutureDrift      int64  // seconds a timestamp may be ahead of local time
	ProtocolVersion  uint32
	DefaultSeeds     []string
}

var Mainnet = &Params{
	Network:            "mainnet",
	P2PPort:            9333,
	RPCPort:            9332,
	TargetSpacing:      600,
	RetargetInterval:   2016,
	InitialBits:        0x1e00ffff,
	HalvingInterval:    210_000,
	InitialSubsidy:     5_000_000, // 0.05 RDA
	GenesisTime:        1796707800,
	GenesisMessage:     "Ruda mainnet v2: 21 RDA fund, 0.05 RDA block, 21k supply. 2026-12-08",
	TreasuryAddress:    "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3",
	Premine:            21 * GrainsPerCoin,
	FundPercent:        10,
	CoinbaseMaturity:   100,
	MinFee:             10_000,
	MaxBlockBytes:      1_000_000,
	MaxReorg:           100,
	AllowMinDifficulty: false,
	FutureDrift:        2 * 60 * 60,
	ProtocolVersion:    1,
}

var Regtest = &Params{
	Network:            "regtest",
	P2PPort:            19333,
	RPCPort:            19332,
	TargetSpacing:      600,
	RetargetInterval:   2016,
	InitialBits:        0x207fffff,
	HalvingInterval:    210_000,
	InitialSubsidy:     5_000_000, // 0.05 RDA
	GenesisTime:        1796707800,
	GenesisMessage:     "Ruda regtest v2",
	TreasuryAddress:    "Ra7sAgUK7ABu8prAjJe5YfUiEnR9pRhD5b3",
	Premine:            21 * GrainsPerCoin,
	FundPercent:        10,
	CoinbaseMaturity:   5,
	MinFee:             10_000,
	MaxBlockBytes:      1_000_000,
	MaxReorg:           100,
	AllowMinDifficulty: true,
	FutureDrift:        2 * 60 * 60,
	ProtocolVersion:    1,
}

// Subsidy returns the block subsidy in grains for the given height.
func (p *Params) Subsidy(height uint64) uint64 {
	if height == 0 {
		return p.Premine
	}
	halvings := height / p.HalvingInterval
	if halvings >= 64 {
		return 0
	}
	return p.InitialSubsidy >> halvings
}

// FundShare returns the community-fund part of the subsidy for a height.
func (p *Params) FundShare(height uint64) uint64 {
	return p.Subsidy(height) * p.FundPercent / 100
}

const MaxMoney = uint64(2_200_000_000_000_000) // hard upper bound, grains
