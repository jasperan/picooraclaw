package web

import (
	"regexp"
	"testing"
)

func uiSource(t *testing.T) []byte {
	t.Helper()
	html, err := uiFS.ReadFile("ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	return html
}

// The embedded UI is one self-contained file that works with no network: it must not load scripts,
// styles, fonts or images from another host.
var externalResource = regexp.MustCompile(`(?i)(?:\b(?:src|href)\s*=\s*|url\(\s*|@import\s+(?:url\(\s*)?)["']?(?:https?:)?//`)

func TestUILoadsNothingFromTheNetwork(t *testing.T) {
	if m := externalResource.Find(uiSource(t)); m != nil {
		t.Errorf("ui/index.html references an external resource (%q); inline it instead", m)
	}
}

// Agent and user text is rendered with textContent. innerHTML may only receive constants: a string
// literal or an ICON.* SVG snippet. auditedInnerHTML lists the one dynamic assignment that was
// reviewed (the query is stripped of <, > and & before it is shown); new ones need the same review.
var (
	innerHTMLAssignment = regexp.MustCompile(`\.innerHTML\s*=\s*([^;\n]+);`)
	constantMarkup      = regexp.MustCompile(`^(?:"[^"]*"|'[^']*'|ICON\.\w+(?:\.replace\("[^"]*",\s*'[^']*'\))?)$`)
	auditedInnerHTML    = map[string]bool{
		`"<div class='empty'>No matches for “" + q.replace(/[<>&]/g,"") + "”.</div>"`: true,
	}
)

func TestUIOnlyAssignsConstantMarkup(t *testing.T) {
	matches := innerHTMLAssignment.FindAllSubmatch(uiSource(t), -1)
	if len(matches) == 0 {
		t.Fatal("found no innerHTML assignments; the pattern is stale")
	}
	for _, m := range matches {
		rhs := string(m[1])
		if !constantMarkup.MatchString(rhs) && !auditedInnerHTML[rhs] {
			t.Errorf("innerHTML = %s: build the node with createElement and textContent instead", rhs)
		}
	}
}
