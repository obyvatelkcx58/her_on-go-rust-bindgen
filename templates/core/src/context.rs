use std::time::Duration;

use crate::{
    GoError, Handle, ffi,
    handle::{FromHandle, GoObject},
    time::duration_to_go,
};

/// A Go `context.Context`, for the Go functions that take one. A call blocks the calling thread
/// until Go returns: cancel its context (from another thread) or give it a timeout to end it
/// early.
///
/// ```no_run
/// use std::time::Duration;
///
/// use {{CORE_CRATE}}::Context;
///
/// let (ctx, cancel) = Context::with_timeout(&Context::background(), Duration::from_secs(5));
/// // some_binding::client.get(&ctx, ...)?;
/// cancel.cancel();
/// ```
#[derive(Clone)]
#[repr(transparent)]
pub struct Context(Handle);

impl Context {
    /// `context.Background()`.
    pub fn background() -> Self {
        let raw = unsafe { ffi::gointerop_context_background() };
        unsafe { Self::from_handle(handle(raw)) }
    }

    /// `context.WithCancel(parent)`.
    pub fn with_cancel(parent: &Context) -> (Context, CancelFunc) {
        let mut cancel = 0;
        let raw = unsafe { ffi::gointerop_context_with_cancel(parent.0.raw(), &mut cancel) };
        (Self(handle(raw)), CancelFunc(handle(cancel)))
    }

    /// `context.WithTimeout(parent, timeout)`.
    pub fn with_timeout(parent: &Context, timeout: Duration) -> (Context, CancelFunc) {
        let mut cancel = 0;
        let raw = unsafe {
            ffi::gointerop_context_with_timeout(
                parent.0.raw(),
                duration_to_go(timeout),
                &mut cancel,
            )
        };
        (Self(handle(raw)), CancelFunc(handle(cancel)))
    }

    /// `ctx.Err()`: `None` until the context is done.
    pub fn err(&self) -> Option<GoError> {
        let raw = unsafe { ffi::gointerop_context_err(self.0.raw()) };
        unsafe { Handle::from_raw(raw) }.map(|h| unsafe { GoError::from_handle(h) })
    }

    /// Waits up to `timeout` for the context to be done (`<-ctx.Done()`); whether it is.
    pub fn wait(&self, timeout: Duration) -> bool {
        unsafe { ffi::gointerop_context_wait(self.0.raw(), duration_to_go(timeout)) != 0 }
    }
}

impl Default for Context {
    fn default() -> Self {
        Self::background()
    }
}

impl GoObject for Context {
    fn handle(&self) -> &Handle {
        &self.0
    }
}

impl FromHandle for Context {
    unsafe fn from_handle(handle: Handle) -> Self {
        Self(handle)
    }
}

impl std::fmt::Debug for Context {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "Context({})", self.0.go_debug())
    }
}

/// The `context.CancelFunc` of [`Context::with_cancel`] and [`Context::with_timeout`]. Dropping
/// it does not cancel the context.
#[derive(Clone)]
pub struct CancelFunc(Handle);

impl CancelFunc {
    /// Cancels the context and the contexts derived from it.
    pub fn cancel(&self) {
        unsafe { ffi::gointerop_context_cancel(self.0.raw()) }
    }
}

impl std::fmt::Debug for CancelFunc {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.write_str("CancelFunc")
    }
}

fn handle(raw: usize) -> Handle {
    unsafe { Handle::from_raw(raw) }.expect("package context returns a handle")
}
