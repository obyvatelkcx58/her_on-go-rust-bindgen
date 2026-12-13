package bindgen

import "sort"

// report is what the generator bound and what it left out, with the reason: the JSON of -report.
type report struct {
	Generator     string         `json:"generator"`
	Lib           string         `json:"lib"`
	Module        string         `json:"module"`
	ModuleVersion string         `json:"module_version"`
	GoVersion     string         `json:"go_version"`
	Packages      []string       `json:"packages"`
	Ext           string         `json:"ext,omitempty"`
	Externs       []string       `json:"externs,omitempty"`
	Blocklist     []string       `json:"blocklist,omitempty"`
	Bound         map[string]int `json:"bound"`
	Skipped       []skipped      `json:"skipped"`
	seen          map[string]bool
}

type skipped struct {
	Symbol string `json:"symbol"`
	Reason string `json:"reason"`
}

func newReport(opts *options, prog *program) *report {
	r := &report{
		Generator:     "gointerop-bindgen " + Version,
		Lib:           opts.lib,
		Module:        prog.module,
		ModuleVersion: prog.moduleVersion,
		GoVersion:     prog.goVersion,
		Externs:       append([]string(nil), opts.externs...),
		Blocklist:     append([]string(nil), opts.blocklist...),
		Bound:         map[string]int{},
		Skipped:       []skipped{},
		seen:          map[string]bool{},
	}
	for _, p := range prog.packages {
		r.Packages = append(r.Packages, p.Path())
	}
	if prog.ext != nil {
		r.Ext = prog.ext.Path()
	}
	sort.Strings(r.Externs)
	sort.Strings(r.Blocklist)
	return r
}

func (r *report) skip(symbol, reason string) {
	if !r.seen[symbol] {
		r.seen[symbol] = true
		r.Skipped = append(r.Skipped, skipped{symbol, reason})
	}
}

func (r *report) count(what string) {
	r.Bound[what]++
}

// finish sorts the report.
func (r *report) finish() *report {
	sort.Slice(r.Skipped, func(i, j int) bool { return r.Skipped[i].Symbol < r.Skipped[j].Symbol })
	return r
}
