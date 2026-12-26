package main

import (
	"fmt"
	"os"

	"github.com/layervai/qurl-connector/pkg/share"
)

func init() {
	if len(os.Args) == 2 && os.Args[1] == "__tunnel-socket" {
		if err := share.ServeTunnelSocket(os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, "qURL tunnel socket:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}
