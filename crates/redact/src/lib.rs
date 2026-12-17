//! Redacts PAN, Aadhaar, card, UPI and phone identifiers before any model or log sees them.
//!
//! Placeholder crate; the implementation lands in a later issue (see `PROJECT_SPEC.md` §7).

#[cfg(test)]
mod tests {
    #[test]
    fn crate_compiles() {
        assert_eq!(env!("CARGO_PKG_NAME"), "cascadeguard-redact");
    }
}
