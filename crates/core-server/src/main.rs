//! CascadeGuard Rust core: the gRPC server that wires redaction, the small model,
//! the conformal gate, the policy guard and the audit log.
//!
//! Placeholder binary; the server lands in #18. The contract is generated from
//! `proto/cascadeguard/v1/cascadeguard.proto`.

pub mod pb {
    #![allow(clippy::all, clippy::pedantic, missing_docs)]
    tonic::include_proto!("cascadeguard.v1");
}

fn main() {}

#[cfg(test)]
mod tests {
    use super::pb::{
        Action, ClassifyRequest, ClassifyResponse, Decision, FinalizeRequest, Mode, NeedsLlm,
        Route, VerifyAuditResponse, classify_response::Result as Outcome,
    };
    use prost::Message;

    fn decision() -> Decision {
        Decision {
            ticket_id: "t-1".into(),
            intent: "card_arrival".into(),
            action: Action::AnswerFaq.into(),
            route: Route::Small.into(),
            confidence: 0.97,
            pred_set: vec!["card_arrival".into()],
            ..Default::default()
        }
    }

    #[test]
    fn classify_request_round_trips() {
        let req = ClassifyRequest {
            ticket_id: "t-1".into(),
            text: "where is my card".into(),
            mode: Mode::Router.into(),
        };
        let back = ClassifyRequest::decode(req.encode_to_vec().as_slice());
        assert_eq!(back.ok(), Some(req));
    }

    #[test]
    fn classify_response_carries_either_outcome() {
        let decided = ClassifyResponse {
            result: Some(Outcome::Decision(decision())),
        };
        let back = ClassifyResponse::decode(decided.encode_to_vec().as_slice()).ok();
        assert!(
            matches!(back.and_then(|r| r.result), Some(Outcome::Decision(d)) if d == decision())
        );

        let needs = NeedsLlm {
            ticket_id: "t-2".into(),
            redacted_text: "my card <CARD> was charged twice".into(),
            pred_set: vec![
                "card_payment_wrong_amount".into(),
                "transaction_charged_twice".into(),
            ],
            confidence: 0.41,
        };
        let asked = ClassifyResponse {
            result: Some(Outcome::NeedsLlm(needs.clone())),
        };
        let back = ClassifyResponse::decode(asked.encode_to_vec().as_slice()).ok();
        assert!(matches!(back.and_then(|r| r.result), Some(Outcome::NeedsLlm(n)) if n == needs));
    }

    #[test]
    fn unknown_enum_values_are_not_valid_actions() {
        let req = FinalizeRequest {
            action: 99,
            ..Default::default()
        };
        let back = FinalizeRequest::decode(req.encode_to_vec().as_slice()).ok();
        assert_eq!(
            back.map(|r| Action::try_from(r.action).is_err()),
            Some(true)
        );
        assert!(Mode::try_from(99).is_err());
        assert!(Route::try_from(99).is_err());
        assert_eq!(Mode::default(), Mode::Unspecified);
        assert_eq!(Action::default(), Action::Unspecified);
        assert_eq!(Route::default(), Route::Unspecified);
    }

    /// Pins the wire format: a renumbered or retyped field changes these bytes.
    #[test]
    fn field_numbers_are_stable() {
        let req = ClassifyRequest {
            ticket_id: "a".into(),
            text: "b".into(),
            mode: 2,
        };
        assert_eq!(req.encode_to_vec(), [0x0a, 1, b'a', 0x12, 1, b'b', 0x18, 2]);

        // Decision fields 1 (len), 3 and 4 (varint), 13 (varint).
        let d = Decision {
            ticket_id: "a".into(),
            action: 3,
            route: 3,
            tokens_out: 1,
            ..Default::default()
        };
        assert_eq!(
            d.encode_to_vec(),
            [0x0a, 1, b'a', 0x18, 3, 0x20, 3, 0x68, 1]
        );

        // NeedsLlm fields 2 (len) and 4 (fixed32 float 0.5).
        let n = NeedsLlm {
            redacted_text: "r".into(),
            confidence: 0.5,
            ..Default::default()
        };
        assert_eq!(n.encode_to_vec(), [0x12, 1, b'r', 0x25, 0, 0, 0, 0x3f]);
    }

    #[test]
    fn verify_audit_response_round_trips() {
        let resp = VerifyAuditResponse {
            ok: false,
            rows: 10,
            first_bad_seq: 7,
        };
        let back = VerifyAuditResponse::decode(resp.encode_to_vec().as_slice());
        assert_eq!(back.ok(), Some(resp));
    }

    #[test]
    fn crate_compiles() {
        assert_eq!(env!("CARGO_PKG_NAME"), "cascadeguard-core-server");
    }
}
