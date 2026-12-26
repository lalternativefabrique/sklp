package egress

import (
	"slices"
	"testing"
)

func TestNormalizeKeepsAddressesAndDomainsAndRefusesTheRest(t *testing.T) {
	got, err := Normalize([]string{" 1.2.3.4 ", "10.0.0.0/8", "API.Mollie.com.", "*.scw.cloud", ""})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1.2.3.4/32", "10.0.0.0/8", "api.mollie.com", "*.scw.cloud"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for _, bad := range []string{"localhost", "*", "*.com.*", "http://x.eu", "::1", "a_b.eu"} {
		if _, err := Normalize([]string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestSplitSeparatesCIDRsFromDomains(t *testing.T) {
	cidrs, domains := Split([]string{"1.2.3.4/32", "api.mollie.com", "*.scw.cloud"})
	if !slices.Equal(cidrs, []string{"1.2.3.4/32"}) || !slices.Equal(domains, []string{"api.mollie.com", "*.scw.cloud"}) {
		t.Fatalf("cidrs %v, domains %v", cidrs, domains)
	}
}

func TestAWildcardCoversSubdomainsButNotItsApex(t *testing.T) {
	domains := []string{"api.mollie.com", "*.scw.cloud"}
	for name, want := range map[string]bool{
		"api.mollie.com.":            true,
		"API.MOLLIE.COM":             true,
		"www.mollie.com":             false,
		"s3.fr-par.scw.cloud.":       true,
		"scw.cloud":                  false,
		"scw.cloud.attacker.example": false,
		"evilscw.cloud":              false,
	} {
		if got := Allows(domains, name); got != want {
			t.Errorf("Allows(%q) = %v, want %v", name, got, want)
		}
	}
}
