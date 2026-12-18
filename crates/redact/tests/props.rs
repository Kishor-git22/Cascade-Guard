use cascadeguard_redact::{luhn_valid, redact, verhoeff_valid};
use std::time::{Duration, Instant};

use proptest::prelude::*;

fn luhn_complete(body: &str) -> String {
    (0..10)
        .map(|d| format!("{body}{d}"))
        .find(|s| luhn_valid(s))
        .unwrap_or_default()
}

fn verhoeff_complete(body: &str) -> String {
    (0..10)
        .map(|d| format!("{body}{d}"))
        .find(|s| verhoeff_valid(s))
        .unwrap_or_default()
}

proptest! {
    #[test]
    fn never_panics(text in ".{0,200}") {
        let (out, entities) = redact(&text);
        for e in &entities {
            prop_assert!(e.start < e.end && e.end <= text.len());
        }
        prop_assert!(entities.is_empty() || out != text);
    }

    #[test]
    fn redaction_is_idempotent(text in "[ a-zA-Z0-9@.+\\-]{0,120}") {
        let once = redact(&text).0;
        prop_assert_eq!(redact(&once).0, once.clone());
    }

    #[test]
    fn luhn_valid_cards_are_always_removed(body in "[3-6][0-9]{11,17}") {
        let card = luhn_complete(&body);
        let (out, _) = redact(&format!("my card {card} pls"));
        prop_assert!(!out.contains(&card));
        prop_assert!(out.contains("<CARD>"));
    }

    #[test]
    fn verhoeff_valid_aadhaar_is_always_removed(body in "[2-9][0-9]{10}") {
        let id = verhoeff_complete(&body);
        let (out, _) = redact(&format!("id {id} ok"));
        prop_assert!(!out.contains(&id));
    }
}

proptest! {
    #[test]
    fn valid_card_followed_by_any_text_is_removed(
        body in "[3-6][0-9]{11,17}",
        tail in "[ a-z0-9.,]{0,30}",
    ) {
        let card = luhn_complete(&body);
        let (out, _) = redact(&format!("card {card} {tail}"));
        prop_assert!(!out.contains(&card));
    }
}

#[test]
fn many_matches_run_in_linear_time() {
    let time = |n: usize| {
        let text = "a@b ".repeat(n);
        let start = Instant::now();
        let (_, entities) = redact(&text);
        assert_eq!(entities.len(), n);
        start.elapsed()
    };
    let small = time(50_000);
    let large = time(200_000);
    // Quadratic overlap checks made 4x the input cost ~16x the time.
    assert!(
        large < small * 8 + Duration::from_millis(50),
        "{small:?} -> {large:?}"
    );
}
