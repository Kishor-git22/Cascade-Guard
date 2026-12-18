//! Fuzzes `redact` with arbitrary UTF-8: it must never panic, and the entities it returns must
//! be in bounds, on char boundaries, sorted and non-overlapping.
#![no_main]

use cascadeguard_redact::redact;
use libfuzzer_sys::fuzz_target;

fuzz_target!(|data: &[u8]| {
    let Ok(text) = std::str::from_utf8(data) else {
        return;
    };
    let (out, entities) = redact(text);
    let mut last_end = 0;
    for e in &entities {
        assert!(e.start < e.end && e.end <= text.len());
        assert!(text.is_char_boundary(e.start) && text.is_char_boundary(e.end));
        assert!(e.start >= last_end, "entities overlap or are unsorted");
        last_end = e.end;
    }
    if entities.is_empty() {
        assert_eq!(out, text);
    }
});
