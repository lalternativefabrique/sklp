//go:build linux

package spacenet

import (
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/miekg/dns"
)

func fakeUpstream(t *testing.T, ip string, ttl uint32) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := dns.NewServeMux()
	mux.HandleFunc(".", func(w dns.ResponseWriter, req *dns.Msg) {
		m := new(dns.Msg)
		m.SetReply(req)
		m.Answer = append(m.Answer, &dns.A{
			Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: ttl},
			A:   net.ParseIP(ip).To4(),
		})
		_ = w.WriteMsg(m)
	})
	srv := &dns.Server{PacketConn: pc, Handler: mux}
	go func() { _ = srv.ActivateAndServe() }()
	t.Cleanup(func() { _ = srv.Shutdown() })
	return pc.LocalAddr().String()
}

type opener struct {
	mu     sync.Mutex
	opened []string
	ttl    time.Duration
	err    error
}

func (o *opener) open(ips []string, openFor time.Duration) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.opened, o.ttl = append(o.opened, ips...), openFor
	return o.err
}

func (o *opener) seen() ([]string, time.Duration) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.opened), o.ttl
}

func filteredResolver(t *testing.T, o *opener, domains ...string) string {
	t.Helper()
	server, _ := resolverWithPolicy(t, o, domains...)
	return server
}

func resolverWithPolicy(t *testing.T, o *opener, domains ...string) (string, *egressPolicy) {
	t.Helper()
	names := newNameTable()
	names.register("db", net.ParseIP("10.88.0.3"))
	policy := newEgressPolicy(o.open)
	policy.setDomains(domains)
	d, err := newSpaceDNS(names, net.ParseIP("127.0.0.1"), "0", []string{fakeUpstream(t, "203.0.113.7", 30)}, "", policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.close)
	return d.udp.PacketConn.LocalAddr().String(), policy
}

func ask(t *testing.T, server, name string) *dns.Msg {
	t.Helper()
	m := new(dns.Msg)
	m.SetQuestion(dns.Fqdn(name), dns.TypeA)
	resp, _, err := (&dns.Client{Timeout: 2 * time.Second}).Exchange(m, server)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestAnAllowedNameIsOpenedBeforeItsAnswerLeaves(t *testing.T) {
	o := &opener{}
	server := filteredResolver(t, o, "*.scw.cloud")
	resp := ask(t, server, "s3.fr-par.scw.cloud")
	if resp.Rcode != dns.RcodeSuccess || len(resp.Answer) != 1 {
		t.Fatalf("allowed name answered %s %v", dns.RcodeToString[resp.Rcode], resp.Answer)
	}
	if opened, ttl := o.seen(); !slices.Equal(opened, []string{"203.0.113.7"}) || ttl != minOpenFor {
		t.Fatalf("opened %v for %s, want the answer for at least %s", opened, ttl, minOpenFor)
	}
}

func TestANameOutsideTheAllowlistIsRefusedAndOpensNothing(t *testing.T) {
	o := &opener{}
	server := filteredResolver(t, o, "api.mollie.com")
	resp := ask(t, server, "exfil.attacker.example")
	if opened, _ := o.seen(); resp.Rcode != dns.RcodeRefused || len(opened) != 0 {
		t.Fatalf("got %s and opened %v", dns.RcodeToString[resp.Rcode], opened)
	}
}

func TestServiceNamesStillResolveUnderAnAllowlist(t *testing.T) {
	o := &opener{}
	server := filteredResolver(t, o, "api.mollie.com")
	resp := ask(t, server, "db")
	if opened, _ := o.seen(); len(resp.Answer) != 1 || resp.Answer[0].(*dns.A).A.String() != "10.88.0.3" || len(opened) != 0 {
		t.Fatalf("service name answered %v, opened %v", resp.Answer, opened)
	}
}

func TestAnAnswerThatCannotBeOpenedIsNotHandedOut(t *testing.T) {
	o := &opener{err: errors.New("busy")}
	server := filteredResolver(t, o, "api.mollie.com")
	resp := ask(t, server, "api.mollie.com")
	if resp.Rcode != dns.RcodeServerFailure || len(resp.Answer) != 0 {
		t.Fatalf("got %s %v, want SERVFAIL with no address", dns.RcodeToString[resp.Rcode], resp.Answer)
	}
}

func TestWithoutDomainsEveryNameIsForwarded(t *testing.T) {
	o := &opener{}
	server := filteredResolver(t, o)
	if resp := ask(t, server, "registry.npmjs.org"); resp.Rcode != dns.RcodeSuccess {
		t.Fatalf("got %s", dns.RcodeToString[resp.Rcode])
	}
	if opened, _ := o.seen(); len(opened) != 0 {
		t.Fatalf("opened %v", opened)
	}
}

func TestTheLastResortResolversAreEuropeanFirstUnlessTheNodeSetsItsOwn(t *testing.T) {
	t.Setenv(envDNSFallback, "")
	got := dnsFallback()
	if !slices.Equal(got, defaultDNSFallback) || got[0] != "86.54.11.100:53" || got[len(got)-1] != "1.1.1.1:53" {
		t.Fatalf("default fallback %v", got)
	}
	t.Setenv(envDNSFallback, " 10.0.0.53 , not-an-ip, ::1")
	if got := dnsFallback(); !slices.Equal(got, []string{"10.0.0.53:53"}) {
		t.Fatalf("node fallback %v", got)
	}
	t.Setenv(envDNSFallback, "garbage")
	if got := dnsFallback(); !slices.Equal(got, defaultDNSFallback) {
		t.Fatalf("an unreadable setting left %v", got)
	}
}

func TestTheResolverCountsEveryExternalNameASpaceLooksUp(t *testing.T) {
	for _, domains := range [][]string{nil, {"api.mollie.com"}} {
		server, policy := resolverWithPolicy(t, &opener{}, domains...)
		ask(t, server, "API.Mollie.com")
		ask(t, server, "api.mollie.com")
		ask(t, server, "exfil.attacker.example")
		ask(t, server, "db")
		got := policy.askedNames()
		if got["api.mollie.com"] != 2 || got["exfil.attacker.example"] != 1 || len(got) != 2 {
			t.Fatalf("domains %v: counted %v", domains, got)
		}
	}
}

func TestTheNameCountIsBounded(t *testing.T) {
	p := newEgressPolicy(nil)
	for i := range maxNames + 10 {
		p.asked(fmt.Sprintf("n%d.example.", i))
	}
	p.asked("n0.example.")
	if got := p.askedNames(); len(got) != maxNames || got["n0.example"] != 2 {
		t.Fatalf("%d names, n0 counted %d", len(got), got["n0.example"])
	}
}
