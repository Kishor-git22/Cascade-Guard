use cascadeguard_redact::{luhn_valid, redact, verhoeff_valid};
use std::time::{Duration, Instant};

use proptest::prelude::*;

fn luhn_complete(body: &str) -> String {
    (0..10)
        .map(|d| format!("{body}{d}"))
        .find(|s| luhn_valid(s))
        .unwrap_or_default()
}

/// Writes ASCII digits in Devanagari (U+0966..U+096F); other characters are kept.
fn devanagari(text: &str) -> String {
    text.chars()
        .map(|c| {
            c.to_digit(10)
                .and_then(|d| char::from_u32(0x0966 + d))
                .unwrap_or(c)
        })
        .collect()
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
            prop_assert!(text.is_char_boundary(e.start) && text.is_char_boundary(e.end));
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

/// The fastest of three runs, so a busy CI runner does not fail the timing checks below.
fn fastest(run: impl Fn() -> Duration) -> Duration {
    (0..3).map(|_| run()).min().unwrap_or_default()
}

#[test]
fn many_matches_run_in_linear_time() {
    let time = |n: usize| {
        let text = "a@b ".repeat(n);
        fastest(|| {
            let start = Instant::now();
            let (_, entities) = redact(&text);
            assert_eq!(entities.len(), n);
            start.elapsed()
        })
    };
    let small = time(50_000);
    let large = time(200_000);
    // Quadratic overlap checks made 4x the input cost ~16x the time.
    assert!(
        large < small * 8 + Duration::from_millis(50),
        "{small:?} -> {large:?}"
    );
}

#[test]
fn keyword_secrets_and_indic_digits_run_in_linear_time() {
    let time = |n: usize| {
        let text = "otp hai ४८२९१३ a/c 123456789012 ".repeat(n);
        fastest(|| {
            let start = Instant::now();
            let (_, entities) = redact(&text);
            assert_eq!(entities.len(), 2 * n);
            start.elapsed()
        })
    };
    let small = time(20_000);
    let large = time(80_000);
    assert!(
        large < small * 8 + Duration::from_millis(50),
        "{small:?} -> {large:?}"
    );
}

/// A token of a generated support message: a word, an amount, an order number, or an
/// identifier. Valid identifiers are returned in `secrets` so the test can check they are gone.
fn token() -> impl Strategy<Value = (String, Option<String>)> {
    prop_oneof![
        "[a-z]{1,8}".prop_map(|w| (w, None)),
        prop::sample::select(vec!["मेरा", "कार्ड", "खो", "गया", "kripya", "jaldi", "block"])
            .prop_map(|w| (w.to_owned(), None)),
        "[0-9]{1,6}(\\.[0-9]{2})?".prop_map(|a| (format!("₹{a}"), None)),
        "ORD-20[0-9]{2}-[0-9]{6}".prop_map(|o| (o, None)),
        (
            "[3-6][0-9]{11,17}",
            prop::sample::select(vec!["", " ", "-"])
        )
            .prop_map(|(body, sep)| {
                let card = luhn_complete(&body);
                let shown = card
                    .as_bytes()
                    .chunks(4)
                    .map(|c| String::from_utf8_lossy(c).into_owned())
                    .collect::<Vec<_>>()
                    .join(sep);
                (shown.clone(), Some(shown))
            }),
        ("[2-9][0-9]{10}", any::<bool>()).prop_map(|(body, spaced)| {
            let id = verhoeff_complete(&body);
            let shown = if spaced {
                format!("{} {} {}", &id[0..4], &id[4..8], &id[8..12])
            } else {
                id
            };
            (shown.clone(), Some(shown))
        }),
        ("[A-Za-z]{5}[0-9]{4}[A-Za-z]").prop_map(|p| (p.clone(), Some(p))),
        // A card written in Devanagari digits.
        "[3-6][0-9]{11,17}".prop_map(|body| {
            let card = devanagari(&luhn_complete(&body));
            (card.clone(), Some(card))
        }),
        // A secret after its keyword; 7-8 digits so it cannot collide with other tokens.
        (
            prop::sample::select(vec![
                "otp",
                "OTP is",
                "cvv",
                "mpin",
                "verification code hai"
            ]),
            "[0-9]{7,8}",
        )
            .prop_map(|(k, v)| (format!("{k} {v}"), Some(v))),
        // An account number after its keyword.
        "[0-9]{13,18}".prop_map(|n| (format!("a/c {n}"), Some(n))),
    ]
}

proptest! {
    /// Identifiers placed at word boundaries in a mixed message never survive redaction.
    /// (A card glued to a letter or a decimal part is a documented limit; see the threat model.)
    #[test]
    fn no_valid_identifier_survives_in_a_message(tokens in prop::collection::vec(token(), 1..12)) {
        let text = tokens.iter().map(|(t, _)| t.as_str()).collect::<Vec<_>>().join(" ");
        let (out, _) = redact(&text);
        for secret in tokens.iter().filter_map(|(_, s)| s.as_ref()) {
            prop_assert!(!out.contains(secret.as_str()), "{secret:?} survived in {out:?}");
        }
        prop_assert_eq!(redact(&out).0, out.clone());
    }

    /// Writing the same message in Devanagari digits gives the same redaction.
    #[test]
    fn indic_digits_redact_like_ascii(tokens in prop::collection::vec(token(), 1..8)) {
        let text = tokens.iter().map(|(t, _)| t.as_str()).collect::<Vec<_>>().join(" ");
        let ascii = redact(&text);
        let indic = redact(&devanagari(&text));
        let kinds = |v: &[cascadeguard_redact::Entity]| v.iter().map(|e| e.kind).collect::<Vec<_>>();
        prop_assert_eq!(kinds(&ascii.1), kinds(&indic.1));
        prop_assert_eq!(devanagari(&ascii.0), devanagari(&indic.0));
    }

    /// Text with no digits and no `@` cannot hold any identifier, so it is unchanged.
    #[test]
    fn text_without_identifiers_is_unchanged(text in "[a-zA-Zअ-ह .,!?\\-]{0,200}") {
        prop_assert_eq!(redact(&text).0, text.clone());
    }
}
