package bindgen

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestInternalTypesByAlias generates the bindings of testdata/aliasmod, whose API uses the types
// of its internal package through aliases: they are bound where the aliases are, and the shim
// names them by the aliases (it cannot import the internal package).
func TestInternalTypesByAlias(t *testing.T) {
	out := generateFixture(t, "aliasmod")
	for _, want := range []string{
		"/// Code is a function code.\n",
		"pub struct Code(pub u8);\n",
		"    pub fn string(self) -> __String {",
		"impl ::core::fmt::Display for Code {",
		"pub const READ: crate::Code = crate::Code(3);\n",
		"pub struct Error(__Handle);\n",
		`const GO_TYPE: &'static str = "*proto.Error";`,
		"impl ::core::convert::From<Error> for __GoError {",
		"    pub fn code(&self) -> crate::Code {",
		"pub type Other = crate::Code;\n",
		"pub fn codes() -> __Vec<crate::Code> {",
		"pub fn map<F0: Fn(crate::Code) -> crate::Code + Send + Sync + 'static>(",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	if strings.Contains(out.rust, "mod go {") {
		t.Error("bindings.rs has a module of other packages: the internal types are not homed at their aliases")
	}
	out.wantSkipped(t, "example.com/aliasmod.KindOf: result 0: type example.com/aliasmod/internal/proto.Kind of a package the shim cannot import")
	for name, src := range out.shim {
		if strings.Contains(src, "internal/proto") {
			t.Errorf("the shim file %s imports the internal package", name)
		}
	}
	out.vet(t)
}

// TestLocksAreNotCopied generates the bindings of testdata/lockmod: Rust gets a lock by
// reference (a field getter), never a copy (a setter, a parameter by value).
func TestLocksAreNotCopied(t *testing.T) {
	out := generateFixture(t, "lockmod")
	for _, want := range []string{
		"    pub fn mutex(&self) -> crate::go::sync::Mutex {",
		"    pub fn guard(&self) -> crate::go::sync::RWMutex {",
		"    pub fn hits(&self) -> crate::go::sync::atomic::Int64 {",
		"    pub fn set_n(&self, value: i64) {",
		"    pub fn set_pool(&self, value: __Option<&crate::go::sync::Pool>) {",
		"    pub fn lock(&self) {",
		"pub fn reset(c: &crate::Counter) {",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	out.wantSkipped(t,
		"example.com/lockmod.Count: parameter c: type example.com/lockmod.Counter holds a lock: passed by value, a copy",
		"example.com/lockmod.Counter.Guard (set): type sync.RWMutex holds a lock: a copy of it is a bug",
		"example.com/lockmod.Counter.Hits (set): type sync/atomic.Int64 holds a lock: a copy of it is a bug",
		"example.com/lockmod.Counter.Mutex (set): type sync.Mutex holds a lock: a copy of it is a bug",
	)
	out.vet(t)
}

// TestCallbackErrors generates the bindings of testdata/cbmod: a closure returns the last error
// of a Go func as the Err of a Result, another one as an Option (nil, or not).
func TestCallbackErrors(t *testing.T) {
	out := generateFixture(t, "cbmod")
	for _, want := range []string{
		"pub fn retry<F0: Fn(i64) -> (__Option<__GoError>, bool) + Send + Sync + 'static>(",
		"pub fn check<F0: Fn() -> __Result<(), __GoError> + Send + Sync + 'static>(f: F0) -> __Result<(), __GoError> {",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	out.wantSkipped(t)
	out.vet(t)
}

// TestExt generates the bindings of testdata/ifacemod with the hand-written Go package
// testdata/ext/ifacemod: it is bound as the Rust module ext, its type implements the interface of
// the module with a func Rust sets.
func TestExt(t *testing.T) {
	out := generateFixture(t, "ifacemod")
	for _, want := range []string{
		"pub fn greet_all(g: &dyn __GoObject, names: &[&str]) -> __Result<__String, __GoError> {",
		"/// The hand-written Go package `example.com/test/ext/ifacemod` of these bindings (`-ext`), not generated.\npub mod ext {",
		// A link into the hand-written package is left out (pkg.go.dev does not have it), others kept.
		"    /// FuncGreeter is an ifacemod.Greeter: FuncGreeter.Greet calls Fn, whose error is returned as\n    /// is (see [errors.Is](https://pkg.go.dev/errors#Is)).\n",
		"    pub struct FuncGreeter(__Handle);\n",
		`        const GO_TYPE: &'static str = "*ext.FuncGreeter";`,
		"        pub fn greet(&self, name: &str) -> __Result<__String, __GoError> {",
		"        pub fn set_fn<F0: Fn(__String) -> __Result<__String, __GoError> + Send + Sync + 'static>(",
		"pub fn gointerop_ifacemod__ext__FuncGreeter__new() -> usize;",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	if _, ok := out.shim["ext_pkg.go"]; !ok {
		t.Errorf("the shim has no ext_pkg.go: %v", sortedKeys(out.shim))
	}
	if out.report.Ext != "example.com/test/ext/ifacemod" {
		t.Errorf("report: ext %q", out.report.Ext)
	}
	out.wantSkipped(t, "example.com/test/ext/ifacemod.FuncGreeter.Fn (get): func value returned to Rust")
	out.vet(t)
}

// TestGenerics generates the bindings of testdata/genmod: the instances of generic types its API
// uses are bound, and the instances -instantiate names (of a generic function or type).
func TestGenerics(t *testing.T) {
	out := generateFixture(t, "genmod", func(o *options) {
		o.instantiate = []string{"Map[int, string]", "First[int]", "Box[time.Duration]=DurationBox"}
	})
	for _, want := range []string{
		"/// Box holds a value.\n///\n/// The instance `Box[int]` of the generic Go type.\n#[derive(Clone)]\n#[repr(transparent)]\npub struct BoxInt(__Handle);\n",
		`const GO_TYPE: &'static str = "*genmod.Box[int]";`,
		"    pub fn get(&self) -> i64 {",
		"    pub fn set_value(&self, value: i64) {",
		"pub fn int_box(v: i64) -> __Option<crate::BoxInt> {",
		"/// The instance `Map[int, string]` of the generic Go function.\npub fn map_int_string<F0: Fn(i64) -> __String + Send + Sync + 'static>(",
		"pub fn first_int(s: &dyn __GoObject) -> __Result<i64, __GoError> {",
		"pub struct SourceInt(__Handle);\n",
		"    pub fn next(&self) -> __Result<i64, __GoError> {",
		"pub struct DurationBox(__Handle);\n",
		"    pub fn get(&self) -> __Duration {",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	root := out.shim["root_pkg.go"]
	for _, want := range []string{
		"p_example_com_genmod.Map[int, string](v0, v1)",
		"p_example_com_genmod.First[int](v0)",
		"gi.Ptr[p_example_com_genmod.Box[p_time.Duration]](uintptr(self))",
	} {
		if !strings.Contains(root, want) {
			t.Errorf("root_pkg.go of the shim lacks %q", want)
		}
	}
	out.wantSkipped(t,
		"example.com/genmod.Pair: generic type: bound per instance, as the API uses it or -instantiate names it",
		"example.com/genmod.Unused: generic function: bound per instance, see -instantiate",
	)
	out.vet(t)
}

// TestChannels generates the bindings of testdata/chanmod: a channel is a Receiver, Sender or Chan
// of the core (by its direction), whose operations are generated once per element type.
func TestChannels(t *testing.T) {
	out := generateFixture(t, "chanmod")
	for _, want := range []string{
		"pub fn count(n: i64) -> __Receiver<i64> {",
		"pub fn echo(in_: &dyn __RecvChan<__String>) -> __Receiver<__String> {",
		"pub fn fill(out: &dyn __SendChan<__Option<crate::Event>>, n: i64) {",
		"pub fn after(d: __Duration) -> __Receiver<()> {",
		"pub fn pipe() -> __Chan<__String> {",
		"pub fn errors() -> __Receiver<__Option<__GoError>> {",
		"    pub fn done(&self) -> __Receiver<()> {",
		"    pub fn set_done(&self, value: &dyn __RecvChan<()>) {",
		"/// A new Go `chan int`, with room for `capacity` values: `make(chan int, capacity)`.\npub fn make_chan_int(capacity: usize) -> __Chan<i64> {",
		"pub fn make_chan_error(capacity: usize) -> __Chan<__Option<__GoError>> {",
		"    /// The channels of `*chanmod.Event`.\n    pub static CHAN",
		// Go errors are received as Option<GoError>, sent as &GoError: not sent from Rust.
		"        send: __None,\n        start_send: __None,\n",
		"        send: __Some(chan0::send),\n        start_send: __Some(chan0::start_send),\n",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	chans := out.shim["chans.go"]
	for _, want := range []string{
		"gi.ChanRecv(gi.RecvChan[int](uintptr(ch)), int64(timeout))",
		"gi.ChanSend(gi.SendChan[string](uintptr(ch)), v0, int64(timeout))",
		"gi.StartRecv(gi.RecvChan[struct{}](uintptr(ch)), uintptr(wake), uintptr(data))",
		"gi.StartSend(gi.SendChan[string](uintptr(ch)), v0, uintptr(wake), uintptr(data))",
		"make(chan *p_example_com_chanmod.Event, int(capacity))",
	} {
		if !strings.Contains(chans, want) {
			t.Errorf("chans.go of the shim lacks %q", want)
		}
	}
	out.wantSkipped(t)
	out.vet(t)
}

// TestAsync generates the bindings of testdata/asyncmod: a function or method that takes a
// context.Context has an _async variant, named once the other names of its scope are taken.
func TestAsync(t *testing.T) {
	out := generateFixture(t, "asyncmod")
	for _, want := range []string{
		"    /// Asynchronous [`read`](Self::read): Go runs it in a goroutine.\n    ///\n    /// Dropping the future cancels the context of the call, derived from `ctx`.\n",
		"    pub fn read_async(&self, ctx: &__Context, addr: u16, n: i64) -> __GoFuture<__Result<__Vec<u16>, __GoError>> {",
		"pub fn wait_async() -> i64 {",
		"/// Asynchronous [`wait`](fn@wait):",
		"pub fn wait_async_2(ctx: &__Context, d: __Duration) -> __GoFuture<__Result<(), __GoError>> {",
		"pub fn ping_async(ctx: &__Context) -> __GoFuture<()> {",
		"pub fn join_async(parts: &[&str], ctx: &__Context) -> __GoFuture<(__String, i64)> {",
		"pub fn each_async<F0: Fn(i64) -> bool + Send + Sync + 'static>(ctx: &__Context, f: F0) -> __GoFuture<()> {",
		"    unsafe { __GoFuture::__start(__start, __take) }\n",
	} {
		if !strings.Contains(out.rust, want) {
			t.Errorf("bindings.rs lacks %q", want)
		}
	}
	root := out.shim["root_pkg.go"]
	for _, want := range []string{
		"gi.StartOp(v0, uintptr(wake), uintptr(data), func(ctx p_context.Context) func(o0_ptr *unsafe.Pointer, o0_len *C.size_t, e *C.uintptr_t) C.int32_t {",
		"r0, err := x.Read(ctx, v1, v2)",
		"gi.StartOp(v1, uintptr(wake), uintptr(data), func(ctx p_context.Context) func(o0_ptr *unsafe.Pointer, o0_len *C.size_t, o1 *C.int64_t, e *C.uintptr_t) C.int32_t {",
		"r0, r1 := p_example_com_asyncmod.Join(v0, ctx)",
		"return gi.TakeOp[func(e *C.uintptr_t) C.int32_t](uintptr(op))(e)",
	} {
		if !strings.Contains(root, want) {
			t.Errorf("root_pkg.go of the shim lacks %q", want)
		}
	}
	if n := out.report.Bound["async variants"]; n != 6 {
		t.Errorf("%d async variants, want 6", n)
	}
	out.wantSkipped(t)
	out.vet(t)
}

// fixtureOutput is what the generator wrote for a module of testdata.
type fixtureOutput struct {
	dir     string            // the Go module of the shim
	lib     string            // the binding, named after the module
	rust    string            // bindings.rs
	report  report            // report.json
	shim    map[string]string // the files of the shim, by name
	skipped []string          // "<symbol>: <reason>" of the report
}

// generateFixture generates the bindings of the module testdata/<name> (example.com/<name>) in
// a temporary Go module that requires it (as go/ of a binding crate: the shim in shim/), with the
// hand-written package testdata/ext/<name>, if any, copied into that module as ext/<name>.
func generateFixture(t *testing.T, name string, configure ...func(*options)) *fixtureOutput {
	t.Helper()
	fixture, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	module := "example.com/" + name
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "go.mod"), "module example.com/test\n\ngo 1.26.0\n\nrequire "+module+" v0.0.0\n\nreplace "+module+" => "+fixture+"\n")
	opts := &options{
		lib:     name,
		module:  module,
		goDir:   dir,
		runtime: "example.com/test/gointerop",
		rustOut: filepath.Join(dir, "bindings.rs"),
		goOut:   filepath.Join(dir, "shim"),
		report:  filepath.Join(dir, "report.json"),
	}
	if files, err := os.ReadDir(filepath.Join("testdata", "ext", name)); err == nil {
		for _, f := range files {
			writeTestFile(t, filepath.Join(dir, "ext", name, f.Name()), readTestFile(t, filepath.Join("testdata", "ext", name, f.Name())))
		}
		opts.ext = "./ext/" + name
	}
	for _, c := range configure {
		c(opts)
	}
	prog, err := load(opts)
	if err != nil {
		t.Fatal(err)
	}
	g := newGenerator(opts, prog)
	if err := g.collect(); err != nil {
		t.Fatal(err)
	}
	if err := g.write(); err != nil {
		t.Fatal(err)
	}

	out := &fixtureOutput{dir: dir, lib: name, rust: readTestFile(t, opts.rustOut), shim: map[string]string{}}
	if err := json.Unmarshal([]byte(readTestFile(t, opts.report)), &out.report); err != nil {
		t.Fatal(err)
	}
	for _, s := range out.report.Skipped {
		out.skipped = append(out.skipped, s.Symbol+": "+s.Reason)
	}
	files, err := os.ReadDir(opts.goOut)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		out.shim[f.Name()] = readTestFile(t, filepath.Join(opts.goOut, f.Name()))
	}
	return out
}

func TestHeader(t *testing.T) {
	out := generateFixture(t, "lockmod", func(o *options) { o.header = "Copyright 2026 Example." })
	for name, text := range map[string]string{"bindings.rs": out.rust, "shim.go": out.shim["shim.go"], "shim.h": out.shim["shim.h"]} {
		if !strings.HasPrefix(text, "// Copyright 2026 Example.\n// Code generated by gointerop-bindgen ") {
			t.Errorf("%s starts with %q", name, text[:min(len(text), 100)])
		}
	}
}

// wantSkipped checks what the report lists as left out, in its order.
func (out *fixtureOutput) wantSkipped(t *testing.T, want ...string) {
	t.Helper()
	if got := strings.Join(out.skipped, "\n"); got != strings.Join(want, "\n") {
		t.Errorf("left out:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
	}
}

// vet runs go vet on the shim (and the -ext package), with the Go runtime of the core crate as the
// package gointerop of the module: it compiles, and holds none of the bugs vet finds (copied
// locks, misused unsafe.Pointer, ...).
func (out *fixtureOutput) vet(t *testing.T) {
	t.Helper()
	if testing.Short() {
		return
	}
	runtimeDir := filepath.Join("..", "templates", "core", "go")
	files, err := os.ReadDir(runtimeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if ext := filepath.Ext(f.Name()); ext == ".go" || ext == ".c" || ext == ".h" {
			writeTestFile(t, filepath.Join(out.dir, "gointerop", f.Name()), readTestFile(t, filepath.Join(runtimeDir, f.Name())))
		}
	}
	if b, err := goCommand(out.dir, "vet", "./...").CombinedOutput(); err != nil {
		t.Fatalf("go vet of the shim: %v\n%s", err, b)
	}
}

func writeTestFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readTestFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
