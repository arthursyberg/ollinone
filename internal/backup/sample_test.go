package backup

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestATestRestoreNeedsTwiceItsSampleFree(t *testing.T) {
	const sample = 3_000_001
	for free, want := range map[int64]bool{0: false, sample: false, 6_000_001: false, 6_000_002: true, 6_000_003: true} {
		if got := roomFor(sample, free); got != want {
			t.Errorf("a sample of %d bytes with %d free: room = %v, want %v", sample, free, got, want)
		}
	}
}

func TestTestRestoresRotateThroughApps(t *testing.T) {
	apps := []string{"calendar", "notes", "photos"}
	at := time.Date(2027, 1, 2, 3, 0, 0, 0, time.UTC)
	tested := map[string]time.Time{}
	var got []string
	for week := range 4 {
		app := nextSample(apps, tested, "")
		tested[app] = at.AddDate(0, 0, 7*week)
		got = append(got, app)
	}
	if want := []string{"calendar", "notes", "photos", "calendar"}; !slices.Equal(got, want) {
		t.Errorf("four weeks sampled %v, want %v", got, want)
	}
	// An App installed since has never been tested, so it is next.
	if got := nextSample(append(apps, "recipes"), tested, ""); got != "recipes" {
		t.Errorf("after a new App, sampled %s", got)
	}
	if got := nextSample(nil, tested, ""); got != HubState {
		t.Errorf("without Apps, sampled %s", got)
	}
}

// Another App that reads back says nothing about the one that did not.
func TestAFailedSampleIsTestedAgainFirst(t *testing.T) {
	tested := map[string]time.Time{"notes": time.Now()}
	if got := nextSample([]string{"calendar", "notes"}, tested, "notes"); got != "notes" {
		t.Errorf("after notes failed, sampled %s", got)
	}
	if got := nextSample([]string{"calendar"}, tested, "notes"); got != "calendar" {
		t.Errorf("with the failed App gone from the backup, sampled %s", got)
	}
	if got := nextSample([]string{"calendar"}, nil, HubState); got != HubState {
		t.Errorf("after the Hub's state failed, sampled %s", got)
	}
}

// restic reads what to restore as patterns; these restored exactly the files
// of those names.
func TestSampledFilesAreNamedLiterally(t *testing.T) {
	got := includeFiles([]string{`/a [x]*?/f\1`, "/b/g"})
	if want := []string{"--include", `/a \[x]\*\?/f\\1`, "--include", "/b/g"}; !slices.Equal(got, want) {
		t.Errorf("includeFiles = %q, want %q", got, want)
	}
}

func TestFileSamplesAreBounded(t *testing.T) {
	pick := func(budget int64, sizes ...int64) (files int, bytes int64) {
		s := newFileSample(budget)
		for i, size := range sizes {
			s.add(sampledFile{area: "files", path: fmt.Sprintf("/%d", i), size: size})
		}
		for _, f := range s.pick() {
			files, bytes = files+1, bytes+f.size
		}
		return files, bytes
	}
	if files, bytes := pick(100, 30, 30, 30); files != 3 || bytes != 90 {
		t.Errorf("files that all fit: picked %d of %d bytes", files, bytes)
	}
	if files, bytes := pick(100, 60, 60, 60, 1000); files != 1 || bytes != 60 {
		t.Errorf("a budget for one of them: picked %d of %d bytes", files, bytes)
	}
	// Something is always read back.
	if files, bytes := pick(100, 900, 500, 700); files != 1 || bytes != 500 {
		t.Errorf("no file fits: picked %d of %d bytes, want the smallest", files, bytes)
	}
	if files, _ := pick(100); files != 0 {
		t.Errorf("without files: picked %d", files)
	}
	many := make([]int64, 10*maxSampleFiles)
	for i := range many {
		many[i] = 1
	}
	if files, _ := pick(1<<30, many...); files != maxSampleFiles {
		t.Errorf("of %d small files picked %d, want %d", len(many), files, maxSampleFiles)
	}
}
