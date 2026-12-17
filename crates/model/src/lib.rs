//! Runs the fine-tuned small model through ONNX Runtime and returns calibrated probabilities.
//!
//! Placeholder crate; the implementation lands in a later issue (see `PROJECT_SPEC.md` §7).

#[cfg(test)]
mod tests {
    #[test]
    fn crate_compiles() {
        assert_eq!(env!("CARGO_PKG_NAME"), "cascadeguard-model");
    }
}
