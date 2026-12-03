package auth

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ops-Lorva/relais/internal/app/apptest"
)

// hubDerriere monte l'authentification avec RELAIS_TRUSTED_PROXIES = fiables.
func hubDerriere(t *testing.T, fiables ...string) http.Handler {
	t.Helper()
	d := apptest.Deps(t)
	for _, f := range fiables {
		d.Cfg.ProxiesFiables = append(d.Cfg.ProxiesFiables, netip.MustParsePrefix(f))
	}
	mux := http.NewServeMux()
	Monter(mux, d)
	creerUtilisateur(t, d, "lea@example.test", "un mot de passe long", "admin", true)
	return Middleware(d, mux)
}

// essai poste un mauvais mot de passe sur /login depuis distante, avec xff
// en X-Forwarded-For s'il n'est pas vide, et rend le statut.
func essai(h http.Handler, distante, xff string) int {
	form := url.Values{"email": {"lea@example.test"}, "mot_de_passe": {"un mot de passe faux"}}
	r := httptest.NewRequest("POST", "/login", strings.NewReader(form.Encode()))
	r.RemoteAddr = distante
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if xff != "" {
		r.Header.Set("X-Forwarded-For", xff)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func TestLimiteConnexionXFFForge(t *testing.T) {
	h := hubDerriere(t, "203.0.113.0/24")
	for i := 1; i <= 5; i++ {
		if c := essai(h, "192.0.2.10:5000", "198.51.100."+string(rune('0'+i))); c != http.StatusOK {
			t.Fatalf("essai %d : %d", i, c)
		}
	}
	if c := essai(h, "192.0.2.10:5000", "198.51.100.99"); c != http.StatusTooManyRequests {
		t.Fatalf("XFF forgé depuis une adresse non fiable accepté : %d", c)
	}
}

func TestLimiteConnexionDerriereProxy(t *testing.T) {
	h := hubDerriere(t, "203.0.113.0/24")
	for i := 1; i <= 5; i++ {
		if c := essai(h, "203.0.113.2:5000", "198.51.100.7"); c != http.StatusOK {
			t.Fatalf("essai %d : %d", i, c)
		}
	}
	if c := essai(h, "203.0.113.2:5000", "198.51.100.7"); c != http.StatusTooManyRequests {
		t.Fatalf("6e essai du premier client : %d", c)
	}
	if c := essai(h, "203.0.113.2:5000", "198.51.100.8"); c != http.StatusOK {
		t.Fatalf("second client bloqué par le premier : %d", c)
	}
}

func TestLimiteConnexionIPv6Agregee(t *testing.T) {
	h := hubDerriere(t)
	for i := 1; i <= 5; i++ {
		if c := essai(h, "[2001:db8:1:2::"+string(rune('0'+i))+"]:5000", ""); c != http.StatusOK {
			t.Fatalf("essai %d : %d", i, c)
		}
	}
	if c := essai(h, "[2001:db8:1:2:ffff::1]:5000", ""); c != http.StatusTooManyRequests {
		t.Fatalf("même /64 : %d", c)
	}
	if c := essai(h, "[2001:db8:1:3::1]:5000", ""); c != http.StatusOK {
		t.Fatalf("autre /64 : %d", c)
	}
}

func TestArgonSimultanesBornes(t *testing.T) {
	var enCours, pic atomic.Int32
	libre := make(chan struct{})
	avant := calculArgon
	calculArgon = func(mdp, sel []byte, temps, memoire uint32, par uint8, n uint32) []byte {
		v := enCours.Add(1)
		for {
			p := pic.Load()
			if v <= p || pic.CompareAndSwap(p, v) {
				break
			}
		}
		<-libre
		enCours.Add(-1)
		return make([]byte, n)
	}
	t.Cleanup(func() { calculArgon = avant })

	hash := "$argon2id$v=19$m=65536,t=2,p=1$c2VsLWRlLXRlc3Q$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	var wg sync.WaitGroup
	for range 3 * argonSimultanes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			VerifierMotDePasse(hash, "x")
		}()
	}
	limite := time.Now().Add(5 * time.Second)
	for enCours.Load() < argonSimultanes && time.Now().Before(limite) {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond)
	if p := pic.Load(); p != argonSimultanes {
		t.Errorf("%d vérifications simultanées, attendu %d", p, argonSimultanes)
	}
	close(libre)
	wg.Wait()
	if p := pic.Load(); p > argonSimultanes {
		t.Fatalf("pic de %d vérifications simultanées", p)
	}
}
