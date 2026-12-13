package main

import (
	"fmt"
	"sort"
	"strings"
)

// binding is a binding of the workspace, as its bindgen.env sets it up.
type binding struct {
	lib   string
	crate string
	*bindingSettings
}

// readBindings reads the bindgen.env of the bindings libs.
func (w *workspace) readBindings(libs []string) ([]*binding, error) {
	var bindings []*binding
	for _, lib := range libs {
		s, err := readBindingSettings(w.path(w.bindingDir(lib), "bindgen.env"))
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, &binding{lib: lib, crate: w.cratePrefix + lib, bindingSettings: s})
	}
	return bindings, nil
}

// generateUmbrella writes the umbrella crate of the workspace from templates/umbrella: a Cargo
// feature, an optional dependency, a module (the re-export of the binding crate) and a test per
// binding. The whole crate is generated: a file of src/ or tests/ the template has no more goes.
func (w *workspace) generateUmbrella(bindings []*binding) error {
	var features, dependencies, table, tests []string
	// Sorted by crate, no blank line between them: as rustfmt orders imports.
	reexports := map[string]string{w.coreCrate: fmt.Sprintf("/// The runtime of the bindings: handles, errors, contexts, channels and futures.\npub use %s as gointerop;", w.coreCrate)}
	for _, b := range bindings {
		features = append(features, fmt.Sprintf("%s = [\"dep:%s\"]", b.lib, b.crate))
		dependencies = append(dependencies, fmt.Sprintf("%s = { workspace = true, optional = true }", b.crate))
		table = append(table, fmt.Sprintf("//! | `%s` | `%s` %s |", b.lib, b.module, b.version))
		reexports[b.crate] = fmt.Sprintf(`/// The bindings for the Go module `+"`%[3]s`"+` %[4]s (feature `+"`%[1]s`"+`).
#[cfg(feature = "%[1]s")]
pub use %[2]s as %[1]s;`, b.lib, b.crate, b.module, b.version)
		tests = append(tests, fmt.Sprintf(`
#[cfg(feature = "%[1]s")]
#[test]
fn %[1]s_is_linked() {
    use %[2]s::%[1]s as binding;

    let linked = binding::go_module_version();
    assert!(
        linked == binding::GO_MODULE_VERSION || linked == "(devel)",
        "linked {linked}"
    );
}`, b.lib, w.umbrellaCrate))
	}
	values := map[string]string{
		"UMBRELLA_CRATE":   w.umbrellaCrate,
		"CORE_CRATE":       w.coreCrate,
		"CRATES_DIR":       w.cratesDir,
		"CRATE_PREFIX":     w.cratePrefix,
		"CRATE_DIR_PREFIX": w.crateDirPrefix,
		"FEATURES":         strings.Join(features, "\n"),
		"DEPENDENCIES":     strings.Join(dependencies, "\n"),
		"BINDING_TABLE":    strings.Join(table, "\n"),
		"REEXPORTS":        strings.Join(sortedValues(reexports), "\n"),
		"BINDING_TESTS":    strings.Join(tests, "\n"),
	}
	written, changed, err := w.writeTemplates("umbrella", w.umbrellaDir, values, nil)
	if err != nil {
		return err
	}
	removed, err := w.removeStale(w.umbrellaDir, []string{"src", "tests"}, written, nil)
	if err != nil {
		return err
	}
	if err := w.addDependency(w.umbrellaCrate, w.umbrellaDir); err != nil {
		return err
	}
	var libs []string
	for _, b := range bindings {
		libs = append(libs, b.lib)
	}
	list := strings.Join(libs, ", ")
	if list == "" {
		list = "(none)"
	}
	fmt.Printf("%s: the umbrella crate with the features %s; %d files changed\n", w.umbrellaDir, list, changed+removed)
	return nil
}

// sortedValues are the values of m, sorted by their keys.
func sortedValues(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	values := make([]string, len(keys))
	for i, k := range keys {
		values[i] = m[k]
	}
	return values
}
