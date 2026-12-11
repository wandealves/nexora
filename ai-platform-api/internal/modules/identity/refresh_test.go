package identity

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRefreshTokenOnlyHashIsStored(t *testing.T) {
	raw, hash, err := newRefreshToken()
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 43 {
		t.Fatalf("token curto demais: %d", len(raw))
	}
	if string(hash) == raw || len(hash) != 32 {
		t.Fatal("hash deveria ser SHA-256 do token")
	}
	if string(hashRefreshToken(raw)) != string(hash) {
		t.Fatal("hash não é determinístico")
	}
}

func TestRefreshCookieAttributes(t *testing.T) {
	c, err := http.ParseSetCookie(RefreshCookie("abc", time.Now().Add(time.Hour), true))
	if err != nil {
		t.Fatal(err)
	}
	if c.Name != RefreshCookieName || c.Value != "abc" || !c.HttpOnly || !c.Secure ||
		c.SameSite != http.SameSiteStrictMode || c.Path != RefreshCookiePath || c.MaxAge <= 0 {
		t.Fatalf("cookie inesperado: %+v", c)
	}

	clear := RefreshCookie("", time.Time{}, false)
	if !strings.Contains(clear, "Max-Age=0") || strings.Contains(clear, "Secure") {
		t.Fatalf("cookie de logout inesperado: %s", clear)
	}
}

func TestNewSlug(t *testing.T) {
	for in, prefix := range map[string]string{
		"Ação & Cia Ltda.": "acao-cia-ltda-",
		"   ":              "org-",
		"日本":               "org-",
	} {
		got := newSlug(in)
		if !strings.HasPrefix(got, prefix) || len(got) != len(prefix)+6 {
			t.Errorf("newSlug(%q) = %q, esperado prefixo %q + 6", in, got, prefix)
		}
	}
}

func TestNormalizeEmail(t *testing.T) {
	ok := map[string]string{" Ana@Exemplo.com ": "ana@exemplo.com"}
	for in, want := range ok {
		if got, valid := normalizeEmail(in); !valid || got != want {
			t.Errorf("normalizeEmail(%q) = %q, %v", in, got, valid)
		}
	}
	for _, in := range []string{"", "sem-arroba", "Ana <ana@x.com>", "a@b.com, c@d.com"} {
		if _, valid := normalizeEmail(in); valid {
			t.Errorf("normalizeEmail(%q) aceitou", in)
		}
	}
}
