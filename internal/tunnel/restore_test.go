package tunnel

import (
	"bytes"
	"testing"

	"github.com/arthursyberg/OllinOne/internal/secrets"
	"github.com/arthursyberg/OllinOne/internal/store/storetest"
)

func TestValidateRestoredChecksTunnelAndClearsStaleClaims(t *testing.T) {
	ctx := t.Context()
	db := storetest.Start(t).Open(t, 4)
	box, err := secrets.NewBox(bytes.Repeat([]byte{1}, 32))
	if err != nil {
		t.Fatal(err)
	}
	otherBox, err := secrets.NewBox(bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}

	if err := ValidateRestored(ctx, db, box); err == nil {
		t.Fatal("missing tunnel row was accepted")
	}

	token := "eyJhIjoiYSIsInQiOiI2ZmY0MmFlMi03NjVkLTRhZGYtODExMi0zMWM1NWMxNTUxZWYiLCJzIjoiYzNNPSJ9"
	tok, err := ParseToken(token)
	if err != nil {
		t.Fatal(err)
	}

	// Unverified tunnel row is refused.
	if _, err := db.Exec(ctx, `INSERT INTO tunnel (domain, tunnel_id, token_sealed, verified, local_access)
		VALUES ($1, $2, $3, false, false)`, "example.com", tok.TunnelID, box.Seal(sealLabel, tok.Value)); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRestored(ctx, db, box); err == nil {
		t.Fatal("unverified tunnel row was accepted")
	}

	// Wrong secrets key cannot open the saved token.
	if _, err := db.Exec(ctx, `UPDATE tunnel SET verified = true, setup_token_hash = $1, claim_hash = $2`,
		[]byte("stale-setup"), []byte("stale-claim")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRestored(ctx, db, otherBox); err == nil {
		t.Fatal("tunnel token sealed with another key was accepted")
	}

	// Valid verified tunnel passes and clears stale setup tokens/claims.
	if err := ValidateRestored(ctx, db, box); err != nil {
		t.Fatalf("valid restored tunnel failed: %v", err)
	}
	var setupHash, claimHash []byte
	if err := db.QueryRow(ctx, `SELECT setup_token_hash, claim_hash FROM tunnel`).Scan(&setupHash, &claimHash); err != nil {
		t.Fatal(err)
	}
	if setupHash != nil || claimHash != nil {
		t.Fatalf("stale setup state remained: setup=%v claim=%v", setupHash, claimHash)
	}

	// Domainless local-only access is also valid.
	if _, err := db.Exec(ctx, `UPDATE tunnel SET domain = '', tunnel_id = '', token_sealed = $1, verified = true, local_access = true`,
		box.Seal(sealLabel, "")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateRestored(ctx, db, box); err != nil {
		t.Fatalf("valid domainless local tunnel failed: %v", err)
	}
}
