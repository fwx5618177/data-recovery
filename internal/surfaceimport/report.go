package surfaceimport

import (
	_ "embed"
	"fmt"
	"html/template"
)

//go:embed report.html
var markup string

var report = template.Must(template.New("external").Funcs(template.FuncMap{
	"ordinal": func(i int) string { return fmt.Sprintf("%03d", i+1) },
	"wide":    func(it Item) bool { return it.Screenshot != nil && it.Screenshot.Width > it.Screenshot.Height },
	"lastWide": func(items []Item) bool {
		return len(items) > 0 && items[len(items)-1].Screenshot != nil && items[len(items)-1].Screenshot.Width > items[len(items)-1].Screenshot.Height
	},
}).Parse(markup))
