package icons

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestSanitizeKeepsGeometry(t *testing.T) {
	in := `<?xml version="1.0"?><!-- c --><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" width="24" height="24" class="x">
	<title>Router</title><defs><linearGradient id="g"><stop offset="0" stop-color="#ff0000"/></linearGradient></defs>
	<path d="M12 2L2 7l10 5 10-5-10-5z" fill="url(#g)" stroke="currentColor" stroke-width="2"/><use href="#g"/></svg>`
	out, mono, err := Sanitize([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{`viewBox="0 0 24 24"`, `<title>Router</title>`, `fill="url(#g)"`, `stop-color="#ff0000"`, `href="#g"`, `xmlns="http://www.w3.org/2000/svg"`} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s in %s", want, s)
		}
	}
	if strings.Contains(s, "class=") || strings.Contains(s, "<!--") || mono {
		t.Fatalf("class/comment kept or wrongly monochrome: %s", s)
	}
	_, mono, _ = Sanitize([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0h1" fill="currentColor"/></svg>`))
	if !mono {
		t.Fatal("currentColor icon not monochrome")
	}
}

func TestSanitizeRemovesActiveContent(t *testing.T) {
	attacks := []string{
		`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" onload="alert(1)"><path d="M0 0"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><foreignObject><body xmlns="http://www.w3.org/1999/xhtml"><script>alert(1)</script></body></foreignObject></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><a href="javascript:alert(1)"><path d="M0 0"/></a></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="https://evil.example/x.svg#a"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0" fill="url(https://evil.example/p)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><style>@import url(https://evil.example/x.css)</style></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><path style="fill:url(javascript:alert(1))" d="M0 0"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><image href="data:image/png;base64,AAAA"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><animate attributeName="href" to="javascript:alert(1)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><set attributeName="onmouseover" to="alert(1)"/></svg>`,
		`<svg xmlns="http://www.w3.org/2000/svg"><use href="data:image/svg+xml,&lt;svg onload=alert(1)&gt;"/></svg>`,
	}
	for _, a := range attacks {
		out, _, err := Sanitize([]byte(a))
		if err != nil {
			continue
		}
		low := strings.ToLower(string(out))
		for _, bad := range []string{"script", "onload", "onmouse", "javascript", "foreignobject", "evil.example", "style", "data:", "<a", "animate", "<set", "<image"} {
			if strings.Contains(low, bad) {
				t.Errorf("%q survived in %s (input %s)", bad, out, a)
			}
		}
	}
}

func TestSanitizeRejects(t *testing.T) {
	for _, in := range []string{
		`<!DOCTYPE svg [<!ENTITY x "y">]><svg xmlns="http://www.w3.org/2000/svg">&x;</svg>`,
		`<html><body/></html>`,
		`<svg xmlns="http://www.w3.org/2000/svg"></svg><svg xmlns="http://www.w3.org/2000/svg"></svg>`,
		`<?xml-stylesheet href="x.css"?><svg xmlns="http://www.w3.org/2000/svg"/>`,
		`not xml`,
		strings.Repeat("<g>", 40) + strings.Repeat("</g>", 40),
		`<svg xmlns="http://www.w3.org/2000/svg">` + strings.Repeat(" ", MaxBytes) + `</svg>`,
	} {
		if _, _, err := Sanitize([]byte(in)); !errors.Is(err, ErrInvalid) {
			t.Errorf("accepted %.60q: %v", in, err)
		}
	}
}

func TestSanitizeURLValues(t *testing.T) {
	cases := []struct {
		attr, value string
		keep        bool
	}{
		{"fill", "url(#a)", true},
		{"fill", "URL( #a )", true},
		{"fill", "url(https://evil.example/p", false},
		{"fill", "url(//evil.example/x", false},
		{"fill", "u\\rl(https://evil.example/x)", false},
		{"fill", "url(#a) url(https://evil.example/x", false},
		{"fill", "url(url(#a)", false},
		{"fill", "url(", false},
		{"fill", "URL(https://evil.example/x)", false},
		{"fill", "ur\tl(https://evil.example/x)", false},
		{"mask", "url(https://evil.example/m", false},
		{"mask", "url(#m)", true},
		{"stroke", "url(//evil.example/s", false},
		{"clip-path", "url(https://evil.example/c", false},
		{"clip-path", "url(#c)", true},
		{"filter", "url(#f)", false}, // not an allowed attribute, so dropped whatever its value
	}
	for _, c := range cases {
		in := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg"><path %s="%s" d="M0 0"/></svg>`, c.attr, c.value)
		out, _, err := Sanitize([]byte(in))
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if kept := strings.Contains(string(out), c.attr+"="); kept != c.keep {
			t.Errorf("%s=%q kept=%v, want %v: %s", c.attr, c.value, kept, c.keep, out)
		}
		if problem := activeContent(out); problem != "" {
			t.Errorf("%s=%q: %s", c.attr, c.value, problem)
		}
	}
}

func FuzzSanitize(f *testing.F) {
	f.Add(`<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0" fill="url(#a)"/></svg>`)
	f.Add(`<svg xmlns="http://www.w3.org/2000/svg" onload="x"><script>1</script></svg>`)
	f.Fuzz(func(t *testing.T, in string) {
		out, _, err := Sanitize([]byte(in))
		if err != nil {
			return
		}
		// Output must itself be accepted and stable, and never contain active content.
		again, _, err := Sanitize(out)
		if err != nil || string(again) != string(out) {
			t.Fatalf("not idempotent: %q -> %q (%v)", out, again, err)
		}
		if problem := activeContent(out); problem != "" {
			t.Fatalf("%s in %q", problem, out)
		}
	})
}

// deniedElements is the test's own list of active or external-content elements. It is deliberately independent of
// sanitize.go, so a sanitizer change that starts emitting one of these fails the fuzz oracle.
var deniedElements = map[string]bool{
	"script": true, "foreignobject": true, "style": true, "a": true, "image": true, "iframe": true,
	"animate": true, "animatemotion": true, "animatetransform": true, "set": true, "handler": true, "listener": true,
}

const svgNS = "http://www.w3.org/2000/svg"

var (
	localFragment = regexp.MustCompile(`^#[A-Za-z][A-Za-z0-9_.:-]*$`)
	cssURL        = regexp.MustCompile(`(?i)url\(([^)]*)\)`)
)

// stripSpace removes whitespace and control characters, so that obfuscations such as "java\tscript:" are seen as
// the scheme they spell.
func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// activeContent reports the first active-content problem in a sanitized SVG: an element outside the output
// vocabulary or on the denylist, an event-handler attribute (any name starting with "on", case-insensitive), a
// style attribute, an href that is not a local fragment, or a url(...) that is not a local fragment. It walks the
// parsed markup, so text content such as "0 on" is never mistaken for an attribute.
func activeContent(out []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(out))
	dec.Strict = true
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return ""
		}
		if err != nil {
			return "unparseable output: " + err.Error()
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		name := se.Name.Local
		if se.Name.Space != "" && se.Name.Space != svgNS {
			return fmt.Sprintf("element <%s> in namespace %s", name, se.Name.Space)
		}
		if deniedElements[strings.ToLower(name)] {
			return fmt.Sprintf("denied element <%s>", name)
		}
		if !allowedElements[name] {
			return fmt.Sprintf("element <%s>", name)
		}
		for _, a := range se.Attr {
			an := strings.ToLower(a.Name.Local)
			if strings.HasPrefix(an, "on") {
				return fmt.Sprintf("event attribute %s on <%s>", a.Name.Local, name)
			}
			if an == "style" {
				return fmt.Sprintf("style attribute on <%s>", name)
			}
			v := stripSpace(a.Value)
			if an == "href" && !localFragment.MatchString(v) {
				return fmt.Sprintf("non-local href %q on <%s>", a.Value, name)
			}
			if lv := strings.ToLower(v); strings.Contains(lv, "javascript:") || strings.Contains(lv, "data:") {
				return fmt.Sprintf("script or data URL in %s on <%s>", a.Name.Local, name)
			}
			if strings.Contains(strings.ToLower(v), "url(") {
				matches := cssURL.FindAllStringSubmatch(v, -1)
				if len(matches) != strings.Count(strings.ToLower(v), "url(") {
					return fmt.Sprintf("malformed url() in %s on <%s>", a.Name.Local, name)
				}
				for _, m := range matches {
					if !localFragment.MatchString(strings.Trim(m[1], `'"`)) {
						return fmt.Sprintf("non-local url() in %s on <%s>", a.Name.Local, name)
					}
				}
			}
		}
	}
}
