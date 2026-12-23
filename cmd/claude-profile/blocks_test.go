package main

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"
)

// A style is added by adding its file, and nothing else.
func TestBlockStyles(t *testing.T) {
	styles, css, err := blockStyles(fstest.MapFS{
		"blocks/b.css": {Data: []byte("/* Second */\n.limit { --level: 1%; }\n")},
		"blocks/z.css": {Data: []byte("/* First & <best> */\n")},
	})
	if err != nil || len(styles) != 2 || styles[0].ID != "z" || styles[1] != (blockStyle{"b", "Second"}) {
		t.Fatalf("styles = %+v, %v", styles, err)
	}
	if !strings.Contains(string(css), "[data-blocks=\"b\"] {\n/* Second */\n.limit { --level: 1%; }\n}") {
		t.Errorf("css = %s", css)
	}
	page, err := uiPage(fstest.MapFS{"index.html": {Data: []byte(`{{range .Blocks}}<option value="{{.ID}}">{{.Name}}</option>{{end}}`)}}, styles)
	if err != nil || !strings.Contains(string(page), `<option value="z">First &amp; &lt;best&gt;</option>`) {
		t.Errorf("page = %s, %v", page, err)
	}
	if _, _, err := blockStyles(fstest.MapFS{"blocks/a.css": {Data: []byte(".limit {}\n")}}); err == nil {
		t.Error("a style without a name was accepted")
	}
}

func TestBlockStylesShipped(t *testing.T) {
	ui, _ := fs.Sub(uiFiles, "ui")
	styles, _, err := blockStyles(ui)
	if err != nil {
		t.Fatal(err)
	}
	s := uiFixture(t)
	page := uiDo(s, "GET", "/usage", "127.0.0.1:4747", false).Body.String()
	css := uiDo(s, "GET", "/blocks.css", "127.0.0.1:4747", false)
	if css.Code != http.StatusOK || !strings.HasPrefix(css.Header().Get("Content-Type"), "text/css") {
		t.Errorf("/blocks.css = %d %s", css.Code, css.Header().Get("Content-Type"))
	}
	def := false
	for _, b := range styles {
		def = def || b.ID == "fill" // what app.js falls back to
		if !strings.Contains(page, `<option value="`+b.ID+`">`) {
			t.Errorf("%s is not in Settings", b.ID)
		}
		body, _ := fs.ReadFile(ui, "blocks/"+b.ID+".css")
		if strings.Count(string(body), "{") != strings.Count(string(body), "}") {
			t.Errorf("%s: unbalanced braces would break the styles after it", b.ID)
		}
	}
	if !def {
		t.Error("the default style, fill, is gone; change DEFAULTS in app.js too")
	}
}
