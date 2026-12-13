//! What the generated bindings call: not an API. The conventions of the exported functions are
//! those of go/gointerop.go.

use std::{any::Any, panic::AssertUnwindSafe};

pub use crate::time::{duration_from_go, duration_to_go, system_time_from_go, system_time_to_go};
use crate::{FromHandle, GoError, GoObject, Handle, ffi};

/// Prelude of the generated modules: names a Go identifier cannot shadow (Go exports none that
/// starts with `_`), so a Go type named `Option` or `String` breaks nothing.
pub mod prelude {
    pub use std::{
        boxed::Box as __Box,
        option::Option::{self as __Option, None as __None, Some as __Some},
        result::Result::{self as __Result, Err as __Err, Ok as __Ok},
        string::String as __String,
        time::{Duration as __Duration, SystemTime as __SystemTime},
        vec::Vec as __Vec,
    };

    pub use crate::{
        __private as __rt, Chan as __Chan, Context as __Context, FromHandle as __FromHandle,
        GoAny as __GoAny, GoError as __GoError, GoFuture as __GoFuture, GoObject as __GoObject,
        GoType as __GoType, Handle as __Handle, Receiver as __Receiver, RecvChan as __RecvChan,
        SendChan as __SendChan, Sender as __Sender, chan::ChanOps as __ChanOps,
    };
}

const STATUS_OK: i32 = 0;
const STATUS_ERROR: i32 = 1;
const STATUS_PANIC: i32 = 2;

/// The result of a Go function that returns an error.
#[inline]
pub fn status(status: i32, err: usize) -> Result<(), GoError> {
    match status {
        STATUS_OK => Ok(()),
        STATUS_ERROR => Err(unsafe { GoError::from_handle(handle(err)) }),
        _ => go_panic(status, err),
    }
}

/// The result of a Go function without an error: only a panic to check.
#[inline]
pub fn check(status: i32, err: usize) {
    if status != STATUS_OK {
        go_panic(status, err)
    }
}

#[cold]
fn go_panic(status: i32, err: usize) -> ! {
    let message = unsafe { Handle::from_raw(err) }
        .map(|h| unsafe { GoError::from_handle(h) }.message())
        .unwrap_or_default();
    if status == STATUS_PANIC {
        panic!("{message}");
    }
    panic!("unexpected status {status} of a Go function: {message}");
}

/// A handle Go made for Rust, which it never leaves 0 (a nil interface or pointer has one too).
///
/// # Safety
///
/// `raw` is a live handle that nothing else owns.
#[inline]
pub unsafe fn handle(raw: usize) -> Handle {
    match unsafe { Handle::from_raw(raw) } {
        Some(handle) => handle,
        None => panic!("Go returned no handle (nil) where a value was expected"),
    }
}

/// # Safety
///
/// `raw` is 0 or a live handle that nothing else owns.
#[inline]
pub unsafe fn handle_opt(raw: usize) -> Option<Handle> {
    unsafe { Handle::from_raw(raw) }
}

/// # Safety
///
/// `raw` is a live handle of a value of the Go type of `T`, which nothing else owns.
#[inline]
pub unsafe fn wrap<T: FromHandle>(raw: usize) -> T {
    unsafe { T::from_handle(handle(raw)) }
}

/// # Safety
///
/// `raw` is 0 or a live handle of a value of the Go type of `T`, which nothing else owns.
#[inline]
pub unsafe fn wrap_opt<T: FromHandle>(raw: usize) -> Option<T> {
    unsafe { Handle::from_raw(raw) }.map(|h| unsafe { T::from_handle(h) })
}

/// The handle of an optional value, 0 for `None` (nil).
#[inline]
pub fn opt_raw<T: GoObject + ?Sized>(value: Option<&T>) -> usize {
    value.map_or(0, |v| v.handle().raw())
}

/// The handles of `values`, still owned by them.
pub fn raw_handles<T: GoObject>(values: &[T]) -> Vec<usize> {
    values.iter().map(|v| v.handle().raw()).collect()
}

/// The addresses and lengths of the bytes of `values` (strings or byte slices), for Go to copy.
pub fn str_parts<S: AsRef<[u8]>>(values: &[S]) -> (Vec<*const u8>, Vec<usize>) {
    values
        .iter()
        .map(|s| {
            let s = s.as_ref();
            (s.as_ptr(), s.len())
        })
        .unzip()
}

/// Takes the C memory Go allocated: the bytes of a Go string (invalid UTF-8 is replaced).
///
/// # Safety
///
/// `p` is null or `n` bytes allocated by Go for Rust, used nowhere else.
pub unsafe fn take_string(p: *mut u8, n: usize) -> String {
    if p.is_null() {
        return String::new();
    }
    let s = String::from_utf8_lossy(unsafe { std::slice::from_raw_parts(p, n) }).into_owned();
    unsafe { ffi::gointerop_free(p) };
    s
}

/// # Safety
///
/// As [`take_string`].
pub unsafe fn take_bytes(p: *mut u8, n: usize) -> Vec<u8> {
    unsafe { take_vec(p, n) }
}

/// Takes the C memory of `n` elements Go allocated.
///
/// # Safety
///
/// `p` is null or `n` values of `T` allocated by Go for Rust, used nowhere else, and `T` has the
/// layout of the Go element type (numbers, bool, handles, `#[repr(transparent)]` newtypes).
pub unsafe fn take_vec<T: Copy>(p: *mut u8, n: usize) -> Vec<T> {
    if p.is_null() {
        return Vec::new();
    }
    let v = unsafe { std::slice::from_raw_parts(p.cast::<T>(), n) }.to_vec();
    unsafe { ffi::gointerop_free(p) };
    v
}

/// Takes the C memory of the `N` elements of a Go array.
///
/// # Safety
///
/// As [`take_vec`].
pub unsafe fn take_array<T: Copy, const N: usize>(p: *mut u8, n: usize) -> [T; N] {
    let v: Vec<T> = unsafe { take_vec(p, n) };
    match v.try_into() {
        Ok(array) => array,
        Err(v) => panic!("Go returned {} elements for an array of {N}", v.len()),
    }
}

/// Takes the strings of `gointerop.CStrings`.
///
/// # Safety
///
/// `data` and `lens` come from `gointerop.CStrings` for `n` strings, used nowhere else.
pub unsafe fn take_strings(data: *mut u8, lens: *mut u8, n: usize) -> Vec<String> {
    let lens: Vec<usize> = unsafe { take_vec(lens, n) };
    let mut out = Vec::with_capacity(n);
    let mut offset = 0;
    for len in lens {
        let bytes = unsafe { std::slice::from_raw_parts(data.add(offset), len) };
        out.push(String::from_utf8_lossy(bytes).into_owned());
        offset += len;
    }
    if !data.is_null() {
        unsafe { ffi::gointerop_free(data) };
    }
    out
}

/// Takes the byte slices of `gointerop.CByteSlices`.
///
/// # Safety
///
/// `data` and `lens` come from `gointerop.CByteSlices` for `n` slices, used nowhere else.
pub unsafe fn take_byte_slices(data: *mut u8, lens: *mut u8, n: usize) -> Vec<Vec<u8>> {
    let lens: Vec<usize> = unsafe { take_vec(lens, n) };
    let mut out = Vec::with_capacity(n);
    let mut offset = 0;
    for len in lens {
        out.push(unsafe { std::slice::from_raw_parts(data.add(offset), len) }.to_vec());
        offset += len;
    }
    if !data.is_null() {
        unsafe { ffi::gointerop_free(data) };
    }
    out
}

/// Takes `n` handles of values of the Go type of `T`.
///
/// # Safety
///
/// `p` is null or `n` live handles allocated by Go for Rust, which nothing else owns.
pub unsafe fn take_wrapped<T: FromHandle>(p: *mut u8, n: usize) -> Vec<T> {
    let raws: Vec<usize> = unsafe { take_vec(p, n) };
    raws.into_iter().map(|raw| unsafe { wrap(raw) }).collect()
}

/// A callback closure for Go: Go calls it through the `extern "C"` trampoline generated for its
/// signature, and drops it with [`drop_callback`] once its Go func is garbage collected.
pub fn callback_data<F>(f: F) -> usize {
    Box::into_raw(Box::new(f)) as usize
}

/// # Safety
///
/// `data` comes from [`callback_data::<F>`](callback_data) and is not dropped yet.
pub unsafe fn callback_ref<'a, F>(data: usize) -> &'a F {
    unsafe { &*(data as *const F) }
}

/// # Safety
///
/// `data` comes from [`callback_data::<F>`](callback_data); Go calls it once, when the func of the
/// callback is collected.
pub unsafe extern "C" fn drop_callback<F>(data: usize) {
    drop(unsafe { Box::from_raw(data as *mut F) });
}

/// Runs a Rust callback for Go: a panic is reported to the Go side (which panics in turn)
/// instead of unwinding into Go.
pub fn run_callback(sink: usize, f: impl FnOnce()) {
    if let Err(payload) = std::panic::catch_unwind(AssertUnwindSafe(f)) {
        let message = panic_message(payload.as_ref());
        unsafe { ffi::gointerop_sink_panic(sink, message.as_ptr(), message.len()) };
    }
}

fn panic_message(payload: &(dyn Any + Send)) -> String {
    if let Some(s) = payload.downcast_ref::<&str>() {
        (*s).to_owned()
    } else if let Some(s) = payload.downcast_ref::<String>() {
        s.clone()
    } else {
        "a Rust panic".to_owned()
    }
}

/// The error result of a Rust callback for Go, which takes the handle.
pub fn error_raw(result: Result<(), GoError>) -> usize {
    match result {
        Ok(()) => 0,
        Err(err) => err.into_raw(),
    }
}

/// The version of the Go module `path` linked into the archive, `""` if none.
pub fn module_version(path: &str) -> String {
    let (mut out, mut out_len) = (std::ptr::null_mut(), 0);
    unsafe {
        ffi::gointerop_module_version(path.as_ptr(), path.len(), &mut out, &mut out_len);
        take_string(out, out_len)
    }
}
