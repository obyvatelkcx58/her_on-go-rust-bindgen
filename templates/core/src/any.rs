use std::fmt;

use crate::{
    Handle, ffi,
    handle::{FromHandle, GoObject, GoType},
    private::{take_bytes, take_string},
};

/// A Go `any` (`interface{}`): convert it into the generated type of its dynamic Go type with
/// [`GoAny::downcast`], or read a basic Go value with `as_*`.
#[derive(Clone)]
#[repr(transparent)]
pub struct GoAny(Handle);

impl GoAny {
    /// A second handle of the Go value of `value`, as `any`.
    pub fn of(value: &dyn GoObject) -> Self {
        Self(value.handle().clone())
    }

    /// A Go `string`.
    pub fn string(value: &str) -> Self {
        Self::new(unsafe { ffi::gointerop_any_string(value.as_ptr(), value.len()) })
    }

    /// A Go `[]byte`.
    pub fn bytes(value: &[u8]) -> Self {
        Self::new(unsafe { ffi::gointerop_any_bytes(value.as_ptr(), value.len()) })
    }

    /// A Go `int64`.
    pub fn int64(value: i64) -> Self {
        Self::new(unsafe { ffi::gointerop_any_int64(value) })
    }

    /// A Go `uint64`.
    pub fn uint64(value: u64) -> Self {
        Self::new(unsafe { ffi::gointerop_any_uint64(value) })
    }

    /// A Go `float64`.
    pub fn float64(value: f64) -> Self {
        Self::new(unsafe { ffi::gointerop_any_float64(value) })
    }

    /// A Go `bool`.
    pub fn bool(value: bool) -> Self {
        Self::new(unsafe { ffi::gointerop_any_bool(value.into()) })
    }

    fn new(raw: usize) -> Self {
        Self(unsafe { Handle::from_raw(raw) }.expect("a value of any has a handle"))
    }

    /// The value as the generated type `T`, if its Go type is (or implements) the one of `T`.
    pub fn downcast<T: GoType>(&self) -> Option<T> {
        T::from_any(self)
    }

    /// The Go type of the value (`%T`), `<nil>` for nil.
    pub fn go_type(&self) -> String {
        self.0.go_type()
    }

    pub fn is_nil(&self) -> bool {
        self.go_type() == "<nil>"
    }

    /// The value, if it is a Go `string`.
    pub fn as_string(&self) -> Option<String> {
        let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
        let ok = unsafe { ffi::gointerop_any_as_string(self.0.raw(), &mut out, &mut out_len) };
        (ok != 0).then(|| unsafe { take_string(out, out_len) })
    }

    /// The value, if it is a Go `[]byte`.
    pub fn as_bytes(&self) -> Option<Vec<u8>> {
        let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
        let ok = unsafe { ffi::gointerop_any_as_bytes(self.0.raw(), &mut out, &mut out_len) };
        (ok != 0).then(|| unsafe { take_bytes(out, out_len) })
    }

    /// The value, if it is a Go integer that fits an `i64` (the named integer types of Go
    /// packages are not: downcast them).
    pub fn as_i64(&self) -> Option<i64> {
        let mut out = 0;
        let ok = unsafe { ffi::gointerop_any_as_int64(self.0.raw(), &mut out) };
        (ok != 0).then_some(out)
    }

    /// The value, if it is a Go `float32` or `float64`.
    pub fn as_f64(&self) -> Option<f64> {
        let mut out = 0.0;
        let ok = unsafe { ffi::gointerop_any_as_float64(self.0.raw(), &mut out) };
        (ok != 0).then_some(out)
    }

    /// The value, if it is a Go `bool`.
    pub fn as_bool(&self) -> Option<bool> {
        let mut out = 0;
        let ok = unsafe { ffi::gointerop_any_as_bool(self.0.raw(), &mut out) };
        (ok != 0).then_some(out != 0)
    }
}

impl GoObject for GoAny {
    fn handle(&self) -> &Handle {
        &self.0
    }
}

impl FromHandle for GoAny {
    unsafe fn from_handle(handle: Handle) -> Self {
        Self(handle)
    }
}

impl fmt::Debug for GoAny {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "GoAny({} {})", self.0.go_type(), self.0.go_debug())
    }
}
