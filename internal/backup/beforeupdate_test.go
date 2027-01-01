package backup

import "testing"

func TestAddedBytesReadsResticsSummary(t *testing.T) {
	// As restic 0.20.0 prints it for backup --dry-run --json.
	out := []byte(`{"message_type":"status","percent_done":1}
{"message_type":"summary","dry_run":true,"files_new":1,"data_added":3001234,"data_added_packed":3000456,"total_bytes_processed":3000000}
`)
	if n, err := addedBytes(out); err != nil || n != 3001234 {
		t.Fatalf("addedBytes = %d, %v", n, err)
	}
	if n, err := addedBytes([]byte(`{"message_type":"summary"}`)); err == nil {
		t.Fatalf("without the size, addedBytes = %d and no error", n)
	}
}
