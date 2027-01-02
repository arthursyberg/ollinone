package alerts

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPercentFullCountsOnlyUsableSpace(t *testing.T) {
	// 100 used, 300 free to the Hub, 100 reserved for the system.
	u := DiskUsage{Total: 500, Used: 100, Free: 300}
	if got := u.PercentFull(); got != 25 {
		t.Fatalf("PercentFull = %v, want 25", got)
	}
	if got := (DiskUsage{}).PercentFull(); got != 0 {
		t.Fatalf("an empty disk is %v%% full", got)
	}
}

func TestMeasureReadsARealDisk(t *testing.T) {
	u, err := MeasureDisk(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if u.Total == 0 || u.Used+u.Free > u.Total {
		t.Fatalf("usage = %+v", u)
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[uint64]string{0: "0 B", 999: "999 B", 1500: "1.5 kB", 2_500_000_000: "2.5 GB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestDiskSeverityBoundaries(t *testing.T) {
	for _, tc := range []struct {
		used      uint64
		threshold float64
		want      Severity
	}{
		{800, 80, ""}, {801, 80, Warning}, {950, 80, Warning}, {951, 80, Critical}, {810, 99, Warning}, {951, 99, Critical},
	} {
		u := DiskUsage{Used: tc.used, Free: 1000 - tc.used}
		if got := u.Severity(tc.threshold); got != tc.want {
			t.Errorf("%v%% usage, threshold %v: got %q, want %q", u.PercentFull(), tc.threshold, got, tc.want)
		}
	}
}

func TestHostDriveHealth(t *testing.T) {
	root := t.TempDir()
	for _, tc := range []struct {
		device, state string
		fails         bool
	}{
		{"sda", "running", false}, {"sda", "offline", true}, {"sda", "running", false},
		{"nvme0n1", "dead", true}, {"nvme0n1", "live", false},
	} {
		dir := filepath.Join(root, tc.device, "device")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "state"), []byte(tc.state+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
		bad, err := FailingDrives(os.DirFS(root))
		if err != nil || slices.Contains(bad, tc.device) != tc.fails {
			t.Fatalf("drive %s %s: %v, %v", tc.device, tc.state, bad, err)
		}
	}
}
