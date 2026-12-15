package ipindex

import (
	"fmt"
	"math/rand"
	"net/netip"
	"strings"
	"testing"
)

func mustAddr(s string) netip.Addr {
	a, err := netip.ParseAddr(s)
	if err != nil {
		panic(err)
	}
	return a
}

func TestLookup(t *testing.T) {
	const data = `
# google
66.249.64.0/19
8.8.8.8
# yandex
77.88.0.0-77.88.255.255
2a02:6b8::/32
`
	idx, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	cases := []struct {
		ip        string
		wantOK    bool
		wantLabel string
	}{
		{"66.249.70.1", true, "google"}, // inside the CIDR
		{"8.8.8.8", true, "google"},     // single IP
		{"8.8.8.9", false, ""},          // nearby, but not in the list
		{"77.88.55.88", true, "yandex"}, // inside the range
		{"77.89.0.0", false, ""},        // beyond the range boundary
		{"2a02:6b8::1", true, "yandex"}, // IPv6 CIDR
		{"2a03::1", false, ""},          // a different IPv6
		{"1.1.1.1", false, ""},          // not in the list at all
	}
	for _, c := range cases {
		label, ok := idx.Lookup(mustAddr(c.ip))
		if ok != c.wantOK || label != c.wantLabel {
			t.Errorf("Lookup(%s) = (%q,%v); want (%q,%v)", c.ip, label, ok, c.wantLabel, c.wantOK)
		}
	}
}

func TestMergeAdjacent(t *testing.T) {
	// Two adjacent /25s should merge into a single range.
	const data = "10.0.0.0/25\n10.0.0.128/25\n"
	idx, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got := idx.Len(); got != 1 {
		t.Fatalf("expected 1 merged range, got %d", got)
	}
	if _, ok := idx.Lookup(mustAddr("10.0.0.200")); !ok {
		t.Error("10.0.0.200 should fall within the merged range")
	}
}

// benchData generates n non-overlapping /24s, simulating a large list (ip_others.dat).
func benchData(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		// 1.x.y.0/24, iterating over the second and third octets
		fmt.Fprintf(&b, "%d.%d.%d.0/24\n", 1+(i>>16)%200, (i>>8)%256, i%256)
	}
	return b.String()
}

// BenchmarkLookup measures the hot path: a single lookup against a large index.
// The goal is a few microseconds versus an O(n) linear search.
func BenchmarkLookup(b *testing.B) {
	idx, err := Parse(strings.NewReader(benchData(184000)))
	if err != nil {
		b.Fatal(err)
	}
	rng := rand.New(rand.NewSource(1))
	ips := make([]netip.Addr, 1000)
	for i := range ips {
		ips[i] = netip.AddrFrom4([4]byte{
			byte(1 + rng.Intn(200)), byte(rng.Intn(256)), byte(rng.Intn(256)), byte(rng.Intn(256)),
		})
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		idx.Lookup(ips[i%len(ips)])
	}
}

func TestLabelsSurviveNormalize(t *testing.T) {
	const data = `
# beeline
1.0.0.0/24
# mts
1.0.1.0/24
# megafon
10.0.0.0/16
# tele2
10.0.5.0/24
# beeline
2001:db8::/32
# mts
2001:db9::/32
`
	idx, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ ip, want string }{
		{"1.0.0.255", "beeline"},
		{"1.0.1.0", "mts"},
		{"10.0.4.255", "megafon"},
		{"10.0.5.0", "tele2"},
		{"10.0.5.255", "tele2"},
		{"10.0.6.0", "megafon"},
		{"10.0.255.255", "megafon"},
		{"2001:db8::1", "beeline"},
		{"2001:db9::1", "mts"},
	}
	for _, c := range cases {
		if got, ok := idx.Lookup(mustAddr(c.ip)); !ok || got != c.want {
			t.Errorf("Lookup(%s) = (%q,%v); want %q", c.ip, got, ok, c.want)
		}
	}
	if _, ok := idx.Lookup(mustAddr("10.1.0.0")); ok {
		t.Error("10.1.0.0 is outside every range")
	}
}

func TestPartialOverlapLaterStartWins(t *testing.T) {
	const data = "# a\n1.0.0.0-1.0.0.100\n# b\n1.0.0.50-1.0.0.200\n"
	idx, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	for ip, want := range map[string]string{"1.0.0.49": "a", "1.0.0.50": "b", "1.0.0.100": "b", "1.0.0.200": "b"} {
		if got, _ := idx.Lookup(mustAddr(ip)); got != want {
			t.Errorf("Lookup(%s) = %q; want %q", ip, got, want)
		}
	}
}

func TestTopOfAddressSpace(t *testing.T) {
	const data = "# a\n255.255.255.0/24\n# b\n255.255.255.255\n"
	idx, err := Parse(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := idx.Lookup(mustAddr("255.255.255.254")); got != "a" {
		t.Errorf("got %q; want a", got)
	}
	if got, _ := idx.Lookup(mustAddr("255.255.255.255")); got != "b" {
		t.Errorf("got %q; want b", got)
	}
}

func TestNormalizeMatchesBruteForce(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	addr := func(n int) netip.Addr { return netip.AddrFrom4([4]byte{10, 0, 0, byte(n)}) }
	for iter := 0; iter < 20000; iter++ {
		var b strings.Builder
		type span struct {
			lo, hi int
			label  string
		}
		var spans []span
		for k := r.Intn(6) + 1; k > 0; k-- {
			lo, hi := r.Intn(256), r.Intn(256)
			if lo > hi {
				lo, hi = hi, lo
			}
			label := string(rune('a' + r.Intn(3)))
			spans = append(spans, span{lo, hi, label})
			fmt.Fprintf(&b, "# %s\n%s-%s\n", label, addr(lo), addr(hi))
		}
		idx, err := Parse(strings.NewReader(b.String()))
		if err != nil {
			t.Fatal(err)
		}
		for n := 0; n < 256; n++ {
			want, wantOK, bestLo, bestHi := "", false, -1, 0
			for _, s := range spans {
				if n < s.lo || n > s.hi {
					continue
				}
				if s.lo > bestLo || (s.lo == bestLo && s.hi <= bestHi) {
					want, wantOK, bestLo, bestHi = s.label, true, s.lo, s.hi
				}
			}
			got, ok := idx.Lookup(addr(n))
			if ok != wantOK || (ok && got != want) {
				t.Fatalf("iter %d, input:\n%s\nLookup(%s) = (%q,%v); want (%q,%v)", iter, b.String(), addr(n), got, ok, want, wantOK)
			}
		}
	}
}
