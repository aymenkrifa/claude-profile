package main

import (
	"bytes"
	"fmt"
	"html/template"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// blockStyle is one look for the usage blocks: a file in ui/blocks, whose first
// line is a comment holding its name in Settings.
type blockStyle struct{ ID, Name string }

// blockStyles lists the styles by name, and one stylesheet with all of them.
// Each is nested under its own id, so a file is written as if it were alone.
func blockStyles(ui fs.FS) ([]blockStyle, []byte, error) {
	files, err := fs.Glob(ui, "blocks/*.css")
	if err != nil {
		return nil, nil, err
	}
	var styles []blockStyle
	var css bytes.Buffer
	for _, file := range files {
		body, err := fs.ReadFile(ui, file)
		if err != nil {
			return nil, nil, err
		}
		first, _, _ := strings.Cut(string(body), "\n")
		name, opened := strings.CutPrefix(strings.TrimSpace(first), "/*")
		name, closed := strings.CutSuffix(name, "*/")
		if name = strings.TrimSpace(name); !opened || !closed || name == "" {
			return nil, nil, fmt.Errorf("%s: the first line must be /* its name */", file)
		}
		id := strings.TrimSuffix(path.Base(file), ".css")
		styles = append(styles, blockStyle{id, name})
		fmt.Fprintf(&css, "[data-blocks=%q] {\n%s}\n", id, body)
	}
	slices.SortFunc(styles, func(a, b blockStyle) int { return strings.Compare(a.Name, b.Name) })
	return styles, css.Bytes(), nil
}

// uiPage is index.html with the styles in its Settings.
func uiPage(ui fs.FS, styles []blockStyle) ([]byte, error) {
	t, err := template.ParseFS(ui, "index.html")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = t.Execute(&out, struct{ Blocks []blockStyle }{styles})
	return out.Bytes(), err
}
