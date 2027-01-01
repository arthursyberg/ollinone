package tunnel

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arthursyberg/OllinOne/internal/alerts"
)

// outage is how long the Tunnel has been down, as the Hub saw it. Tunnel
// Repair opens once it has lasted threshold, and closes as soon as the
// Tunnel connects again. A Hub that starts with its Tunnel down counts
// the outage from its first look.
type outage struct {
	threshold time.Duration
	// downSince is when the Hub first saw the Tunnel down in this outage;
	// zero while it is connected or before the Hub has looked.
	downSince time.Time
	// offlineAt is when the Hub last saw the internet gone too.
	offlineAt time.Time
}

// observe records whether the Tunnel is connected at now.
func (o *outage) observe(connected bool, now time.Time) {
	switch {
	case connected:
		o.downSince = time.Time{}
	case o.downSince.IsZero():
		o.downSince = now
	}
}

// repairOpen reports whether, at now, the Tunnel has been down for the
// threshold.
func (o *outage) repairOpen(now time.Time) bool {
	return !o.downSince.IsZero() && now.Sub(o.downSince) >= o.threshold
}

// alertDue reports whether, at now, the Tunnel being down is a problem of
// its own. During an Internet Outage it is not, nor just after one, while
// cloudflared waits before it tries again.
func (o *outage) alertDue(online bool, now time.Time) bool {
	if !online {
		o.offlineAt = now
		return false
	}
	return o.repairOpen(now) && now.Sub(o.offlineAt) >= o.threshold
}

// Tunnel Repair.
//
// The Hub watches whether cloudflared is connected. Once the Tunnel has
// been down for Config.RepairAfter, nobody can reach the Hub from away: it
// raises a TunnelDown Alert, and offers Tunnel Repair over local HTTPS on
// the home network until the Tunnel connects again. A repair is a change of
// the Tunnel as settings make (see change.go), begun with a new token from
// there. RepairLocal is the other way back in: it turns on Local access and
// leaves the Tunnel alone.

// RepairOpen reports whether Tunnel Repair is offered: the Tunnel is set
// up and has been down for Config.RepairAfter. It asks cloudflared, so
// Tunnel Repair closes the moment the Tunnel is back. While a change is
// checked or waits for its link, its new tunnel is the one connected, which
// says nothing of the saved one: the outage goes on until the change is
// over.
func (s *Service) RepairOpen(ctx context.Context) (bool, error) {
	v, ok, err := s.load(ctx)
	if err != nil || !ok || v.token == "" || !v.verified {
		return false, err
	}
	// Look only while nobody changes the Tunnel: holding mu, a token being
	// checked is never mistaken for the saved one.
	if s.mu.TryLock() {
		c, err := s.CurrentChange()
		if err != nil || !c.underWay() {
			s.observe(s.cfg.Connector.Ready(ctx))
		}
		s.mu.Unlock()
	}
	s.outageMu.Lock()
	defer s.outageMu.Unlock()
	return s.outage.repairOpen(time.Now()), nil
}

func (s *Service) observe(connected bool) {
	s.outageMu.Lock()
	defer s.outageMu.Unlock()
	s.outage.observe(connected, time.Now())
}

// Watch checks the Tunnel every interval until ctx ends: it raises a
// TunnelDown Alert while Tunnel Repair is open, clearing it once the
// Tunnel is back. An Internet Outage raises none.
func (s *Service) Watch(ctx context.Context, interval time.Duration, al *alerts.Alerts) {
	alerts.Every(ctx, interval, func() {
		if err := s.watch(ctx, al); err != nil && ctx.Err() == nil {
			s.cfg.Log.Warn("checking the Tunnel", "err", err)
		}
	})
}

// tunnelSubject is the TunnelDown Alert's subject: there is one Tunnel.
const tunnelSubject = "tunnel"

func (s *Service) watch(ctx context.Context, al *alerts.Alerts) error {
	open, err := s.RepairOpen(ctx)
	if err != nil {
		return err
	}
	online := s.cfg.Internet.Online(ctx)
	if open && online {
		// The last look may be older than what took the Tunnel down.
		online = s.cfg.Internet.Check(ctx)
	}
	s.outageMu.Lock()
	due := s.outage.alertDue(online, time.Now())
	s.outageMu.Unlock()
	if !open {
		return al.Clear(ctx, alerts.TunnelDown, tunnelSubject)
	}
	if !due {
		return nil // an Alert from before the outage stays as it is
	}
	return al.Raise(ctx, alerts.TunnelDown, tunnelSubject, fmt.Sprintf(
		"The Tunnel has been disconnected from Cloudflare for over %s, so nobody can reach the Hub from away. "+
			"If its token was revoked or the tunnel deleted, open the Core's own address "+
			"from your home network for Tunnel Repair, with the recovery code from your Recovery Kit. "+
			"It can also turn on Home Network access.", s.cfg.RepairAfter))
}

// Repair is Tunnel Repair's change to a new token, and a new domain if
// typedDomain is not empty. Unlike StartChange it waits until the new
// tunnel has connected, and the change is verifying, or has not: then it
// returns a *CheckError (or the token's or domain's error), and the Hub is
// as it was. It takes the place of a change that has not been verified, so
// an Admin whose link or routes were wrong can start over. The caller
// checks the recovery code, and that Tunnel Repair is open.
func (s *Service) Repair(ctx context.Context, pastedToken, typedDomain string) (Change, string, error) {
	// What is mistyped takes nothing's place.
	if _, err := changed(saved{}, pastedToken, typedDomain, true); err != nil {
		return Change{}, "", err
	}
	s.cmu.Lock()
	waiting := s.change
	s.cmu.Unlock()
	if waiting != nil {
		s.endChange(waiting, ChangeCancelled, ErrChangeCalledOff, 0)
		if s.snapshot(waiting).State == ChangeUndoing {
			<-waiting.ended
		}
	}
	c, link, err := s.startChange(context.WithoutCancel(ctx), pastedToken, typedDomain, true)
	if err != nil {
		return Change{}, "", err
	}
	select {
	case <-c.connected:
		return s.snapshot(c), link, nil
	case <-c.ended:
		s.cmu.Lock()
		defer s.cmu.Unlock()
		return Change{}, "", c.cause
	}
}

// ErrLocalNotServed means Local access was asked for but did not work, so it
// is as it was before.
var ErrLocalNotServed = errors.New("Home Network access could not be started, so nothing was changed; try again in a moment")

// serveLocalWithin bounds how long Local access may take to start.
const serveLocalWithin = 45 * time.Second

// RepairLocal turns on Local access for a Hub whose remote routes are down,
// at the domain the Hub has, so its issuer, sessions and App addresses stay
// the same. It is saved only if browsers at home can then connect; otherwise
// everything is as it was and the error is ErrLocalNotServed. A Hub that has
// Local access already starts it afresh. It leaves the Tunnel, and a change
// of it waiting for its link, alone. The caller checks the recovery code,
// and that Ingress Repair is open.
func (s *Service) RepairLocal(ctx context.Context) (Status, error) {
	ctx = context.WithoutCancel(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	if !ok || !v.verified || v.domain == "" {
		return Status{}, ErrNotSetUp
	}
	was := v.local
	if err := s.switchLocal(ctx, true); err != nil {
		s.cfg.Log.Error("turning on Local access", "err", err)
		if !was {
			if err := s.switchLocal(ctx, false); err != nil {
				s.cfg.Log.Error("turning Local access off again", "err", err)
			}
		}
		return Status{}, ErrLocalNotServed
	}
	v.local = true
	return v.status(s.cfg.Connector.Ready(ctx)), nil
}

// switchLocal saves whether Local access is on and has it served so.
func (s *Service) switchLocal(ctx context.Context, on bool) error {
	if _, err := s.cfg.DB.Exec(ctx, `UPDATE tunnel SET local_access = $1, updated_at = now()`, on); err != nil {
		return fmt.Errorf("tunnel: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, serveLocalWithin)
	defer cancel()
	return s.cfg.ServeLocal(ctx)
}
