//! Futures that a goroutine completes: the `_async` variants of the generated functions that take
//! a `context.Context` return a [`GoFuture`], [`Receiver::recv_async`](crate::Receiver::recv_async)
//! and [`Sender::send_async`](crate::Sender::send_async) theirs. They need no particular executor:
//! the goroutine wakes the [`Waker`] of the task once it is done.

use std::{
    fmt,
    future::Future,
    pin::Pin,
    sync::{
        Arc, Mutex, PoisonError,
        atomic::{AtomicBool, Ordering},
    },
    task::{Context as TaskContext, Poll, Waker},
};

use crate::{Handle, ffi, private};

/// What a goroutine and the future it completes share: whether it is done, and the waker of the
/// task that polled last.
#[derive(Default)]
pub(crate) struct Wake {
    done: AtomicBool,
    waker: Mutex<Option<Waker>>,
}

impl Wake {
    /// The C function and the data the goroutine calls once done: a reference to `self`, which
    /// [`wake`] takes back.
    pub(crate) fn for_go(self: &Arc<Self>) -> (usize, usize) {
        let data = Arc::into_raw(Arc::clone(self)) as usize;
        (wake as *const () as usize, data)
    }

    /// Takes back the reference of [`Wake::for_go`] that a goroutine never got (Go failed to
    /// start it).
    ///
    /// # Safety
    ///
    /// `data` comes from [`Wake::for_go`], and Go does not call [`wake`] with it.
    pub(crate) unsafe fn forget_go(data: usize) {
        drop(unsafe { Arc::from_raw(data as *const Wake) });
    }

    /// Sets the waker of the task that polls.
    pub(crate) fn set_waker(&self, waker: &Waker) {
        let mut current = self.waker.lock().unwrap_or_else(PoisonError::into_inner);
        if !current.as_ref().is_some_and(|w| w.will_wake(waker)) {
            *current = Some(waker.clone());
        }
    }

    /// Whether the goroutine is done, after the waker of the task is set: a goroutine done after
    /// the check wakes the task.
    pub(crate) fn poll_done(&self, waker: &Waker) -> bool {
        self.set_waker(waker);
        self.is_done()
    }

    pub(crate) fn is_done(&self) -> bool {
        self.done.load(Ordering::Acquire)
    }

    /// Drops the waker: the future is gone, its task no longer waits.
    pub(crate) fn clear(&self) {
        self.waker
            .lock()
            .unwrap_or_else(PoisonError::into_inner)
            .take();
    }
}

/// Called by the goroutine of a future once it is done (or cancelled), on a thread of Go: `data`
/// is the reference of [`Wake::for_go`].
extern "C" fn wake(data: usize) {
    let wake = unsafe { Arc::from_raw(data as *const Wake) };
    wake.done.store(true, Ordering::Release);
    let waker = wake
        .waker
        .lock()
        .unwrap_or_else(PoisonError::into_inner)
        .take();
    if let Some(waker) = waker {
        waker.wake();
    }
}

/// A Go call running in a goroutine: the `_async` variant of a generated function that takes a
/// `context.Context`. Its output is what the function returns, a `Result` for a Go function that
/// returns an error.
///
/// Go copies the arguments before the variant returns, so the future borrows nothing and is
/// `Send + 'static`; the results stay in Go until the future is polled after the goroutine is
/// done. Go calls the function with a context derived from the one given: dropping the future
/// before it is ready cancels it, and the Go function ends as soon as it sees that (its results
/// are dropped). A Go panic in the call is a Rust panic in [`Future::poll`].
#[must_use = "a GoFuture does nothing unless polled; dropping it cancels the Go call"]
pub struct GoFuture<T> {
    op: Option<Handle>,
    wake: Arc<Wake>,
    take: fn(usize) -> T,
}

impl<T> GoFuture<T> {
    /// Starts a Go call, for the generated `_async` functions: `start(wake, data, op, err)` calls
    /// its start export, which returns the status and sets the handle of the operation (or of the
    /// error of a panic); `take(op)` calls its take export once the goroutine is done, and converts
    /// the results.
    ///
    /// # Safety
    ///
    /// `start` calls a start export of the bindings, which calls `wake` with `data` once (from the
    /// goroutine it starts) if and only if it returns the status 0; `take` is the take export of
    /// the same function.
    #[doc(hidden)]
    pub unsafe fn __start(
        start: impl FnOnce(usize, usize, &mut usize, &mut usize) -> i32,
        take: fn(usize) -> T,
    ) -> Self {
        let wake = Arc::new(Wake::default());
        let (wake_fn, data) = wake.for_go();
        let (mut op, mut err) = (0, 0);
        let status = start(wake_fn, data, &mut op, &mut err);
        if status != 0 {
            // The export panicked before it started the goroutine.
            unsafe { Wake::forget_go(data) };
            private::check(status, err);
        }
        Self {
            op: Some(unsafe { private::handle(op) }),
            wake,
            take,
        }
    }
}

impl<T> Future for GoFuture<T> {
    type Output = T;

    fn poll(self: Pin<&mut Self>, cx: &mut TaskContext<'_>) -> Poll<T> {
        let this = self.get_mut();
        if !this.wake.poll_done(cx.waker()) {
            return Poll::Pending;
        }
        let op = this.op.take().expect("GoFuture polled after it was ready");
        Poll::Ready((this.take)(op.raw()))
    }
}

impl<T> Drop for GoFuture<T> {
    fn drop(&mut self) {
        if let Some(op) = self.op.take()
            && !self.wake.is_done()
        {
            self.wake.clear();
            unsafe { ffi::gointerop_op_cancel(op.raw()) }
        }
    }
}

impl<T> fmt::Debug for GoFuture<T> {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.debug_struct("GoFuture")
            .field("done", &self.wake.is_done())
            .finish_non_exhaustive()
    }
}
