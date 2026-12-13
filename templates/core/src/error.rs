use std::fmt;

use crate::{
    Handle, ffi,
    handle::{FromHandle, GoObject},
    private::take_string,
};

/// A Go `error`: what a Go function returned, as the `Err` of its Rust function.
///
/// The sentinel errors of a package (`ErrNotRegistered`, ...) are generated as functions; match
/// them with [`GoError::is`], Go's `errors.Is`. A generated type of a Go error type converts
/// into a `GoError` (`From`), and back with its `from_error` (Go's `errors.As`).
#[derive(Clone)]
#[repr(transparent)]
pub struct GoError(Handle);

impl GoError {
    /// `errors.New(message)`: what a Rust callback returns to Go as its error.
    pub fn new(message: &str) -> Self {
        let raw = unsafe { ffi::gointerop_error_new(message.as_ptr(), message.len()) };
        unsafe { Self::from_handle(Handle::from_raw(raw).expect("errors.New returns an error")) }
    }

    /// `err.Error()`.
    pub fn message(&self) -> String {
        let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
        unsafe {
            ffi::gointerop_error_message(self.0.raw(), &mut out, &mut out_len);
            take_string(out, out_len)
        }
    }

    /// `errors.Is(err, target)`.
    pub fn is(&self, target: &GoError) -> bool {
        unsafe { ffi::gointerop_error_is(self.0.raw(), target.0.raw()) != 0 }
    }

    /// `errors.Unwrap(err)`: the error this one wraps, if any.
    pub fn wrapped(&self) -> Option<GoError> {
        let raw = unsafe { ffi::gointerop_error_unwrap(self.0.raw()) };
        unsafe { Handle::from_raw(raw) }.map(Self)
    }

    /// Whether this is the error of a Go panic, which the generated functions turn into a Rust
    /// panic instead of returning it.
    pub fn is_panic(&self) -> bool {
        unsafe { ffi::gointerop_error_is_panic(self.0.raw()) != 0 }
    }

    /// Gives up ownership of the handle, for Go: the generated code returns errors this way.
    pub fn into_raw(self) -> usize {
        self.0.into_raw()
    }
}

impl GoObject for GoError {
    fn handle(&self) -> &Handle {
        &self.0
    }
}

impl FromHandle for GoError {
    unsafe fn from_handle(handle: Handle) -> Self {
        Self(handle)
    }
}

impl fmt::Display for GoError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(&self.message())
    }
}

impl fmt::Debug for GoError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "GoError({} {:?})", self.0.go_type(), self.message())
    }
}

impl std::error::Error for GoError {}

impl From<&str> for GoError {
    fn from(message: &str) -> Self {
        Self::new(message)
    }
}

impl From<String> for GoError {
    fn from(message: String) -> Self {
        Self::new(&message)
    }
}
