package main

import (
	"github.com/layervai/qurl-connector/pkg/share"
	"os"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "__tunnel-socket" {
		if err := share.ServeTunnelSocket(os.Stdin); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
