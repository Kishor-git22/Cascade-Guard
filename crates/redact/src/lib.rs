//! Redacts PAN, Aadhaar, card, UPI and phone identifiers before any model or log sees them.
//!
//! Patterns follow `docs/design.md` §7. Card and Aadhaar candidates must pass their
//! checksums (Luhn, Verhoeff) so order numbers and amounts are left alone. An [`Entity`]
//! records only the kind and byte range, never the raw value.

use std::collections::BTreeMap;
use std::sync::LazyLock;

use regex::Regex;

/// The kind of identifier that was redacted.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash)]
pub enum EntityKind {
    Pan,
    Aadhaar,
    Card,
    Upi,
    Phone,
}

impl EntityKind {
    /// The placeholder written in place of the identifier.
    #[must_use]
    pub const fn placeholder(self) -> &'static str {
        match self {
            Self::Pan => "<PAN>",
            Self::Aadhaar => "<AADHAAR>",
            Self::Card => "<CARD>",
            Self::Upi => "<UPI>",
            Self::Phone => "<PHONE>",
        }
    }
}

/// One redacted identifier: its kind and byte range in the input text.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Entity {
    pub kind: EntityKind,
    pub start: usize,
    pub end: usize,
}

/// Text returned when a pattern cannot be built. Fails closed: nothing is passed through.
pub const REDACTED_ALL: &str = "<REDACTED>";

const MIN_CARD_DIGITS: usize = 13;
const MAX_CARD_DIGITS: usize = 19;
const AADHAAR_DIGITS: usize = 12;

struct Patterns {
    digit_run: Regex,
    pan: Regex,
    upi: Regex,
    phone: Regex,
}

// ASCII `[0-9]` only: `\d` would also match Devanagari and full-width digits, which the
// checksums below do not read.
static PATTERNS: LazyLock<Option<Patterns>> = LazyLock::new(|| {
    Some(Patterns {
        digit_run: Regex::new(r"[0-9]+(?:[ \-][0-9]+)*").ok()?,
        pan: Regex::new(r"[A-Za-z]{5}[0-9]{4}[A-Za-z]").ok()?,
        upi: Regex::new(r"[\w.\-]+@[A-Za-z][A-Za-z0-9]*").ok()?,
        phone: Regex::new(r"(?:\+91[\s\-]?)?[6-9][0-9]{4}[ \-]?[0-9]{5}").ok()?,
    })
});

/// Replaces identifiers in `text` with placeholders and returns the entities found.
///
/// Entities are sorted by `start` and never overlap. Where candidates overlap, the
/// winner is chosen by kind (card, Aadhaar, PAN, UPI, phone), then by length.
#[must_use]
pub fn redact(text: &str) -> (String, Vec<Entity>) {
    let Some(patterns) = PATTERNS.as_ref() else {
        return (REDACTED_ALL.to_owned(), Vec::new());
    };

    let mut candidates: Vec<Entity> = Vec::new();
    for m in patterns.digit_run.find_iter(text) {
        checked_numbers(text, m.start(), m.end(), &mut candidates);
    }
    for (re, kind, isolated) in [
        (&patterns.pan, EntityKind::Pan, true),
        (&patterns.upi, EntityKind::Upi, false),
        (&patterns.phone, EntityKind::Phone, true),
    ] {
        for m in re.find_iter(text) {
            if !isolated || is_isolated(text, m.start(), m.end()) {
                candidates.push(Entity {
                    kind,
                    start: m.start(),
                    end: m.end(),
                });
            }
        }
    }

    candidates.sort_by_key(|e| (rank(e.kind), std::cmp::Reverse(e.end - e.start), e.start));
    // start -> entity; kept non-overlapping, so only the nearest earlier entry can clash.
    let mut accepted: BTreeMap<usize, Entity> = BTreeMap::new();
    for c in candidates {
        let clash = accepted
            .range(..c.end)
            .next_back()
            .is_some_and(|(_, e)| e.end > c.start);
        if !clash {
            accepted.insert(c.start, c);
        }
    }

    let found: Vec<Entity> = accepted.into_values().collect();
    let mut out = String::with_capacity(text.len());
    let mut last = 0;
    for e in &found {
        out.push_str(&text[last..e.start]);
        out.push_str(e.kind.placeholder());
        last = e.end;
    }
    out.push_str(&text[last..]);
    (out, found)
}

const fn rank(kind: EntityKind) -> u8 {
    match kind {
        EntityKind::Card => 0,
        EntityKind::Aadhaar => 1,
        EntityKind::Pan => 2,
        EntityKind::Upi => 3,
        EntityKind::Phone => 4,
    }
}

/// True when the span is not glued to a letter or digit, and not part of a decimal or
/// grouped number such as `12345.67` or `1,50,000`.
fn is_isolated(text: &str, start: usize, end: usize) -> bool {
    let mut before = text[..start].chars().rev();
    let mut after = text[end..].chars();
    let b1 = before.next();
    let a1 = after.next();
    if b1.is_some_and(char::is_alphanumeric) || a1.is_some_and(char::is_alphanumeric) {
        return false;
    }
    let number_sep = |c: Option<char>, next: Option<char>| {
        matches!(c, Some('.' | ',')) && next.is_some_and(|n| n.is_ascii_digit())
    };
    !(number_sep(b1, before.next()) || number_sep(a1, after.next()))
}

/// Adds every checksum-valid card and Aadhaar span inside one run of digit groups.
/// Each span is checked on its own boundaries, so a trailing `2nd` cannot hide a card.
fn checked_numbers(text: &str, start: usize, end: usize, out: &mut Vec<Entity>) {
    let mut groups: Vec<(usize, usize)> = Vec::new();
    let mut group_start = None;
    for (i, b) in text.as_bytes()[start..end].iter().enumerate() {
        let pos = start + i;
        match (b.is_ascii_digit(), group_start) {
            (true, None) => group_start = Some(pos),
            (false, Some(s)) => {
                groups.push((s, pos));
                group_start = None;
            }
            _ => {}
        }
    }
    if let Some(s) = group_start {
        groups.push((s, end));
    }

    let mut digits = String::with_capacity(MAX_CARD_DIGITS);
    for i in 0..groups.len() {
        digits.clear();
        for &(gs, ge) in &groups[i..] {
            digits.push_str(&text[gs..ge]);
            if digits.len() > MAX_CARD_DIGITS {
                break;
            }
            let (s, e) = (groups[i].0, ge);
            if !is_isolated(text, s, e) {
                continue;
            }
            if digits.len() >= MIN_CARD_DIGITS && luhn_valid(&digits) {
                out.push(Entity {
                    kind: EntityKind::Card,
                    start: s,
                    end: e,
                });
            } else if aadhaar_valid(&digits) && !text[..s].ends_with('+') {
                out.push(Entity {
                    kind: EntityKind::Aadhaar,
                    start: s,
                    end: e,
                });
            }
        }
    }
}

/// Luhn checksum over ASCII digits.
#[must_use]
pub fn luhn_valid(digits: &str) -> bool {
    let mut sum = 0u32;
    for (i, b) in digits.bytes().rev().enumerate() {
        if !b.is_ascii_digit() {
            return false;
        }
        let mut d = u32::from(b - b'0');
        if i % 2 == 1 {
            d *= 2;
            if d > 9 {
                d -= 9;
            }
        }
        sum += d;
    }
    !digits.is_empty() && sum.is_multiple_of(10)
}

const VERHOEFF_D: [[u8; 10]; 10] = [
    [0, 1, 2, 3, 4, 5, 6, 7, 8, 9],
    [1, 2, 3, 4, 0, 6, 7, 8, 9, 5],
    [2, 3, 4, 0, 1, 7, 8, 9, 5, 6],
    [3, 4, 0, 1, 2, 8, 9, 5, 6, 7],
    [4, 0, 1, 2, 3, 9, 5, 6, 7, 8],
    [5, 9, 8, 7, 6, 0, 4, 3, 2, 1],
    [6, 5, 9, 8, 7, 1, 0, 4, 3, 2],
    [7, 6, 5, 9, 8, 2, 1, 0, 4, 3],
    [8, 7, 6, 5, 9, 3, 2, 1, 0, 4],
    [9, 8, 7, 6, 5, 4, 3, 2, 1, 0],
];

const VERHOEFF_P: [[u8; 10]; 8] = [
    [0, 1, 2, 3, 4, 5, 6, 7, 8, 9],
    [1, 5, 7, 6, 2, 8, 3, 0, 9, 4],
    [5, 8, 0, 3, 7, 9, 6, 2, 4, 1],
    [8, 9, 1, 6, 0, 4, 3, 5, 2, 7],
    [9, 4, 5, 3, 1, 2, 6, 8, 7, 0],
    [4, 2, 8, 6, 5, 7, 3, 9, 0, 1],
    [2, 7, 9, 3, 8, 0, 6, 4, 1, 5],
    [7, 0, 4, 6, 9, 1, 3, 2, 5, 8],
];

/// Verhoeff checksum over ASCII digits (the last digit is the check digit).
#[must_use]
pub fn verhoeff_valid(digits: &str) -> bool {
    let mut c = 0u8;
    for (i, b) in digits.bytes().rev().enumerate() {
        if !b.is_ascii_digit() {
            return false;
        }
        c = VERHOEFF_D[usize::from(c)][usize::from(VERHOEFF_P[i % 8][usize::from(b - b'0')])];
    }
    !digits.is_empty() && c == 0
}

/// A 12-digit Aadhaar number: first digit 2–9 and a valid Verhoeff check digit.
fn aadhaar_valid(digits: &str) -> bool {
    digits.len() == AADHAAR_DIGITS
        && digits
            .as_bytes()
            .first()
            .is_some_and(|b| (b'2'..=b'9').contains(b))
        && verhoeff_valid(digits)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn r(text: &str) -> String {
        redact(text).0
    }

    #[test]
    fn checksums() {
        assert!(luhn_valid("4111111111111111"));
        assert!(!luhn_valid("4111111111111112"));
        assert!(!luhn_valid(""));
        assert!(verhoeff_valid("234123412346"));
        assert!(!verhoeff_valid("234123412347"));
        assert!(!verhoeff_valid(""));
    }

    #[test]
    fn redacts_valid_cards_in_all_formats() {
        assert_eq!(r("card 4111111111111111 lost"), "card <CARD> lost");
        assert_eq!(r("card 4111 1111 1111 1111."), "card <CARD>.");
        assert_eq!(r("5555-5555-5555-4444"), "<CARD>");
    }

    #[test]
    fn keeps_luhn_invalid_card_like_numbers() {
        assert_eq!(r("order 4111111111111112"), "order 4111111111111112");
    }

    #[test]
    fn redacts_valid_aadhaar() {
        assert_eq!(r("aadhaar 2341 2341 2346 ok"), "aadhaar <AADHAAR> ok");
        assert_eq!(r("499812345674"), "<AADHAAR>");
    }

    #[test]
    fn keeps_invalid_aadhaar() {
        assert_eq!(r("ref 234123412347"), "ref 234123412347");
        // Valid Verhoeff but starts with 1 (not issued).
        assert_eq!(r("ref 123412341234"), "ref 123412341234");
    }

    #[test]
    fn redacts_pan() {
        assert_eq!(r("PAN ABCDE1234F please"), "PAN <PAN> please");
        assert_eq!(r("XABCDE1234F"), "XABCDE1234F");
    }

    #[test]
    fn redacts_upi() {
        assert_eq!(r("pay name.surname@okaxis now"), "pay <UPI> now");
    }

    #[test]
    fn redacts_phone_formats() {
        assert_eq!(r("call 9876543210"), "call <PHONE>");
        assert_eq!(r("call +91 9876543210"), "call <PHONE>");
        assert_eq!(r("call +91-9876543210"), "call <PHONE>");
        assert_eq!(r("call 5876543210"), "call 5876543210");
    }

    #[test]
    fn keeps_order_numbers_and_amounts() {
        for text in [
            "ORD-2024-000123",
            "order #98765432101234567890",
            "paid ₹1,50,000 today",
            "amount 12345.67",
            "txn 98765432109",
            "ref 9876543210123",
        ] {
            assert_eq!(r(text), text, "{text}");
        }
    }

    #[test]
    fn mixed_text_returns_sorted_entities() {
        let text = "Card 4111111111111111, PAN ABCDE1234F, call 9876543210, upi a.b@ybl";
        let (out, entities) = redact(text);
        assert_eq!(out, "Card <CARD>, PAN <PAN>, call <PHONE>, upi <UPI>");
        let kinds: Vec<_> = entities.iter().map(|e| e.kind).collect();
        assert_eq!(
            kinds,
            [
                EntityKind::Card,
                EntityKind::Pan,
                EntityKind::Phone,
                EntityKind::Upi
            ]
        );
        assert_eq!(
            &text[entities[0].start..entities[0].end],
            "4111111111111111"
        );
    }

    #[test]
    fn handles_non_ascii_and_empty_text() {
        assert_eq!(r(""), "");
        assert_eq!(
            r("मेरा कार्ड 4111111111111111 खो गया"),
            "मेरा कार्ड <CARD> खो गया"
        );
    }

    #[test]
    fn card_followed_by_number_is_still_redacted() {
        assert_eq!(r("card 4111111111111111 2nd time"), "card <CARD> 2nd time");
        assert_eq!(r("card 4111111111111111 1.5 fee"), "card <CARD> 1.5 fee");
        assert_eq!(r("4111111111111111 12.50"), "<CARD> 12.50");
        assert_eq!(r("+1 4111111111111111"), "+1 <CARD>");
    }

    #[test]
    fn upi_handles_with_capitals_and_digits() {
        assert_eq!(r("pay Name@OKAXIS"), "pay <UPI>");
        assert_eq!(r("pay x@ok2bank now"), "pay <UPI> now");
    }

    #[test]
    fn lowercase_pan() {
        assert_eq!(r("pan abcde1234f"), "pan <PAN>");
    }

    #[test]
    fn spaced_phone() {
        assert_eq!(r("call +91 98765 43210"), "call <PHONE>");
        assert_eq!(r("call 98765-43210"), "call <PHONE>");
    }

    #[test]
    fn card_wins_over_overlapping_aadhaar_prefix() {
        // Find a 12-digit Verhoeff-valid prefix that ends inside the card's groups.
        let card = "4111 1111 1111 1111";
        let prefix = (0..10)
            .map(|d| format!("2345678{d}"))
            .find(|p| aadhaar_valid(&format!("{p}4111")))
            .unwrap_or_default();
        assert!(!prefix.is_empty());
        let text = format!("{prefix} {card}");
        let (out, entities) = redact(&text);
        assert!(!out.contains("1111"), "{out}");
        assert!(entities.iter().any(|e| e.kind == EntityKind::Card));
    }

    #[test]
    fn non_ascii_digits_are_not_matched() {
        let text = "फोन ९८७६५४३२१०";
        assert_eq!(r(text), text);
    }

    #[test]
    fn email_local_part_is_over_redacted() {
        // Spec UPI pattern also matches emails; redacting more is the safe side.
        assert_eq!(r("mail a@gmail.com"), "mail <UPI>.com");
    }
}
