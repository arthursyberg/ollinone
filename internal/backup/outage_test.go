package backup

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/arthursyberg/OllinOne/internal/alerts"
	"github.com/arthursyberg/OllinOne/internal/internet"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

func TestABucketsAddress(t *testing.T) {
	for endpoint, want := range map[string]string{
		"https://s3.us-west-004.backblazeb2.com": "s3.us-west-004.backblazeb2.com:443",
		"http://nas":                             "nas:80",
		"http://192.168.1.5:9000":                "192.168.1.5:9000",
		"https://[fd00::5]":                      "[fd00::5]:443",
	} {
		if got := (DestinationSettings{Endpoint: endpoint}).address(); got != want {
			t.Errorf("%s: %s, want %s", endpoint, got, want)
		}
	}
}

// outage is a Backup whose internet and bucket come and go.
type outage struct {
	*Backup
	internet string
	bucketUp bool
}

func newOutage(t *testing.T) *outage {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
	o := &outage{internet: l.Addr().String()}
	o.Backup = &Backup{silentSince: map[string]time.Time{}, log: slog.New(slog.DiscardHandler),
		cfg:     Config{MaxAge: 24 * time.Hour, Internet: internet.New([]string{o.internet})},
		reaches: func(context.Context, time.Duration, ...string) bool { return o.bucketUp }}
	return o
}

// back has the internet return until the test ends.
func (o *outage) back(t *testing.T) {
	t.Helper()
	l, err := net.Listen("tcp", o.internet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
}

var aBucket = repository{name: Bucket, bucket: &DestinationSettings{Kind: KindS3, Endpoint: "https://s3.example.com"}}

func TestOnlyWhatTheOutageTookAwayIsOutOfReach(t *testing.T) {
	o := newOutage(t)
	if !o.outOfReach(t.Context(), aBucket) {
		t.Error("a silent bucket during an outage")
	}
	if o.outOfReach(t.Context(), repository{name: External}) || o.outOfReach(t.Context(), repository{name: HubDisk}) {
		t.Error("a drive at home needs no internet")
	}
	o.bucketUp = true
	if o.outOfReach(t.Context(), aBucket) {
		t.Error("a bucket at home that answers")
	}
	o.bucketUp = false
	o.back(t)
	if o.outOfReach(t.Context(), aBucket) {
		t.Error("a silent bucket with the internet there is broken, not paused")
	}
}

func TestAPausedBucketGetsTimeToComeBackButNotForever(t *testing.T) {
	o := newOutage(t)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	if o.readyAgain(t.Context(), aBucket, now) {
		t.Fatal("ready during the outage")
	}
	o.back(t)
	if o.readyAgain(t.Context(), aBucket, now) || o.readyAgain(t.Context(), aBucket, now.Add(resumeWithin-time.Second)) {
		t.Fatal("ready before the bucket answers")
	}
	if !o.readyAgain(t.Context(), aBucket, now.Add(resumeWithin)) {
		t.Fatal("a bucket that never answers again is never tried, so nobody hears of it")
	}
	o.bucketUp = true
	if !o.readyAgain(t.Context(), aBucket, now) {
		t.Fatal("not ready with the bucket answering")
	}
}

func TestABackupThatWaitsForTheInternetIsNotOverdue(t *testing.T) {
	o := newOutage(t)
	ctx := t.Context()
	o.db = storetest.Start(t).Open(t, 4)
	o.alerts = alerts.New(o.db)
	for _, q := range []string{
		`INSERT INTO backup_destinations (name, kind, settings) VALUES ('bucket', 's3', '{"kind":"s3","endpoint":"https://s3.example.com","bucket":"b","prefix":"p"}')`,
		`INSERT INTO backup_status (repository, since) VALUES ('bucket', now() - interval '3 days'), ('hub-disk', now() - interval '3 days')`,
	} {
		if _, err := o.db.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	overdue := func() map[string]bool {
		t.Helper()
		o.checkOverdue(ctx)
		list, err := o.alerts.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, a := range list {
			if a.Kind != alerts.BackupOverdue {
				t.Fatalf("unexpected Alert %+v", a)
			}
			found[a.Subject] = true
		}
		return found
	}
	if got := overdue(); got[Bucket] || !got[HubDisk] {
		t.Fatalf("overdue during the outage: %v, want the Hub's disk only", got)
	}
	if st, err := o.statusOf(ctx, Bucket); err != nil || st.PausedSince == nil {
		t.Fatalf("the bucket is not shown paused: %+v, %v", st, err)
	}
	// Back, but the backup that waited has not been taken yet.
	o.back(t)
	if got := overdue(); got[Bucket] {
		t.Fatal("overdue before the paused backup was taken")
	}
	// Taken, and it failed: now it is a problem.
	o.record(ctx, aBucket, Snapshot{}, context.DeadlineExceeded)
	if st, _ := o.statusOf(ctx, Bucket); st.PausedSince != nil {
		t.Fatal("still paused after a real failure")
	}
}
