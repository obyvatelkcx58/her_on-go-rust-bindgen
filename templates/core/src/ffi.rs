//! The exports of the Go runtime (go/), linked from the Go archive the umbrella crate builds.
//! go/gointerop.go describes their status, out-parameters and memory ownership.

unsafe extern "C" {
    pub fn gointerop_free(p: *mut u8);
    pub fn gointerop_handle_delete(h: usize);
    pub fn gointerop_handle_clone(h: usize) -> usize;
    pub fn gointerop_handles_live() -> i64;
    pub fn gointerop_handle_format(h: usize, verb: i32, out: *mut *mut u8, out_len: *mut usize);
    pub fn gointerop_error_new(p: *const u8, n: usize) -> usize;
    pub fn gointerop_error_message(h: usize, out: *mut *mut u8, out_len: *mut usize);
    pub fn gointerop_error_is(h: usize, target: usize) -> u8;
    pub fn gointerop_error_unwrap(h: usize) -> usize;
    pub fn gointerop_error_is_panic(h: usize) -> u8;
    pub fn gointerop_sink_panic(h: usize, p: *const u8, n: usize);
    pub fn gointerop_context_background() -> usize;
    pub fn gointerop_context_with_cancel(parent: usize, cancel: *mut usize) -> usize;
    pub fn gointerop_context_with_timeout(parent: usize, ns: i64, cancel: *mut usize) -> usize;
    pub fn gointerop_context_cancel(cancel: usize);
    pub fn gointerop_context_err(h: usize) -> usize;
    pub fn gointerop_context_wait(h: usize, ns: i64) -> u8;
    pub fn gointerop_any_string(p: *const u8, n: usize) -> usize;
    pub fn gointerop_any_bytes(p: *const u8, n: usize) -> usize;
    pub fn gointerop_any_int64(v: i64) -> usize;
    pub fn gointerop_any_uint64(v: u64) -> usize;
    pub fn gointerop_any_float64(v: f64) -> usize;
    pub fn gointerop_any_bool(v: u8) -> usize;
    pub fn gointerop_any_as_string(h: usize, out: *mut *mut u8, out_len: *mut usize) -> u8;
    pub fn gointerop_any_as_bytes(h: usize, out: *mut *mut u8, out_len: *mut usize) -> u8;
    pub fn gointerop_any_as_int64(h: usize, out: *mut i64) -> u8;
    pub fn gointerop_any_as_float64(h: usize, out: *mut f64) -> u8;
    pub fn gointerop_any_as_bool(h: usize, out: *mut u8) -> u8;
    pub fn gointerop_go_version(out: *mut *mut u8, out_len: *mut usize);
    pub fn gointerop_module_version(p: *const u8, n: usize, out: *mut *mut u8, out_len: *mut usize);
    pub fn gointerop_gc();
    pub fn gointerop_op_cancel(op: usize);
    pub fn gointerop_send_state(op: usize) -> i32;
}
