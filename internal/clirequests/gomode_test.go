package clirequests

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestGoMode(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if on, until, err := GoActive(ctx, f.d, f.key); err != nil || on || until != 0 {
		t.Fatalf("new key: %v %d %v", on, until, err)
	}
	// Default duration: 8 h.
	before := time.Now().Unix()
	until, err := EnableGo(ctx, f.d, f.key, f.user, f.user, 0)
	if err != nil || until < before+8*3600 || until > time.Now().Unix()+8*3600 {
		t.Fatalf("enable: %d %v", until, err)
	}
	if on, u, err := GoActive(ctx, f.d, f.key); err != nil || !on || u != until {
		t.Fatalf("active: %v %d %v", on, u, err)
	}
	var by int64
	f.d.DB.QueryRow(`SELECT go_enabled_by FROM cles_api WHERE id = ?`, f.key).Scan(&by)
	if by != f.user {
		t.Fatalf("enabled by %d", by)
	}
	// Given duration, bounded.
	if until, err = EnableGo(ctx, f.d, f.key, f.user, f.user, time.Hour); err != nil || until > time.Now().Unix()+3600 {
		t.Fatalf("1 h: %d %v", until, err)
	}
	if _, err := EnableGo(ctx, f.d, f.key, f.user, f.user, MaxGoDuration+time.Second); !errors.Is(err, ErrDuration) {
		t.Fatalf("too long: %v", err)
	}
	if _, err := EnableGo(ctx, f.d, f.key, f.user, f.user, -time.Minute); !errors.Is(err, ErrDuration) {
		t.Fatalf("negative: %v", err)
	}
	// Someone else's key: not found.
	if _, err := EnableGo(ctx, f.d, f.key, f.other, f.other, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other's key: %v", err)
	}
	if err := DisableGo(ctx, f.d, f.key, f.other); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other disables: %v", err)
	}
	if err := DisableGo(ctx, f.d, f.key, f.user); err != nil {
		t.Fatal(err)
	}
	if on, _, _ := GoActive(ctx, f.d, f.key); on {
		t.Fatal("still on after disabling")
	}
	// Expired.
	EnableGo(ctx, f.d, f.key, f.user, f.user, 0)
	f.d.DB.Exec(`UPDATE cles_api SET go_until = ? WHERE id = ?`, time.Now().Unix()-1, f.key)
	if on, _, _ := GoActive(ctx, f.d, f.key); on {
		t.Fatal("on after expiry")
	}
	// Revoked: never on, cannot be enabled.
	EnableGo(ctx, f.d, f.key, f.user, f.user, 0)
	f.d.DB.Exec(`UPDATE cles_api SET revoque_le = ? WHERE id = ?`, time.Now().Unix(), f.key)
	if on, _, _ := GoActive(ctx, f.d, f.key); on {
		t.Fatal("on for a revoked key")
	}
	if _, err := EnableGo(ctx, f.d, f.key, f.user, f.user, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoked key enabled: %v", err)
	}
	if on, _, err := GoActive(ctx, f.d, 999); on || err != nil {
		t.Fatalf("unknown key: %v %v", on, err)
	}
}
