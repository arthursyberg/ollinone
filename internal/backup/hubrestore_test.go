package backup

import (
	"errors"
	"strings"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/tunnel"
)

func TestCanonicalKeyWritesATypedKeyAsTheHubSavedIt(t *testing.T) {
	key, err := newKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, typed := range []string{
		key,
		strings.ToLower(key),
		strings.ReplaceAll(key, "-", " "),
		"  " + strings.ReplaceAll(key, "-", "") + "\n",
		strings.NewReplacer("0", "O", "1", "l").Replace(key),
	} {
		got, err := canonicalKey(typed)
		if err != nil || got != key {
			t.Errorf("canonicalKey(%q) = %q, %v; want %q", typed, got, err, key)
		}
	}
	for _, typed := range []string{"", key[:len(key)-1], key + "A", strings.Replace(key, key[:1], "U", 1)} {
		if _, err := canonicalKey(typed); !errors.Is(err, ErrWrongKey) {
			t.Errorf("canonicalKey(%q) = %v, want ErrWrongKey", typed, err)
		}
	}
}

func TestDestinationNameFollowsItsKind(t *testing.T) {
	for kind, want := range map[string]string{KindS3: Bucket, KindFolder: External, KindDrive: External, KindSMB: External, KindNFS: External} {
		if got := destinationName(kind); got != want {
			t.Errorf("destinationName(%q) = %q, want %q", kind, got, want)
		}
	}
}

func TestHubRestoreKeepsSavedIngressUnlessExplicitlyReplaced(t *testing.T) {
	hr := &HubRestore{plan: hubRestorePlan{}}
	if _, ok := hr.ReplaceIngress(); ok {
		t.Fatal("HubRestore replaced saved Ingress by default")
	}
	want := tunnel.Settings{Local: true, Domain: "new.example.com", Token: "tok"}
	hrExplicit := &HubRestore{plan: hubRestorePlan{ReplaceIngress: &want}}
	got, ok := hrExplicit.ReplaceIngress()
	if !ok || got != want {
		t.Fatalf("ReplaceIngress() = %+v, %v; want %+v, true", got, ok, want)
	}
}
