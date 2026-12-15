package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/egerkuzma/kuztds/internal/config"
)

// The rotator cookie is written by the engine but comes back from the visitor,
// so its value is attacker-controlled. Every branch of pickOut must stay inside
// the variant set no matter what the cookie says.
func TestRotatorHostileCookie(t *testing.T) {
	gg := group(config.Stream{Name: "s", Status: true,
		Out: config.Output{Redirect: "show_text", Out: "A|||B|||C", Distribution: "rotator"}})
	h := testEnv(t, gg)

	inSet := map[string]bool{"A": true, "B": true, "C": true}
	for _, val := range []string{"-1", "-5", "-999999", "999999", "0", "2", "abc", "", "1e5", "+3"} {
		req := httptest.NewRequest(http.MethodGet, "/g1", nil)
		req.RemoteAddr = "127.0.0.1:1"
		req.Header.Set("X-Forwarded-For", "8.8.8.8")
		req.AddCookie(&http.Cookie{Name: "ztrot_g1_s", Value: val})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req) // must not panic
		if got := rec.Body.String(); !inSet[got] {
			t.Errorf("cookie %q → body %q, want one of A/B/C", val, got)
		}
	}
}

// pickOut must never index outside parts, whatever the cookie or the Redis
// counter say. Checked directly so the invariant is pinned without HTTP.
func TestPickOutStaysInRange(t *testing.T) {
	raw := "A|||B|||C"
	for _, val := range []string{"-1", "-5", "-999999", "999999", "abc", "3", "2"} {
		req := httptest.NewRequest(http.MethodGet, "/g1", nil)
		req.AddCookie(&http.Cookie{Name: "ztrot_g_s", Value: val})
		got := pickOut(httptest.NewRecorder(), req, nil, req.Context(), "g", "s", raw, "rotator")
		if got != "A" && got != "B" && got != "C" {
			t.Errorf("cookie %q → %q, want one of A/B/C", val, got)
		}
	}
	// no separator → the string is returned untouched
	if got := pickOut(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil),
		nil, t.Context(), "g", "s", "single", "rotator"); got != "single" {
		t.Errorf("without ||| the out is returned as is, got %q", got)
	}
}

func visitWithJar(t *testing.T, h http.Handler, path string, jar []*http.Cookie) (string, []*http.Cookie) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set("X-Forwarded-For", "8.8.8.8")
	for _, c := range jar {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	got := rec.Result().Cookies()
	if len(got) == 0 {
		return rec.Body.String(), jar
	}
	return rec.Body.String(), got
}

// Stream names are free text in the admin panel. A name that is not a valid
// cookie token used to make http.SetCookie drop the cookie silently, and the
// rotator served the first variant forever.
func TestRotatorAdvancesForNonTokenStreamName(t *testing.T) {
	gg := group(config.Stream{Name: "Мобильные RU", Status: true,
		Out: config.Output{Redirect: "show_text", Out: "A|||B|||C", Distribution: "rotator"}})
	h := testEnv(t, gg)

	var jar []*http.Cookie
	var seq string
	for i := 0; i < 4; i++ {
		var body string
		body, jar = visitWithJar(t, h, "/g1", jar)
		seq += body
	}
	if seq != "ABCA" {
		t.Errorf("rotator sequence = %q, want ABCA", seq)
	}
}

func TestCookieNameKeepsValidNamesAndHashesOthers(t *testing.T) {
	if got := cookieName("ztrot_", "g1_s"); got != "ztrot_g1_s" {
		t.Errorf("valid name changed: %q", got)
	}
	a, b := cookieName("ztrot_", "g1_Мобильные RU"), cookieName("ztrot_", "g1_Десктоп RU")
	for _, n := range []string{a, b} {
		if err := (&http.Cookie{Name: n, Value: "1"}).Valid(); err != nil {
			t.Errorf("%q is not a valid cookie name: %v", n, err)
		}
	}
	if a == b {
		t.Error("different streams share a cookie")
	}
	if a != cookieName("ztrot_", "g1_Мобильные RU") {
		t.Error("name is not stable across requests")
	}
}

func TestCookieUniqueRemembersNonTokenGroupID(t *testing.T) {
	grp := &config.Group{ID: "промо акция", UniqSeconds: 60}
	rec := httptest.NewRecorder()
	if !cookieUnique(rec, httptest.NewRequest(http.MethodGet, "/", nil), grp) {
		t.Fatal("first visit must be unique")
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("uniqueness cookie not set, got %d cookies", len(cookies))
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(cookies[0])
	if cookieUnique(httptest.NewRecorder(), req, grp) {
		t.Error("repeat visit counted as unique")
	}
}
