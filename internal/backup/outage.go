package backup

import (
	"context"
	"net"
	"net/url"
	"time"
)

// Internet Outages (docs/adr/0028). Backups to the Hub's disk, a drive or a
// share at home go on without the internet. A bucket out of reach because
// of an outage is no failure: its backups pause, with no Alert, and one is
// taken as soon as the bucket answers again.

const (
	// dialTimeout bounds trying to reach a bucket.
	dialTimeout = 4 * time.Second
	// lookEvery is how often a running job looks whether an outage took
	// its bucket away. restic alone would retry for a quarter of an hour,
	// and every other backup would wait for it.
	lookEvery = 10 * time.Second
	// resumeWithin is how long after an outage a bucket may stay silent
	// before the backup is tried anyway, and fails with an Alert.
	resumeWithin = 5 * time.Minute
)

// address is where the bucket accepts connections, as host:port.
func (s DestinationSettings) address() string {
	u, err := url.Parse(s.Endpoint)
	if err != nil {
		return s.Endpoint
	}
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

func (b *Backup) bucketAnswers(ctx context.Context, r repository) bool {
	return b.reaches(ctx, dialTimeout, r.bucket.address())
}

// outOfReach reports whether r cannot be reached because of an Internet
// Outage. A bucket at home that still answers can.
func (b *Backup) outOfReach(ctx context.Context, r repository) bool {
	return r.bucket != nil && !b.cfg.Internet.Check(ctx) && !b.bucketAnswers(ctx, r)
}

// untilOutOfReach returns a context for a job at r that ends when an
// outage takes r away, and what releases it.
func (b *Backup) untilOutOfReach(ctx context.Context, r repository) (context.Context, context.CancelFunc) {
	job, cancel := context.WithCancel(ctx)
	if r.bucket == nil {
		return job, cancel
	}
	go func() {
		t := time.NewTicker(lookEvery)
		defer t.Stop()
		for {
			select {
			case <-job.Done():
				return
			case <-t.C:
				if b.outOfReach(job, r) && job.Err() == nil {
					cancel()
					return
				}
			}
		}
	}()
	return job, cancel
}

// pause records that the next backup to r waits for the internet.
func (b *Backup) pause(ctx context.Context, r repository) {
	b.log.Info("backups paused without internet", "repository", r.name)
	if _, err := b.db.Exec(ctx, `UPDATE backup_status SET paused_since = coalesce(paused_since, now())
		WHERE repository = $1`, r.name); err != nil {
		b.log.Error("pausing backups", "repository", r.name, "err", err)
	}
}

// paused reports whether a backup to the destination called name waits for
// the internet.
func (b *Backup) paused(ctx context.Context, name string) (bool, error) {
	var paused bool
	err := b.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM backup_status WHERE repository = $1 AND paused_since IS NOT NULL)`,
		name).Scan(&paused)
	return paused, err
}

// resume takes the backups that waited for the internet, to the
// destinations that can be reached again.
func (b *Backup) resume(ctx context.Context) {
	repos, err := b.repositories(ctx)
	if err != nil {
		b.log.Error("resuming backups", "err", err)
		return
	}
	ready := map[string]bool{}
	for _, r := range repos {
		paused, err := b.paused(ctx, r.name)
		if err != nil {
			b.log.Error("resuming backups", "repository", r.name, "err", err)
		}
		if paused && b.readyAgain(ctx, r, time.Now()) {
			ready[r.name] = true
		}
	}
	if len(ready) == 0 {
		return
	}
	if _, err := b.takeTo(ctx, Nightly, func(r repository) bool { return ready[r.name] }); err == nil {
		b.log.Info("took the backups that waited for the internet")
	}
}

// readyAgain reports whether a paused backup to r should be taken now. Only
// Run's goroutine calls it.
func (b *Backup) readyAgain(ctx context.Context, r repository, now time.Time) bool {
	if r.bucket == nil || b.bucketAnswers(ctx, r) {
		delete(b.silentSince, r.name)
		return true
	}
	if !b.cfg.Internet.Check(ctx) {
		delete(b.silentSince, r.name)
		return false
	}
	since, ok := b.silentSince[r.name]
	if !ok {
		b.silentSince[r.name] = now
		return false
	}
	if now.Sub(since) < resumeWithin {
		return false
	}
	delete(b.silentSince, r.name)
	return true
}
