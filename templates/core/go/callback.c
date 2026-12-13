#include "callback.h"

void gointerop_call_drop(uintptr_t drop, uintptr_t data) {
    ((void (*)(uintptr_t))drop)(data);
}

void gointerop_call_wake(uintptr_t wake, uintptr_t data) {
    ((void (*)(uintptr_t))wake)(data);
}
