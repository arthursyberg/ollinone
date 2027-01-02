//go:build integration

package harness

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/test/acmefixture"
	"github.com/arthursyberg/OllinOne/test/pushfixture"
	"github.com/chromedp/cdproto/serviceworker"
	"github.com/chromedp/chromedp"
)

// StartPushServices stands in for the browser makers' push services. Pass
// it to a Hub with WithPushServices.
func StartPushServices(t testing.TB) *pushfixture.Service {
	t.Helper()
	out, err := exec.Command("docker", "network", "inspect", "bridge", "--format", "{{(index .IPAM.Config 0).Gateway}}").Output()
	gateway := strings.TrimSpace(string(out))
	if err != nil || gateway == "" {
		t.Fatalf("finding the host's address for containers: %v %q", err, out)
	}
	root, key := acmefixture.Root()
	return pushfixture.Start(t, net.JoinHostPort(gateway, "0"), root, key)
}

// WithPushServices has the Hub reach every push service at s.
func WithPushServices(s *pushfixture.Service) Option { return WithEnv("HUBTEST_PUSH", s.Addr) }

// DeliverPush hands data to the Hub's service worker as a push that arrived
// and was decrypted. The worker must be registered.
func (b *Browser) DeliverPush(data string) {
	b.t.Helper()
	b.Run(chromedp.ActionFunc(func(ctx context.Context) error {
		active := make(chan serviceworker.RegistrationID, 1)
		chromedp.ListenTarget(ctx, func(ev any) {
			e, ok := ev.(*serviceworker.EventWorkerVersionUpdated)
			if !ok {
				return
			}
			for _, v := range e.Versions {
				if v.Status == serviceworker.VersionStatusActivated {
					select {
					case active <- v.RegistrationID:
					default:
					}
				}
			}
		})
		if err := serviceworker.Enable().Do(ctx); err != nil {
			return err
		}
		select {
		case id := <-active:
			return serviceworker.DeliverPushMessage(b.hub.URL, id, data).Do(ctx)
		case <-ctx.Done():
			return ctx.Err()
		}
	}))
}
