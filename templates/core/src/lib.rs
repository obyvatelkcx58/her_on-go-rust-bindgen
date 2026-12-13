//! The runtime of the generated Go bindings (`{{CRATE_PREFIX}}<lib>`): Go values held by Rust
//! ([`Handle`], [`GoObject`]), Go errors ([`GoError`]), contexts ([`Context`]), `any`
//! ([`GoAny`]), times ([`time`]), channels ([`Receiver`], [`Sender`], [`Chan`]) and Go calls as
//! futures ([`GoFuture`]).
//!
//! Its Go side, go/, is a Go module of its own: the umbrella crate of the workspace builds it into
//! the one Go archive of the program, with the Go code of the bindings it links (Go allows one
//! runtime per process). `links = "{{CORE_LINKS}}"` keeps a second version of this crate out of
//! the dependency graph.
//!
//! A Go call blocks the calling thread until Go returns, like any Go function; the `_async`
//! variant of a function that takes a `context.Context` returns a [`GoFuture`] instead. Go calls
//! the Rust closures given as callbacks on its own threads, so they are `Send + Sync`.

mod any;
mod chan;
mod context;
mod error;
mod ffi;
mod future;
mod handle;
pub mod time;

#[doc(hidden)]
#[path = "private.rs"]
pub mod __private;
use __private as private;
pub use any::GoAny;
pub use chan::{
    Chan, Iter, Receiver, Recv, RecvChan, RecvError, SendChan, SendError, SendFuture, Sender,
};
pub use context::{CancelFunc, Context};
pub use error::GoError;
pub use future::GoFuture;
pub use handle::{FromHandle, GoObject, GoType, Handle, live_handles};

/// The version of the Go toolchain that built the archive (`runtime.Version()`).
pub fn go_version() -> String {
    let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
    unsafe {
        ffi::gointerop_go_version(&mut out, &mut out_len);
        private::take_string(out, out_len)
    }
}

/// Runs Go's garbage collector (`runtime.GC()`), for tests that check what Go frees.
pub fn go_gc() {
    unsafe { ffi::gointerop_gc() }
}
