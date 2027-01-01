package router

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"time"
)

// Caddy accepts /load before it has issued new certificates. Check the
// actual local listener before publishing a Hub or App URL. No browser
// request (especially a write) needs to be replayed.
func (r *Router) waitForLocalTLS(ctx context.Context, both bool) error {
	if r.cfg.LocalListener == "" {
		return nil
	}
	hosts := []string{r.cfg.LocalHost}
	if both {
		hosts = append(hosts, r.tunnelHub)
	}
	for _, app := range r.apps {
		if app.InternalOnly {
			continue
		}
		if r.tunnelHub == "" {
			hosts = append(hosts, app.Host)
		} else if both && app.TunnelHost != "" {
			hosts = append(hosts, app.TunnelHost)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	root, err := r.RootCertificate(ctx)
	if err != nil {
		return err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(root)) {
		return fmt.Errorf("router: invalid local CA")
	}
	if r.chain != "" && !pool.AppendCertsFromPEM([]byte(r.chain)) {
		return fmt.Errorf("router: invalid ACME chain")
	}
	for _, host := range hosts {
		dialer := tls.Dialer{NetDialer: &net.Dialer{Timeout: 2 * time.Second}, Config: &tls.Config{RootCAs: pool, ServerName: host}}
		for {
			conn, err := dialer.DialContext(ctx, "tcp", r.cfg.LocalListener)
			if err == nil {
				conn.Close()
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("router: local HTTPS for %s: %w", host, err)
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return nil
}
