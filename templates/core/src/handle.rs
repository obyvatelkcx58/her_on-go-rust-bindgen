use std::{fmt, num::NonZeroUsize};

use crate::{ffi, private::take_string};

/// A Go value held by Rust: a `runtime/cgo.Handle` of it. Dropping the handle lets Go's garbage
/// collector free the value once Go itself no longer refers to it.
///
/// Cloning makes a second handle of the same value, not a copy of it: for a pointer, such as
/// the `*T` behind every generated struct type, both see the changes made through either.
#[repr(transparent)]
pub struct Handle(NonZeroUsize);

impl Handle {
    /// Takes ownership of a handle made by Go; `None` for 0, Go's nil.
    ///
    /// # Safety
    ///
    /// `raw` is 0 or a live handle that nothing else owns.
    pub unsafe fn from_raw(raw: usize) -> Option<Self> {
        NonZeroUsize::new(raw).map(Self)
    }

    /// The handle as Go sees it, still owned by `self`.
    pub fn raw(&self) -> usize {
        self.0.get()
    }

    /// Gives up ownership: the caller (Go) deletes the handle.
    pub fn into_raw(self) -> usize {
        let raw = self.raw();
        std::mem::forget(self);
        raw
    }

    /// `fmt.Sprintf(format, value)` in Go for the verbs of `gointerop_handle_format`.
    pub(crate) fn format(&self, verb: i32) -> String {
        let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
        unsafe {
            ffi::gointerop_handle_format(self.raw(), verb, &mut out, &mut out_len);
            take_string(out, out_len)
        }
    }

    /// The Go type of the value (`%T`), such as `*http.Request`.
    pub fn go_type(&self) -> String {
        self.format(2)
    }

    /// The Go value with its field names (`%+v`).
    pub fn go_debug(&self) -> String {
        self.format(1)
    }
}

impl Clone for Handle {
    fn clone(&self) -> Self {
        let raw = unsafe { ffi::gointerop_handle_clone(self.raw()) };
        unsafe { Self::from_raw(raw) }.expect("gointerop_handle_clone returns a handle")
    }
}

impl Drop for Handle {
    fn drop(&mut self) {
        unsafe { ffi::gointerop_handle_delete(self.raw()) }
    }
}

impl fmt::Debug for Handle {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "Handle({} {})", self.go_type(), self.go_debug())
    }
}

/// A Rust type that holds a Go value: every generated type, [`GoError`](crate::GoError),
/// [`Context`](crate::Context) and [`GoAny`](crate::GoAny). A parameter of a Go interface type,
/// such as `any`, takes any of them as `&dyn GoObject`.
pub trait GoObject {
    fn handle(&self) -> &Handle;
}

/// Wraps a handle into its Rust type: used by the generated code.
pub trait FromHandle: Sized {
    /// # Safety
    ///
    /// The value of `handle` has the Go type `Self` stands for.
    unsafe fn from_handle(handle: Handle) -> Self;
}

/// A generated type of a Go type, which a [`GoAny`](crate::GoAny) can be converted into.
pub trait GoType: GoObject + FromHandle {
    /// The Go type, as `%T` prints it.
    const GO_TYPE: &'static str;

    /// The value of `value` as `Self`, if its Go type is (or, for an interface, implements) the
    /// one of `Self`: a Go type assertion.
    fn from_any(value: &dyn GoObject) -> Option<Self>;
}

/// Number of handles Go has made for Rust and Rust has not deleted yet: for leak tests.
pub fn live_handles() -> i64 {
    unsafe { ffi::gointerop_handles_live() }
}
