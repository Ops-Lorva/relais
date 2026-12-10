package main

import (
	"testing"

	"github.com/Ops-Lorva/relais/internal/screenhost"
	"github.com/Ops-Lorva/relais/internal/screenproto"
)

func TestSettings(t *testing.T) {
	env := map[string]string{}
	getenv := func(k string) string { return env[k] }
	s, err := settings(getenv, nil)
	if err != nil || s.socket != screenproto.DefaultSocket || s.cfg.Proxy != screenproto.DefaultProxy ||
		s.cfg.Max != screenproto.DefaultMax || s.cfg.FirstUID != screenhost.DefaultFirstUID || s.cfg.WorkDir != "/tmp/relais-screen" {
		t.Fatalf("%+v %v", s, err)
	}
	env[screenproto.EnvSocket], env[screenproto.EnvProxy], env[screenproto.EnvMax] = "/s/screen.sock", "/s/proxy.sock", "2"
	s, err = settings(getenv, []string{"-workdir", "/w", "-first-uid", "30001"})
	if err != nil || s.socket != "/s/screen.sock" || s.cfg.Proxy != "/s/proxy.sock" || s.cfg.Max != 2 || s.cfg.WorkDir != "/w" || s.cfg.FirstUID != 30001 {
		t.Fatalf("%+v %v", s, err)
	}
	env[screenproto.EnvMax] = "0"
	if _, err := settings(getenv, nil); err == nil {
		t.Fatal("RELAIS_SCREEN_MAX=0 accepted")
	}
}
