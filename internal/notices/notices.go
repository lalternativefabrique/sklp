package notices

import (
	"fmt"
	"io"
	"strings"

	"github.com/lalternativefabrique/sklp/space/embed/meta"
)

const preamble = `THIRD-PARTY NOTICES

The sklp, sklet and sklp-relay-bridge binaries contain the software listed
below. Each component stays under its own license, which prevails over the
license of sklp for that component.

SOURCE CODE

sklp and sklet embed runc and slirp4netns as separate, unmodified programs.
slirp4netns is licensed under the GNU GPL, version 2 or later. Both are linked
statically with libraries under the GNU LGPL. The source code of all of them is
in sklp-third-party-sources.tar, published in the same place as the binaries:

    https://skalpai-dist.s3.fr-par.scw.cloud/cli/<version>/sklp-third-party-sources.tar

and among the files of each release on
https://github.com/lalternativefabrique/sklp/releases.

Nothing in the license of sklp restricts modifying these components for your
own use, or reverse engineering to debug such modifications.

The skt binary published next to sklp is a separate program with its own
license: https://github.com/lalternativefabrique/skt.
`

const rule = "================================================================================\n"

type text struct {
	components []string
	body       string
}

type collector struct {
	texts  []*text
	byBody map[string]*text
}

func (c *collector) add(component, body string) {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	t := c.byBody[body]
	if t == nil {
		t = &text{body: body}
		c.byBody[body] = t
		c.texts = append(c.texts, t)
	}
	if n := len(t.components); n == 0 || t.components[n-1] != component {
		t.components = append(t.components, component)
	}
}

// Write assembles the notices. archives is the directory holding the source
// archives of the embedded helpers, goLicense the license of the Go
// distribution.
func Write(w io.Writer, archives, goLicense string, modules []Module) error {
	c := &collector{byBody: map[string]*text{}}
	var b strings.Builder
	b.WriteString(preamble)

	b.WriteString("\nEMBEDDED PROGRAMS\n\n")
	for _, s := range meta.Sources {
		if len(s.Licenses) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  %s (in %s): %s\n", s.Title, s.For, s.License)
		texts, err := archiveTexts(archives, s)
		if err != nil {
			return fmt.Errorf("%s: %w", s.Name, err)
		}
		for _, t := range texts {
			c.add(s.Title, t)
		}
	}

	const goDistribution = "The Go standard library and runtime"
	fmt.Fprintf(&b, "\nLINKED GO MODULES\n\n  %s\n", goDistribution)
	c.add(goDistribution, goLicense)
	for _, m := range modules {
		fmt.Fprintf(&b, "  %s\n", m)
		texts, err := m.texts()
		if err != nil {
			return err
		}
		for _, t := range texts {
			c.add(m.String(), t)
		}
	}

	b.WriteString("\nLICENSE TEXTS\n")
	for _, t := range c.texts {
		fmt.Fprintf(&b, "\n%s%s\n%s\n%s\n", rule, strings.Join(t.components, "\n"), rule, t.body)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
