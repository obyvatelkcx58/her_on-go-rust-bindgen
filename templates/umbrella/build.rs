//! Builds the one Go archive of the program (`go build -buildmode=c-archive`): the Go runtime of
//! the core crate and the Go side of the bindings of the enabled features. Their crates hand their
//! Go modules over as `links` metadata: `DEP_<links>_GOINTEROP_RUNTIME` (the core) and
//! `DEP_<links>_GOINTEROP_GO` with `DEP_<links>_GOINTEROP_IMPORT` (a binding: its Go module and the
//! package of its shim). A Go workspace of them (OUT_DIR/go/go.work) builds a main package that
//! imports them all; minimal version selection picks one version of each Go module they require.
//!
//! The archive is linked whole (`+whole-archive`): the bindings that call into it come after this
//! crate on the command line of the linker, which would leave it out otherwise.
//!
//! Needs Go 1.21+ with cgo and a C compiler: the `toolchain` of the Go modules is downloaded once,
//! unless GOTOOLCHAIN says otherwise. `GO` names another go binary.

use std::{
    collections::BTreeMap,
    env, fs,
    path::{Path, PathBuf},
    process::Command,
};

const LIB_NAME: &str = "gointerop_archive";

/// The Go module of a crate: its directory and the package of it the archive imports.
struct GoModule {
    dir: PathBuf,
    import: String,
}

fn main() {
    let out_dir = PathBuf::from(env::var_os("OUT_DIR").expect("OUT_DIR"));
    let go = env::var("GO").unwrap_or_else(|_| "go".to_owned());
    println!("cargo:rerun-if-changed=build.rs");
    for var in [
        "GO",
        "GOFLAGS",
        "GOTOOLCHAIN",
        "GOPROXY",
        "GOPRIVATE",
        "GONOSUMDB",
        "GOPATH",
        "GOMODCACHE",
        "CC",
        "CGO_CFLAGS",
        "CGO_LDFLAGS",
    ] {
        println!("cargo:rerun-if-env-changed={var}");
    }

    let (runtime, bindings) = go_modules();
    for module in std::iter::once(&runtime).chain(&bindings) {
        println!("cargo:rerun-if-changed={}", module.dir.display());
    }
    let work = out_dir.join("go");
    let main_dir = work.join("archive");
    write_workspace(&work, &main_dir, &runtime, &bindings);

    let archive = out_dir.join(format!("lib{LIB_NAME}.a"));
    let mut cmd = Command::new(&go);
    cmd.current_dir(&main_dir)
        .args([
            "build",
            "-buildmode=c-archive",
            "-trimpath",
            "-buildvcs=false",
            "-tags=netgo,osusergo",
        ])
        .arg("-o")
        .arg(&archive)
        .arg(".")
        .env("CGO_ENABLED", "1")
        .env("GOWORK", work.join("go.work"))
        .env("GOFLAGS", go_flags());
    set_target(&mut cmd);

    let output = cmd.output().unwrap_or_else(|err| {
        panic!("cannot run `{go}` ({err}): install Go 1.21+ or set GO=<path of go>")
    });
    if !output.status.success() {
        panic!(
            "`{go} build -buildmode=c-archive` of the Go workspace {} failed:\n{}{}",
            work.join("go.work").display(),
            String::from_utf8_lossy(&output.stdout),
            String::from_utf8_lossy(&output.stderr)
        );
    }

    link(&out_dir);
}

/// The Go module of the runtime, and those of the bindings of the enabled features (by the
/// `links` name of their crates).
fn go_modules() -> (GoModule, Vec<GoModule>) {
    let mut runtimes = Vec::new();
    let mut bindings: BTreeMap<String, (Option<String>, Option<String>)> = BTreeMap::new();
    for (key, value) in env::vars() {
        let Some(key) = key.strip_prefix("DEP_") else {
            continue;
        };
        if key.ends_with("_GOINTEROP_RUNTIME") {
            runtimes.push(value);
        } else if let Some(links) = key.strip_suffix("_GOINTEROP_GO") {
            bindings.entry(links.to_owned()).or_default().0 = Some(value);
        } else if let Some(links) = key.strip_suffix("_GOINTEROP_IMPORT") {
            bindings.entry(links.to_owned()).or_default().1 = Some(value);
        }
    }
    let runtime = match runtimes.as_slice() {
        [dir] => {
            let dir = PathBuf::from(dir);
            let import = go_mod_directive(&dir, "module")
                .unwrap_or_else(|| panic!("{}/go.mod has no module", dir.display()));
            GoModule { dir, import }
        }
        _ => panic!(
            "want the Go runtime of one core crate (DEP_<links>_GOINTEROP_RUNTIME), found {runtimes:?}"
        ),
    };
    let bindings = bindings
        .into_iter()
        .map(|(links, module)| match module {
            (Some(dir), Some(import)) => GoModule {
                dir: PathBuf::from(dir),
                import,
            },
            _ => panic!("the crate of links = {links:?} hands over half a Go module: {module:?}"),
        })
        .collect();
    (runtime, bindings)
}

/// Writes the Go workspace of the archive: its main module (main_dir), with the modules of the
/// bindings and the runtime, which replaces the one their go.mod requires.
fn write_workspace(work: &Path, main_dir: &Path, runtime: &GoModule, bindings: &[GoModule]) {
    let modules: Vec<&GoModule> = std::iter::once(runtime).chain(bindings).collect();
    let go_version = newest(&modules, "go").unwrap_or_else(|| "1.21".to_owned());
    let toolchain = newest(&modules, "toolchain");

    let mut go_work = format!("go {go_version}\n");
    if let Some(toolchain) = &toolchain {
        go_work += &format!("\ntoolchain {toolchain}\n");
    }
    go_work += "\nuse (\n\t./archive\n";
    for binding in bindings {
        go_work += &format!("\t{}\n", quote(&binding.dir));
    }
    go_work += &format!(
        ")\n\nreplace {} => {}\n",
        runtime.import,
        quote(&runtime.dir)
    );

    let go_mod = format!(
        "module gointerop/archive\n\ngo {go_version}\n\nrequire {} v0.0.0\n",
        runtime.import
    );
    let imports: String = modules
        .iter()
        .map(|module| format!("\t_ {:?}\n", module.import))
        .collect();
    let main_go = format!(
        "// The Go archive of the program, built by the build script of the umbrella crate: the Go\n\
         // runtime and the Go side of the bindings of its enabled features.\n\
         package main\n\nimport (\n{imports})\n\n\
         // A C archive needs a main package; its main is never called.\n\
         func main() {{}}\n"
    );

    fs::create_dir_all(main_dir).expect("create the Go workspace in OUT_DIR");
    for (path, content) in [
        (work.join("go.work"), go_work),
        (main_dir.join("go.mod"), go_mod),
        (main_dir.join("main.go"), main_go),
    ] {
        fs::write(&path, content).unwrap_or_else(|err| panic!("{}: {err}", path.display()));
    }
}

/// The first argument of a directive of the go.mod of a module directory.
fn go_mod_directive(dir: &Path, directive: &str) -> Option<String> {
    let go_mod = fs::read_to_string(dir.join("go.mod"))
        .unwrap_or_else(|err| panic!("{}/go.mod: {err}", dir.display()));
    go_mod.lines().find_map(|line| {
        let mut fields = line.split_whitespace();
        (fields.next() == Some(directive))
            .then(|| fields.next())
            .flatten()
            .map(|value| value.trim_matches('"').to_owned())
    })
}

/// The newest version a directive (go, toolchain) of the go.mod of the modules names.
fn newest(modules: &[&GoModule], directive: &str) -> Option<String> {
    modules
        .iter()
        .filter_map(|module| go_mod_directive(&module.dir, directive))
        .max_by_key(|version| {
            version
                .trim_start_matches("go")
                .split(|c: char| !c.is_ascii_digit())
                .map(|n| n.parse::<u64>().unwrap_or(0))
                .collect::<Vec<_>>()
        })
}

/// A path as a quoted string of go.work.
fn quote(path: &Path) -> String {
    format!(
        "\"{}\"",
        path.display()
            .to_string()
            .replace('\\', "\\\\")
            .replace('"', "\\\"")
    )
}

/// The caller's GOFLAGS, without `-mod=mod`: cargo never changes a go.mod.
fn go_flags() -> String {
    let mut flags: Vec<String> = env::var("GOFLAGS")
        .unwrap_or_default()
        .split_whitespace()
        .filter(|flag| !flag.starts_with("-mod="))
        .map(str::to_owned)
        .collect();
    flags.push("-mod=readonly".to_owned());
    flags.join(" ")
}

/// GOOS, GOARCH and the C compiler of the cargo target, for cross builds.
fn set_target(cmd: &mut Command) {
    let os = env::var("CARGO_CFG_TARGET_OS").unwrap_or_default();
    let arch = env::var("CARGO_CFG_TARGET_ARCH").unwrap_or_default();
    let goos = match os.as_str() {
        "macos" => "darwin",
        other => other,
    };
    let goarch = match arch.as_str() {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        "x86" => "386",
        "riscv64" => "riscv64",
        "arm" => "arm",
        other => other,
    };
    cmd.env("GOOS", goos).env("GOARCH", goarch);

    let target = env::var("TARGET").unwrap_or_default();
    let target_cc = [
        format!("CC_{target}"),
        format!("CC_{}", target.replace('-', "_")),
        "TARGET_CC".to_owned(),
    ]
    .into_iter()
    .find_map(|var| {
        println!("cargo:rerun-if-env-changed={var}");
        env::var(var).ok()
    });
    if let Some(cc) = target_cc {
        cmd.env("CC", cc);
    }
}

/// The archive, whole, and the system libraries the Go runtime calls.
fn link(out_dir: &Path) {
    println!("cargo:rustc-link-search=native={}", out_dir.display());
    println!("cargo:rustc-link-lib=static:+whole-archive={LIB_NAME}");
    match env::var("CARGO_CFG_TARGET_OS").unwrap_or_default().as_str() {
        "macos" => {
            println!("cargo:rustc-link-lib=framework=CoreFoundation");
            println!("cargo:rustc-link-lib=framework=Security");
        }
        "linux" => println!("cargo:rustc-link-lib=dylib=pthread"),
        _ => {}
    }
}
