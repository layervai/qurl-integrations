package main

import (
	"io"
	"regexp"
	"time"

	frplog "github.com/fatedier/frp/pkg/util/log"
	goliblog "github.com/fatedier/golib/log"
)

// TODO(upstream-contract): keep the allowlist in sync with FRP's tunnel TLS log.
var frpTunnelTLSParameters = regexp.MustCompile(`tunnel TLS negotiated: protocol=[a-z0-9]+ version=[a-zA-Z0-9. ]+ group=[a-zA-Z0-9_()]+ server_verified=(true|false)\n$`)

type frpVerboseWriter struct{ io.Writer }

func (w frpVerboseWriter) WriteLog(line []byte, level goliblog.Level, _ time.Time) (int, error) {
	if level != goliblog.DebugLevel {
		return w.Write(line)
	}
	// Forward only the handshake fields. The FRP log prefix can contain run IDs.
	if parameters := frpTunnelTLSParameters.Find(line); parameters != nil {
		if _, err := w.Write(parameters); err != nil {
			return 0, err
		}
	}
	return len(line), nil
}

// redirectFRPLogsToStderr keeps the embedded tunnel engine from writing
// diagnostics to stdout, which is reserved for command data.
func redirectFRPLogsToStderr(opts *globalOpts) {
	level := goliblog.WarnLevel
	out := goliblog.NewConsoleWriter(goliblog.ConsoleConfig{}, opts.streams.Err)
	if opts.verbose {
		level = goliblog.DebugLevel
		out = frpVerboseWriter{out}
	}
	frplog.Logger = goliblog.New(
		goliblog.WithCaller(false),
		goliblog.WithLevel(level),
		goliblog.WithOutput(out),
	)
}
