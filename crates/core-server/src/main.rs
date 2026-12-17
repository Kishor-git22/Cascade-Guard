//! CascadeGuard Rust core: the gRPC server that wires redaction, the small model,
//! the conformal gate, the policy guard and the audit log.
//!
//! Placeholder binary; the server lands in a later issue (see `PROJECT_SPEC.md` §7).

fn main() {}

#[cfg(test)]
mod tests {
    #[test]
    fn crate_compiles() {
        assert_eq!(env!("CARGO_PKG_NAME"), "cascadeguard-core-server");
    }
}
