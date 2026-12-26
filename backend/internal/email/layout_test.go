package email

import (
	"strings"
	"testing"
)

func TestTheLayoutEscapesEveryValueInTheHTMLAndKeepsItInTheText(t *testing.T) {
	text, html, err := Layout(Page{
		Lang:       `en-GB"><script>`,
		Heading:    `A <heading> & "more"`,
		Paragraphs: []string{`one <b>two</b>`, `it's {{.}}`},
		Footer:     `<a href="x">foot</a>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"<script>", "<heading>", "<b>two</b>", `<a href="x">`} {
		if strings.Contains(html, raw) {
			t.Errorf("%q reached the HTML unescaped:\n%s", raw, html)
		}
	}
	for _, want := range []string{"&lt;heading&gt; &amp;", "one &lt;b&gt;two&lt;/b&gt;", "{{.}}", "&lt;a href="} {
		if !strings.Contains(html, want) {
			t.Errorf("the HTML lacks %q:\n%s", want, html)
		}
	}
	want := "A <heading> & \"more\"\n\none <b>two</b>\n\nit's {{.}}\n\n<a href=\"x\">foot</a>\n"
	if text != want {
		t.Errorf("text = %q, want %q", text, want)
	}
}

func TestTheLayoutHasNoLinkImageOrRemoteContentOfItsOwn(t *testing.T) {
	_, html, err := Layout(Page{Lang: "en-GB", Heading: "h", Paragraphs: []string{"p"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<a ", "<img", "<link", "<script", "url(", "http:", "https:"} {
		if strings.Contains(html, bad) {
			t.Errorf("the layout holds %q:\n%s", bad, html)
		}
	}
	if !strings.Contains(html, `lang="en-GB"`) || !strings.Contains(html, `charset="utf-8"`) {
		t.Errorf("html = %s", html)
	}
}
