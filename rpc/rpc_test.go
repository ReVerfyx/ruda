package rpc

import (
	"testing"

	"ruda/chain"
)

func TestParseAmount(t *testing.T) {
	cases := []struct {
		in   string
		want uint64
		ok   bool
	}{
		{"1", chain.GrainsPerCoin, true},
		{"0.00000001", 1, true},
		{"1.5", 150_000_000, true},
		{"210000", 210_000 * chain.GrainsPerCoin, true},
		{"0", 0, true},
		{"1.12345678", 112_345_678, true},
		{"1.123456789", 0, false},
		{"-1", 0, false},
		{"abc", 0, false},
		{"", 0, false},
		{"1..2", 0, false},
	}
	for _, c := range cases {
		got, err := ParseAmount(c.in)
		if c.ok {
			if err != nil {
				t.Fatalf("%q: %v", c.in, err)
			}
			if got != c.want {
				t.Fatalf("%q: got %d want %d", c.in, got, c.want)
			}
		} else if err == nil {
			t.Fatalf("%q: expected error", c.in)
		}
	}
}

func TestFormatAmount(t *testing.T) {
	cases := map[uint64]string{
		0:                     "0",
		1:                     "0.00000001",
		chain.GrainsPerCoin:   "1",
		150_000_000:           "1.5",
		210_000 * chain.GrainsPerCoin: "210000",
	}
	for grains, want := range cases {
		if got := FormatAmount(grains); got != want {
			t.Fatalf("%d: got %q want %q", grains, got, want)
		}
	}
}
