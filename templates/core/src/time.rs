//! Go's `time.Duration` is a [`Duration`] and `time.Time` a [`SystemTime`] in the bindings.

use std::time::{Duration, SystemTime, UNIX_EPOCH};

/// Seconds from 0001-01-01 (the zero `time.Time` of Go) to the Unix epoch.
const GO_ZERO_TIME_UNIX_SECONDS: u64 = 62_135_596_800;

/// The zero `time.Time{}` of Go (0001-01-01 00:00:00 UTC), which many Go APIs take as "not set".
pub fn go_zero_time() -> SystemTime {
    UNIX_EPOCH - Duration::from_secs(GO_ZERO_TIME_UNIX_SECONDS)
}

/// A `time.Duration` in nanoseconds; saturates at the 292 years Go can hold.
pub fn duration_to_go(duration: Duration) -> i64 {
    i64::try_from(duration.as_nanos()).unwrap_or(i64::MAX)
}

/// A `time.Duration` from Go; a negative one is [`Duration::ZERO`].
pub fn duration_from_go(ns: i64) -> Duration {
    u64::try_from(ns).map_or(Duration::ZERO, Duration::from_nanos)
}

/// The seconds and nanoseconds since the Unix epoch of `time`, for `time.Unix` in Go.
pub fn system_time_to_go(time: SystemTime) -> (i64, i32) {
    match time.duration_since(UNIX_EPOCH) {
        Ok(after) => (saturate(after.as_secs()), after.subsec_nanos() as i32),
        Err(err) => {
            let before = err.duration();
            let (mut sec, mut nsec) =
                (-saturate(before.as_secs()), -(before.subsec_nanos() as i32));
            if nsec < 0 {
                sec -= 1;
                nsec += 1_000_000_000;
            }
            (sec, nsec)
        }
    }
}

/// The time of Go's `t.Unix()` and `t.Nanosecond()`.
pub fn system_time_from_go(sec: i64, nsec: i32) -> SystemTime {
    let base = if sec >= 0 {
        UNIX_EPOCH + Duration::from_secs(sec.unsigned_abs())
    } else {
        UNIX_EPOCH - Duration::from_secs(sec.unsigned_abs())
    };
    base + Duration::from_nanos(nsec.max(0) as u64)
}

fn saturate(secs: u64) -> i64 {
    i64::try_from(secs).unwrap_or(i64::MAX)
}
