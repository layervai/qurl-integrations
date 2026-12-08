package main

import (
	"bytes"
	"strings"
	"testing"

	goliblog "github.com/fatedier/golib/log"
)

func TestFRPVerboseLogsOnlyTLSAtDebugLevel(t *testing.T) {
	var stderr bytes.Buffer
	logger := goliblog.New(goliblog.WithLevel(goliblog.DebugLevel),
		goliblog.WithOutput(frpVerboseWriter{&stderr}))
	const parameters = "tunnel TLS negotiated: protocol=tcp version=TLS 1.3 group=X25519MLKEM768 server_verified=true"
	logger.Infof("normal diagnostic")
	logger.Debugf("private debug detail")
	logger.Debugf("[private-run-id] %s", parameters)
	logger.Debugf("%s private extra field", parameters)
	got := stderr.String()
	if !strings.Contains(got, "normal diagnostic") || strings.Count(got, parameters+"\n") != 1 ||
		strings.Contains(got, "private") {
		t.Fatalf("unexpected verbose output: %q", got)
	}
}
