package email

import (
	"bytes"
	"fmt"
	"html/template"
	"strings"
)

// Page is the content of a mail in the one shared layout: a heading, some plain
// paragraphs and a muted last line. It has no link, image or remote content, so
// a mail built from it can carry no tracking. A caller supplies the words, in
// the recipient's language, and strips control characters from any value a
// person typed before it gets here.
type Page struct {
	// Lang is the HTML document's language tag.
	Lang       string
	Heading    string
	Paragraphs []string
	Footer     string
}

var layout = template.Must(template.New("mail").Parse(`<!DOCTYPE html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Heading}}</title>
</head>
<body style="margin:0;padding:24px;font-family:sans-serif;line-height:1.5;color:#1a1a1a">
<div style="max-width:32rem;margin:0 auto">
<h1 style="font-size:1.25rem">{{.Heading}}</h1>
{{range .Paragraphs}}<p>{{.}}</p>
{{end}}{{with .Footer}}<p style="font-size:0.875rem;color:#666666">{{.}}</p>
{{end}}</div>
</body>
</html>
`))

// Layout renders a Page as the plain-text part and the HTML part of a Message.
// Every value is escaped in the HTML.
func Layout(p Page) (text, html string, err error) {
	var buf bytes.Buffer
	if err := layout.Execute(&buf, p); err != nil {
		return "", "", fmt.Errorf("email: render the layout: %w", err)
	}
	blocks := append([]string{p.Heading}, p.Paragraphs...)
	if p.Footer != "" {
		blocks = append(blocks, p.Footer)
	}
	return strings.Join(blocks, "\n\n") + "\n", buf.String(), nil
}
