package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"time"

	connectorconfig "github.com/layervai/qurl-connector/pkg/config"
	connectorshare "github.com/layervai/qurl-connector/pkg/share"
	"github.com/spf13/cobra"

	connectorstate "github.com/layervai/qurl-integrations/apps/cli/internal/connector/state"
	"github.com/layervai/qurl-integrations/apps/cli/internal/exitcode"
)

type originFlags struct{ ca, name string }

func (o *originFlags) bind(cmd *cobra.Command) {
	cmd.Flags().StringVar(&o.ca, "origin-ca", "", "absolute path to the trusted CA bundle for a local HTTPS origin (default system roots)")
	cmd.Flags().StringVar(&o.name, "origin-server-name", "", "certificate name and HTTP host for a local HTTPS origin (default URL host)")
}

func (o originFlags) classify(cmd *cobra.Command, raw string) (*publishTarget, error) {
	t, err := classifyPublishTarget(raw)
	if err != nil {
		return nil, err
	}
	return t, o.apply(cmd, t)
}

func (o originFlags) apply(cmd *cobra.Command, t *publishTarget) error {
	flags := cmd.Flags()
	if !flags.Changed("origin-ca") && !flags.Changed("origin-server-name") {
		return nil
	}
	if t == nil {
		return exitcode.UsageError(errors.New("pass --target with --origin-ca or --origin-server-name when restarting a share"))
	}
	if t.kind != publishTargetLocal || !t.localTarget().HTTPS() {
		return exitcode.UsageError(errors.New("--origin-ca and --origin-server-name require a local HTTPS target"))
	}
	if flags.Changed("origin-ca") && o.ca == "" || flags.Changed("origin-server-name") && o.name == "" {
		return exitcode.UsageError(errors.New("origin trust options cannot be empty"))
	}
	if err := connectorconfig.ValidateHTTPSOriginTrust(o.ca, o.name); err != nil {
		return exitcode.UsageError(err)
	}
	t.originCA = o.ca
	if o.name != "" {
		t.originName = o.name
	}
	return nil
}

// Match the Connector's system or custom root policy and Go's hybrid-first
// defaults. A failed TLS handshake must stop publication before any mutation.
func preflightHTTPS(ctx context.Context, t *connectorstate.LocalTarget) error {
	ip := net.ParseIP(t.IP)
	if ip == nil || !ip.IsLoopback() || t.Port < 1 || t.Port > 65535 {
		return errors.New("invalid local HTTPS address")
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: t.OriginServerName}
	if t.OriginCAFile != "" {
		// TODO(upstream-contract): use a dedicated CA validator when the
		// Connector exports one. Group validation needs nonempty identities
		// even before a resource has been created.
		const probeID = "preflight"
		if err := connectorshare.ValidateGroupRoutes([]connectorshare.LocalHTTPRoute{{
			RouteID: probeID, ResourcePublicKey: probeID, ConnectorRoutingID: probeID,
			LocalIP: t.IP, LocalPort: t.Port, OriginTLS: true, OriginCAFile: t.OriginCAFile, OriginServerName: t.OriginServerName,
		}}); err != nil {
			return fmt.Errorf("validate --origin-ca with the Connector: %w", err)
		}
		roots, err := originRoots(t.OriginCAFile)
		if err != nil {
			return err
		}
		cfg.RootCAs = roots
	}
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	conn, err := (&tls.Dialer{Config: cfg}).DialContext(dialCtx, "tcp", net.JoinHostPort(t.IP, strconv.Itoa(t.Port)))
	if err != nil {
		return fmt.Errorf("verify local HTTPS origin: %w", err)
	}
	return conn.Close()
}

func originRoots(path string) (*x509.CertPool, error) {
	const maxBundle = 4 << 20
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBundle {
		return nil, errors.New("--origin-ca requires a regular PEM file up to 4 MiB")
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, errors.New("cannot open --origin-ca directory")
	}
	defer func() { _ = root.Close() }()
	f, err := root.Open(filepath.Base(path))
	if err != nil {
		return nil, errors.New("cannot open --origin-ca file")
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("--origin-ca file changed while opening it")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBundle+1))
	roots := x509.NewCertPool()
	if err != nil || len(data) > maxBundle || !roots.AppendCertsFromPEM(data) {
		return nil, errors.New("cannot load certificates from --origin-ca")
	}
	return roots, nil
}
