//! Hands the Go side of the runtime, the Go module go/, to the build script of the umbrella crate
//! of the workspace (the `links` metadata `DEP_<links>_GOINTEROP_RUNTIME`): that one builds the
//! Go archive of the program. Nothing is built here, so the crate needs no Go to compile.

use std::{env, path::PathBuf};

fn main() {
    let manifest_dir =
        PathBuf::from(env::var_os("CARGO_MANIFEST_DIR").expect("CARGO_MANIFEST_DIR"));
    println!(
        "cargo:gointerop_runtime={}",
        manifest_dir.join("go").display()
    );
    println!("cargo:rerun-if-changed=build.rs");
}
