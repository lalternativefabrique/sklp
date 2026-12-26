package imagebuild

import "testing"

func TestParseCopy_ChmodAndLink(t *testing.T) {
	c, err := ParseCopy("--link --chown=app:app --chmod=0750 a b /dst/")
	if err != nil {
		t.Fatal(err)
	}
	if c.Chown != "app:app" || c.Chmod != "0750" || len(c.Srcs) != 2 || c.Dst != "/dst/" {
		t.Fatalf("parsed %+v", c)
	}
}

func TestParseCopy_RefusesWhatItCannotHonour(t *testing.T) {
	for _, args := range []string{"--chmod=u+x a b", "--parents a b", "--exclude=*.md a b"} {
		if _, err := ParseCopy(args); err == nil {
			t.Errorf("COPY %s must fail instead of silently copying with wrong metadata", args)
		}
	}
}
