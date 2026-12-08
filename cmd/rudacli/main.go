package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"ruda/rpcclient"
)

func main() {
	rpcURL := flag.String("rpc", "http://127.0.0.1:9332", "rpc url")
	token := flag.String("token", "", "rpc token")
	tokenFile := flag.String("token-file", "", "file with rpc token")
	regtest := flag.Bool("regtest", false, "use regtest defaults")
	flag.Parse()

	args := flag.Args()
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: rudacli [flags] <method> [args...]")
		fmt.Fprintln(os.Stderr, "examples:")
		fmt.Fprintln(os.Stderr, "  rudacli getinfo")
		fmt.Fprintln(os.Stderr, "  rudacli getbalance")
		fmt.Fprintln(os.Stderr, "  rudacli getnewaddress")
		fmt.Fprintln(os.Stderr, "  rudacli sendtoaddress R... 1.5")
		fmt.Fprintln(os.Stderr, "  rudacli getblock 12")
		fmt.Fprintln(os.Stderr, "  rudacli importkey <32-byte-hex-seed>")
		os.Exit(2)
	}
	net := "mainnet"
	port := 9332
	if *regtest {
		net = "regtest"
		port = 19332
	}
	if *rpcURL == "http://127.0.0.1:9332" && *regtest {
		*rpcURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	}
	tok := *token
	if tok == "" {
		path := *tokenFile
		if path == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				fail("home dir: %v", err)
			}
			path = filepath.Join(home, ".ruda", net, "rpc.token")
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			fail("read token: %v", err)
		}
		tok = strings.TrimSpace(string(raw))
	}

	params := make([]any, 0, len(args)-1)
	for _, a := range args[1:] {
		params = append(params, convertArg(a))
	}
	client := rpcclient.New(*rpcURL, tok)
	var result json.RawMessage
	if err := client.Call(args[0], params, &result); err != nil {
		fail("%v", err)
	}
	var pretty any
	if err := json.Unmarshal(result, &pretty); err != nil {
		fmt.Println(string(result))
		return
	}
	out, err := json.MarshalIndent(pretty, "", "  ")
	if err != nil {
		fmt.Println(string(result))
		return
	}
	fmt.Println(string(out))
}

func convertArg(s string) any {
	if v, err := strconv.ParseUint(s, 10, 64); err == nil {
		return v
	}
	if v, err := strconv.ParseBool(s); err == nil {
		return v
	}
	return s
}

func fail(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
