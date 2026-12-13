#ifndef GOINTEROP_CALLBACK_H
#define GOINTEROP_CALLBACK_H

#include <stdint.h>

// Calls the drop function of a Rust callback (__rt::drop_callback) with its data.
void gointerop_call_drop(uintptr_t drop, uintptr_t data);

// Calls the waker of a Rust future (future.rs of the core crate) with its data, once the
// goroutine of the future is done.
void gointerop_call_wake(uintptr_t wake, uintptr_t data);

#endif
