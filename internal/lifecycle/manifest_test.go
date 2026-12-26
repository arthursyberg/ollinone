package lifecycle

import "testing"

// Hubs keep the manifests of Apps installed when a package could still
// declare a Sister App. The checker refuses that field now, but those Apps
// must keep running, updating and rolling back.
func TestAKeptManifestWithASisterAppCanStillBeRead(t *testing.T) {
	m, err := ParseManifest(`id: org.example.notes
version: 1.2.0
notices:
  endpoint: /ollinone/notices
sisterApp:
  id: org.example.notes.mobile
  stores:
    playStore: https://play.google.com/store/apps/details?id=org.example.notes.mobile
`)
	if err != nil {
		t.Fatal(err)
	}
	if m.ID != "org.example.notes" || m.Version != "1.2.0" || m.Notices.Endpoint != "/ollinone/notices" {
		t.Fatalf("read %+v", m)
	}
}
