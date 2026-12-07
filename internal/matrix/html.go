package matrix

import (
	_ "embed"
	"html/template"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/wsoham22/silent-truncation/internal/fault"
	"github.com/wsoham22/silent-truncation/internal/runner"
)

//go:embed page.html.tmpl
var pageTmpl string

type htmlCell struct {
	Verdict, Class, Note string
}

type htmlRow struct {
	ID, Name, Correct string
	Cells             []htmlCell
}

type htmlPage struct {
	Clients   []*runner.Report
	Rows      []htmlRow
	Generated string
	Silent    int
	Hang      int
	Total     int
}

// HTML renders the matrix as a self-contained page for GitHub Pages.
func HTML(w io.Writer, reports []*runner.Report) error {
	slices.SortStableFunc(reports, func(a, b *runner.Report) int { return order(a.Client) - order(b.Client) })
	page := htmlPage{Clients: reports}
	latest := time.Time{}
	for _, r := range reports {
		if r.Date.After(latest) {
			latest = r.Date
		}
	}
	page.Generated = latest.Format("2 January 2006")
	for _, f := range fault.All() {
		row := htmlRow{ID: f.ID(), Name: f.Name(), Correct: f.Correct()}
		for _, r := range reports {
			c := htmlCell{Verdict: "—", Class: "na", Note: "not yet measured"}
			for _, o := range r.Results {
				if o.Fault == f.ID() {
					c = htmlCell{Verdict: o.Verdict, Class: strings.ToLower(o.Verdict), Note: o.Note}
					page.Total++
					switch o.Verdict {
					case runner.Silent:
						page.Silent++
					case runner.Hang:
						page.Hang++
					}
				}
			}
			row.Cells = append(row.Cells, c)
		}
		page.Rows = append(page.Rows, row)
	}
	t, err := template.New("page").Funcs(template.FuncMap{"lower": strings.ToLower}).Parse(pageTmpl)
	if err != nil {
		return err
	}
	return t.Execute(w, page)
}
