//! Redacts PAN, Aadhaar, card, UPI, phone, bank account, IFSC and OTP/CVV/PIN values before
//! any model or log sees them.
//!
//! Patterns follow `docs/design.md` §7. Digits from Indic and full-width scripts are read as
//! ASCII digits first. Card and Aadhaar candidates must pass their checksums (Luhn,
//! Verhoeff) so order numbers and amounts are left alone; OTP, CVV, PIN and account numbers
//! need a keyword nearby. An [`Entity`] records only the kind and byte range in the
//! original text, never the raw value.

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
    Account,
    Ifsc,
    Otp,
    Cvv,
    Pin,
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
            Self::Account => "<ACCOUNT>",
            Self::Ifsc => "<IFSC>",
            Self::Otp => "<OTP>",
            Self::Cvv => "<CVV>",
            Self::Pin => "<PIN>",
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

/// Bytes between an IFSC and an account number for the number to count as an account.
const IFSC_ACCOUNT_WINDOW: usize = 40;

const SECRET_KEYWORD: &str = r"(?P<key>otp|one[\s\-]?time[\s\-]?password|(?:verification|security|auth|login|secret|otp)[\s\-]?code|cvv|cvc|m?pin)";
const SECRET_GAP: &str = r"(?P<gap>[^0-9\n<>₹$,.;]{0,12}?)";
const SECRET_VALUE: &str = r"(?P<value>[0-9](?:[ \-]?[0-9]){2,7})";

struct Patterns {
    digit_run: Regex,
    pan: Regex,
    upi: Regex,
    phone: Regex,
    ifsc: Regex,
    account_keyword: Regex,
    long_number: Regex,
    secret_after: Regex,
    secret_before: Regex,
}

// All patterns run on the digit-normalised text (see `normalise_digits`), and match ASCII
// `[0-9]` only. Every repetition is bounded and the `regex` crate runs in linear time.
static PATTERNS: LazyLock<Option<Patterns>> = LazyLock::new(|| {
    Some(Patterns {
        digit_run: Regex::new(r"[0-9]+(?:[ .\-][0-9]+)*").ok()?,
        pan: Regex::new(r"[A-Za-z]{5}[0-9]{4}[A-Za-z]").ok()?,
        upi: Regex::new(r"[\w.\-]+@[A-Za-z][A-Za-z0-9]*").ok()?,
        phone: Regex::new(r"(?:(?:\+?91|0)[\s\-]?)?[6-9][0-9]{4}[ \-]?[0-9]{5}").ok()?,
        ifsc: Regex::new(r"[A-Za-z]{4}0[A-Za-z0-9]{6}").ok()?,
        // A keyword, up to 20 filler characters ("number is", "hai"), then 9-18 digits,
        // optionally split by spaces or dashes.
        account_keyword: Regex::new(
            r"(?i)\b(?:a/c|acct|account)\b[^0-9\n<>₹$,;]{0,20}?([0-9](?:[ \-]?[0-9]){8,17})",
        )
        .ok()?,
        long_number: Regex::new(r"[0-9](?:[ \-]?[0-9]){8,17}").ok()?,
        // A secret keyword and a 3-8 digit value (spaces or dashes allowed), in either
        // order, with up to 12 filler characters ("is", "hai", ": ") between them. The
        // filler never crosses a digit, placeholder, currency sign or clause break, so
        // `otp <OTP> ₹500` and `otp nahi aaya, 500 rupees` leave the amount alone.
        secret_after: Regex::new(&format!(
            r"(?i)\b{SECRET_KEYWORD}\b{SECRET_GAP}{SECRET_VALUE}"
        ))
        .ok()?,
        secret_before: Regex::new(&format!(
            r"(?i){SECRET_VALUE}{SECRET_GAP}\b{SECRET_KEYWORD}\b"
        ))
        .ok()?,
    })
});

/// Zero code points of the decimal digit blocks read as ASCII digits. Each block holds the
/// ten digits 0–9 in order.
const DIGIT_ZEROS: [u32; 24] = [
    0x0660,  // Arabic-Indic
    0x06F0,  // Extended Arabic-Indic
    0x0966,  // Devanagari
    0x09E6,  // Bengali
    0x0A66,  // Gurmukhi
    0x0AE6,  // Gujarati
    0x0B66,  // Odia
    0x0BE6,  // Tamil
    0x0C66,  // Telugu
    0x0CE6,  // Kannada
    0x0D66,  // Malayalam
    0x0DE6,  // Sinhala
    0x0E50,  // Thai
    0x0ED0,  // Lao
    0x0F20,  // Tibetan
    0x1040,  // Myanmar
    0x17E0,  // Khmer
    0x1810,  // Mongolian
    0xFF10,  // Full-width
    0x1D7CE, // Mathematical bold
    0x1D7D8, // Mathematical double-struck
    0x1D7E2, // Mathematical sans-serif
    0x1D7EC, // Mathematical sans-serif bold
    0x1D7F6, // Mathematical monospace
];

fn ascii_digit(c: char) -> Option<char> {
    let cp = u32::from(c);
    DIGIT_ZEROS
        .iter()
        .find(|&&zero| (zero..zero + 10).contains(&cp))
        .and_then(|&zero| char::from_digit(cp - zero, 10))
}

/// Copies `text` with other scripts' decimal digits replaced by ASCII digits.
///
/// The second value maps every byte offset of the copy (and its end) to the matching byte
/// offset in `text`, so entity ranges can be reported against the original text.
fn normalise_digits(text: &str) -> (String, Vec<usize>) {
    let mut norm = String::with_capacity(text.len());
    let mut map = Vec::with_capacity(text.len() + 1);
    for (i, c) in text.char_indices() {
        match ascii_digit(c) {
            Some(d) => {
                norm.push(d);
                map.push(i);
            }
            None => {
                norm.push(c);
                map.extend(i..i + c.len_utf8());
            }
        }
    }
    map.push(text.len());
    (norm, map)
}

/// Replaces identifiers in `text` with placeholders and returns the entities found.
///
/// Entities are sorted by `start` and never overlap. Where candidates overlap, the
/// winner is chosen by kind (card, Aadhaar, PAN, UPI, phone), then by length.
#[must_use]
pub fn redact(text: &str) -> (String, Vec<Entity>) {
    let Some(patterns) = PATTERNS.as_ref() else {
        return (REDACTED_ALL.to_owned(), Vec::new());
    };
    let (norm, map) = normalise_digits(text);
    let norm = norm.as_str();

    let mut candidates: Vec<Entity> = Vec::new();
    for m in patterns.digit_run.find_iter(norm) {
        checked_numbers(norm, m.start(), m.end(), &mut candidates);
    }
    for (re, kind, isolated) in [
        (&patterns.pan, EntityKind::Pan, true),
        (&patterns.upi, EntityKind::Upi, false),
        (&patterns.phone, EntityKind::Phone, true),
        (&patterns.ifsc, EntityKind::Ifsc, true),
    ] {
        for m in re.find_iter(norm) {
            if !isolated || is_isolated(norm, m.start(), m.end()) {
                candidates.push(entity(kind, m.start(), m.end()));
            }
        }
    }
    accounts(norm, patterns, &mut candidates);
    secrets(norm, patterns, &mut candidates);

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

    // Report ranges against the original text; normalised offsets always fall on a char
    // boundary, so their mapped offsets do too.
    let found: Vec<Entity> = accepted
        .into_values()
        .map(|e| entity(e.kind, map[e.start], map[e.end]))
        .collect();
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

const fn entity(kind: EntityKind, start: usize, end: usize) -> Entity {
    Entity { kind, start, end }
}

/// Pushes `start..end` and every shorter span ending at `end` that starts after a gap between
/// digit groups and still holds `min_digits` digits: the mirror of `push_group_prefixes`, for
/// a value whose keyword comes after it.
fn push_group_suffixes(
    text: &str,
    kind: EntityKind,
    span: (usize, usize),
    min_digits: usize,
    out: &mut Vec<Entity>,
) {
    let (start, end) = span;
    let bytes = text.as_bytes();
    let mut digits = 0;
    for i in (start..end).rev() {
        if bytes[i].is_ascii_digit() {
            digits += 1;
            let group_start = i == start || !bytes[i - 1].is_ascii_digit();
            if group_start && digits >= min_digits {
                out.push(entity(kind, i, end));
            }
        }
    }
}

/// Pushes `start..end` and every shorter span from `start` that ends at a gap between digit
/// groups and still holds `min_digits` digits. If the longest span loses an overlap to a
/// higher-ranked entity (a card right after an account number), a shorter one still covers
/// the value. With `isolated`, each span must also stand on its own (see `is_isolated`).
fn push_group_prefixes(
    text: &str,
    kind: EntityKind,
    span: (usize, usize),
    min_digits: usize,
    isolated: bool,
    out: &mut Vec<Entity>,
) {
    let (start, end) = span;
    let bytes = text.as_bytes();
    let mut digits = 0;
    for i in start..end {
        if bytes[i].is_ascii_digit() {
            digits += 1;
            let group_end = i + 1 == end || !bytes[i + 1].is_ascii_digit();
            if group_end && digits >= min_digits && (!isolated || is_isolated(text, start, i + 1)) {
                out.push(entity(kind, start, i + 1));
            }
        }
    }
}

/// Account numbers: 9–18 digits right after an account keyword, or near an IFSC.
fn accounts(text: &str, patterns: &Patterns, out: &mut Vec<Entity>) {
    for caps in patterns.account_keyword.captures_iter(text) {
        if let Some(m) = caps.get(1) {
            push_group_prefixes(
                text,
                EntityKind::Account,
                (m.start(), m.end()),
                9,
                true,
                out,
            );
        }
    }
    let ifscs: Vec<(usize, usize)> = patterns
        .ifsc
        .find_iter(text)
        .filter(|m| is_isolated(text, m.start(), m.end()))
        .map(|m| (m.start(), m.end()))
        .collect();
    if ifscs.is_empty() {
        return;
    }
    for m in patterns.long_number.find_iter(text) {
        let near = ifscs.iter().any(|&(s, e)| {
            m.end() + IFSC_ACCOUNT_WINDOW >= s && m.start() <= e + IFSC_ACCOUNT_WINDOW
        });
        if near {
            push_group_prefixes(
                text,
                EntityKind::Account,
                (m.start(), m.end()),
                9,
                true,
                out,
            );
        }
    }
}

/// OTP, CVV and PIN values: 3–8 digits shortly before or after their keyword.
///
/// A value glued to more digits is widened to the whole run and still masked: a keyword
/// next to a long number is not a reason to let the number through.
fn secrets(text: &str, patterns: &Patterns, out: &mut Vec<Entity>) {
    let bytes = text.as_bytes();
    for (re, keyword_first) in [
        (&patterns.secret_after, true),
        (&patterns.secret_before, false),
    ] {
        for caps in re.captures_iter(text) {
            let (Some(key), Some(gap), Some(value)) =
                (caps.name("key"), caps.name("gap"), caps.name("value"))
            else {
                continue;
            };
            // "pin code 560001" / "560001 pin code" is a postal code, not a PIN.
            let postal = starts_with_code(&text[key.end()..]) || starts_with_code(gap.as_str());
            let key = key.as_str().to_ascii_lowercase();
            if key.ends_with("pin") && postal {
                continue;
            }
            let kind = if key.starts_with("cv") {
                EntityKind::Cvv
            } else if key.ends_with("pin") {
                EntityKind::Pin
            } else {
                EntityKind::Otp
            };
            let mut start = value.start();
            let mut end = value.end();
            while start > 0 && bytes[start - 1].is_ascii_digit() {
                start -= 1;
            }
            while end < bytes.len() && bytes[end].is_ascii_digit() {
                end += 1;
            }
            if keyword_first {
                push_group_prefixes(text, kind, (start, end), 3, false, out);
            } else {
                push_group_suffixes(text, kind, (start, end), 3, out);
            }
        }
    }
}

/// True when `s`, after leading whitespace, starts with "code" (any case). Reads at most
/// four bytes past the whitespace, so it stays linear.
fn starts_with_code(s: &str) -> bool {
    s.trim_start()
        .as_bytes()
        .get(..4)
        .is_some_and(|b| b.eq_ignore_ascii_case(b"code"))
}

const fn rank(kind: EntityKind) -> u8 {
    match kind {
        EntityKind::Card => 0,
        EntityKind::Aadhaar => 1,
        EntityKind::Pan => 2,
        EntityKind::Ifsc => 3,
        EntityKind::Account => 4,
        EntityKind::Upi => 5,
        EntityKind::Phone => 6,
        EntityKind::Otp | EntityKind::Cvv | EntityKind::Pin => 7,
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
                out.push(entity(EntityKind::Card, s, e));
            } else if aadhaar_valid(&digits) && !text[..s].ends_with('+') {
                out.push(entity(EntityKind::Aadhaar, s, e));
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
    fn issue_80_probe_rows_are_redacted() {
        for (input, expected) in [
            ("my otp is 482913", "my otp is <OTP>"),
            ("cvv 123 hai", "cvv <CVV> hai"),
            ("pin 4321", "pin <PIN>"),
            ("फोन ९८७६५४३२१०", "फोन <PHONE>"),
            ("कार्ड ४१११ १११११ १११११ ११११", "कार्ड ४१११ १११११ १११११ ११११"),
            ("कार्ड ४१११ ११११ ११११ ११११", "कार्ड <CARD>"),
            ("call 919876543210", "call <PHONE>"),
            ("call 09876543210", "call <PHONE>"),
            ("card 4111.1111.1111.1111 lost", "card <CARD> lost"),
            (
                "a/c 123456789012 ifsc HDFC0001234",
                "a/c <ACCOUNT> ifsc <IFSC>",
            ),
        ] {
            assert_eq!(r(input), expected, "{input}");
        }
    }

    #[test]
    fn secret_keywords_and_hinglish() {
        assert_eq!(r("OTP: 4829"), "OTP: <OTP>");
        assert_eq!(r("apna otp 482913 hai"), "apna otp <OTP> hai");
        assert_eq!(
            r("one time password is 99821"),
            "one time password is <OTP>"
        );
        assert_eq!(r("verification code 551234"), "verification code <OTP>");
        assert_eq!(r("otp code: 551234"), "otp code: <OTP>");
        assert_eq!(r("mpin 123456 bhejo"), "mpin <PIN> bhejo");
        assert_eq!(r("CVC 789"), "CVC <CVV>");
        assert_eq!(r("otp ४८२९१३"), "otp <OTP>");
    }

    #[test]
    fn review_leaks_are_closed() {
        for (input, expected) in [
            // Filler words and separators in account numbers.
            (
                "my account number is 123456789012",
                "my account number is <ACCOUNT>",
            ),
            (
                "account number hai 1234 5678 9012",
                "account number hai <ACCOUNT>",
            ),
            ("a/c 1234-5678-9012-34", "a/c <ACCOUNT>"),
            ("account no. 123456789012", "account no. <ACCOUNT>"),
            // Secrets split by spaces or dashes.
            ("otp 482 913", "otp <OTP>"),
            ("otp 4 8 2 9 1 3", "otp <OTP>"),
            ("cvv 1-2-3", "cvv <CVV>"),
            // Value before the keyword.
            ("123456 is your OTP", "<OTP> is your OTP"),
            ("4829 mera pin hai", "<PIN> mera pin hai"),
            // A keyword next to a longer number still masks the whole number.
            ("otp 123456789012345 hai", "otp <OTP> hai"),
            // A value right before a card: both are masked.
            ("a/c 0018002000001 4111111111111111", "a/c <ACCOUNT> <CARD>"),
            ("otp 482913 4111111111111111", "otp <OTP> <CARD>"),
            (
                "4111111111111111 482913 is your otp",
                "<CARD> <OTP> is your otp",
            ),
        ] {
            assert_eq!(r(input), expected, "{input}");
        }
    }

    #[test]
    fn keyword_matches_do_not_over_reach() {
        for text in [
            "pin code 560001",
            "560001 pin code",
            "error code 404",
            "otp nahi aaya, 500 rupees kat gaye",
            "refund 1234.5678 and 9012.3456",
        ] {
            assert_eq!(r(text), text, "{text}");
        }
    }

    #[test]
    fn more_digit_scripts_are_read() {
        assert_eq!(r("pin ๔๓๒๑"), "pin <PIN>"); // Thai
        assert_eq!(r("call 𝟗𝟖𝟕𝟔𝟓𝟒𝟑𝟐𝟏𝟎"), "call <PHONE>"); // mathematical bold
    }

    #[test]
    fn ranges_hold_with_multibyte_text_on_both_sides() {
        let text = "é९८७६५४३२१०é";
        let (_, entities) = redact(text);
        assert!(entities.is_empty(), "glued to letters, so not isolated");
        let text = "—९८७६५४३२१०—";
        let (out, entities) = redact(text);
        assert_eq!(out, "—<PHONE>—");
        assert_eq!(&text[entities[0].start..entities[0].end], "९८७६५४३२१०");
    }

    #[test]
    fn numbers_without_a_secret_keyword_are_kept() {
        for text in [
            "I paid 4829 rupees",
            "booking 482913",
            "otp nahi aaya, order 1234567890123",
            "otp <OTP> ₹500",
            "code par ₹4829 kat gaye",
            "spin 2 times",
        ] {
            assert_eq!(r(text), text, "{text}");
        }
    }

    #[test]
    fn accounts_need_a_keyword_or_ifsc() {
        assert_eq!(r("account no: 001234567890"), "account no: <ACCOUNT>");
        assert_eq!(r("acct 123456789"), "acct <ACCOUNT>");
        assert_eq!(
            r("send to 123456789012345 HDFC0001234"),
            "send to <ACCOUNT> <IFSC>"
        );
        assert_eq!(r("order 123456789012345"), "order 123456789012345");
        assert_eq!(r("ifsc sbin0000123"), "ifsc <IFSC>");
    }

    #[test]
    fn indic_digit_ranges_point_into_the_original_text() {
        let text = "मेरा फोन ९८७६५४३२१० है";
        let (out, entities) = redact(text);
        assert_eq!(out, "मेरा फोन <PHONE> है");
        assert_eq!(entities.len(), 1);
        assert_eq!(&text[entities[0].start..entities[0].end], "९८७६५४३२१०");
    }

    #[test]
    fn full_width_and_tamil_digits() {
        assert_eq!(r("call ９８７６５４３２１０"), "call <PHONE>");
        assert_eq!(r("pin ௪௩௨௧"), "pin <PIN>");
    }

    #[test]
    fn email_local_part_is_over_redacted() {
        // Spec UPI pattern also matches emails; redacting more is the safe side.
        assert_eq!(r("mail a@gmail.com"), "mail <UPI>.com");
    }
}
