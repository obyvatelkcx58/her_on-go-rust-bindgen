package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// generateCore writes the core crate of the workspace from templates/core: the runtime of the
// bindings, the same in every workspace but for the names. The whole crate is generated: a file
// of src/, tests/ or go/ the template has no more goes.
func (w *workspace) generateCore() error {
	goModule, err := w.coreGoModuleName()
	if err != nil {
		return err
	}
	// Hand-written Go code of gointerop 0.2 lived in go/ext/<lib> of the core.
	if exts, _ := filepath.Glob(filepath.Join(w.coreGoDir(), "ext", "*")); exts != nil {
		return fmt.Errorf("%s/go/ext holds hand-written Go code: move go/ext/<lib>/ of the core to %s/go/ext/ (the Go module of the binding)", w.coreDir, w.bindingDir("<lib>"))
	}
	values := map[string]string{
		"CORE_CRATE":     w.coreCrate,
		"CORE_LINKS":     w.coreLinks,
		"CORE_GO_MODULE": goModule,
		"CRATE_PREFIX":   w.cratePrefix,
	}
	written, changed, err := w.writeTemplates("core", w.coreDir, values, nil)
	if err != nil {
		return err
	}
	removed, err := w.removeStale(w.coreDir, []string{"src", "tests", "go"}, written, nil)
	if err != nil {
		return err
	}
	fmt.Printf("%s: the core crate (Go module %s); %d files changed\n", w.coreDir, goModule, changed+removed)
	return nil
}

// coreGoModuleName is the module path of the Go side of the runtime: GOINTEROP_CORE_GO_MODULE,
// else the one go/go.mod of the core names already.
func (w *workspace) coreGoModuleName() (string, error) {
	if w.coreGoModule != "" {
		return w.coreGoModule, nil
	}
	goMod := filepath.Join(w.coreGoDir(), "go.mod")
	data, err := os.ReadFile(goMod)
	if errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("gointerop.env sets no GOINTEROP_CORE_GO_MODULE, the Go module of the runtime (go/ of the core crate)")
	}
	if err != nil {
		return "", err
	}
	if m := regexp.MustCompile(`(?m)^module\s+(\S+)`).FindStringSubmatch(string(data)); m != nil {
		return strings.Trim(m[1], `"`), nil
	}
	return "", fmt.Errorf("%s has no module directive", goMod)
}
