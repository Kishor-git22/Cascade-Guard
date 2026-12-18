//! Intent policy and reply guard (`docs/design.md` §7).
//!
//! [`Policy`] loads `policy/policy.yaml`, validates it fail-closed, and answers
//! [`Policy::is_critical`] and [`Policy::action_for`]. Critical intents are a fixed list and
//! always map to [`Action::HandoffHuman`]; no confidence score is involved.
//!
//! [`check_reply`] blocks replies that ask the customer for an OTP, PIN, CVV, password or
//! card number, or that contain a full card number. It is a keyword guard, one layer of
//! defence, not a complete one.

use std::collections::{BTreeMap, BTreeSet};
use std::path::Path;

use serde::Deserialize;

/// What the desk does with a ticket.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum Action {
    AnswerFaq,
    AskDetails,
    HandoffHuman,
}

/// Why a policy file was rejected.
#[derive(Debug, thiserror::Error)]
pub enum PolicyError {
    #[error("cannot read policy file: {0}")]
    Io(#[from] std::io::Error),
    #[error("cannot parse policy YAML: {0}")]
    Parse(#[from] serde_saphyr::Error),
    #[error("unsupported policy version {0}, expected 1")]
    Version(u32),
    #[error("policy has no critical intents")]
    NoCritical,
    #[error("critical intent {0:?} is listed twice")]
    DuplicateCritical(String),
    #[error("critical intent {0:?} has no action")]
    UnmappedCritical(String),
    #[error("critical intent {0:?} must map to handoff_human")]
    CriticalNotHandoff(String),
    #[error("action {0:?} is used but not declared in `actions`")]
    UndeclaredAction(Action),
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct RawPolicy {
    version: u32,
    actions: Vec<Action>,
    critical_intents: Vec<String>,
    intent_actions: BTreeMap<String, Action>,
}

/// A validated intent policy.
#[derive(Debug, Clone)]
pub struct Policy {
    critical: BTreeSet<String>,
    actions: BTreeMap<String, Action>,
}

impl Policy {
    /// Reads and validates a policy file.
    ///
    /// # Errors
    /// Returns [`PolicyError`] if the file cannot be read, parsed or validated.
    pub fn load(path: impl AsRef<Path>) -> Result<Self, PolicyError> {
        Self::from_yaml(&std::fs::read_to_string(path)?)
    }

    /// Parses and validates policy YAML. Duplicate keys and unknown fields are rejected.
    ///
    /// # Errors
    /// Returns [`PolicyError`] if the YAML is invalid or breaks a policy rule.
    pub fn from_yaml(yaml: &str) -> Result<Self, PolicyError> {
        let raw: RawPolicy = serde_saphyr::from_str(yaml)?;
        if raw.version != 1 {
            return Err(PolicyError::Version(raw.version));
        }
        if raw.critical_intents.is_empty() {
            return Err(PolicyError::NoCritical);
        }
        if let Some(a) = raw
            .intent_actions
            .values()
            .find(|a| !raw.actions.contains(a))
        {
            return Err(PolicyError::UndeclaredAction(*a));
        }
        let mut critical = BTreeSet::new();
        for intent in raw.critical_intents {
            match raw.intent_actions.get(&intent) {
                None => return Err(PolicyError::UnmappedCritical(intent)),
                Some(Action::HandoffHuman) => {}
                Some(_) => return Err(PolicyError::CriticalNotHandoff(intent)),
            }
            if let Some(dup) = critical.replace(intent) {
                return Err(PolicyError::DuplicateCritical(dup));
            }
        }
        Ok(Self {
            critical,
            actions: raw.intent_actions,
        })
    }

    /// True for the fixed list of critical intents.
    #[must_use]
    pub fn is_critical(&self, intent: &str) -> bool {
        self.critical.contains(intent)
    }

    /// The action for an intent, or `None` for an unknown intent.
    #[must_use]
    pub fn action_for(&self, intent: &str) -> Option<Action> {
        self.actions.get(intent).copied()
    }

    /// All critical intents, sorted.
    pub fn critical_intents(&self) -> impl Iterator<Item = &str> {
        self.critical.iter().map(String::as_str)
    }
}

/// The secret a blocked reply asks for.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum Secret {
    Otp,
    Pin,
    Cvv,
    Password,
    CardNumber,
}

/// Why a reply was blocked. Never carries the reply text.
#[derive(Debug, Clone, Copy, PartialEq, Eq, thiserror::Error)]
pub enum Violation {
    #[error("reply asks the customer for their {0:?}")]
    RequestsSecret(Secret),
    #[error("reply contains a full card number")]
    ContainsCardNumber,
}

const REQUEST_WORDS: &[&str] = &[
    "share", "send", "provide", "give", "tell", "enter", "type", "confirm", "reply", "submit",
    "need", "require", "required", "verify", "input", "mention", "forward", "what", "whats",
];

const NEGATIONS: &[&str] = &[
    "never", "not", "dont", "don't", "no", "nobody", "won't", "wont", "cannot", "can't",
];

fn secret_in(words: &[&str]) -> Option<Secret> {
    let has = |w: &str| words.contains(&w);
    let card_number = words
        .windows(2)
        .any(|p| p[0] == "card" && matches!(p[1], "number" | "no"));
    let last_digits = words
        .windows(2)
        .any(|p| p[0] == "last" && matches!(p[1], "4" | "four"));
    if has("otp") || (has("one") && has("time") && has("password")) {
        Some(Secret::Otp)
    } else if has("cvv") || has("cvc") || has("cvv2") {
        Some(Secret::Cvv)
    } else if has("pin") || has("mpin") {
        Some(Secret::Pin)
    } else if has("password") || has("passcode") || has("passwords") {
        Some(Secret::Password)
    } else if card_number && !last_digits {
        Some(Secret::CardNumber)
    } else {
        None
    }
}

/// Checks an outgoing reply.
///
/// Each clause (split on `. ! ? ; , :` and new lines) is blocked when it names a secret and
/// asks for it without a negation ("never share your OTP" is allowed).
///
/// # Errors
/// Returns the first [`Violation`] found.
pub fn check_reply(text: &str) -> Result<(), Violation> {
    let (_, entities) = cascadeguard_redact::redact(text);
    if entities
        .iter()
        .any(|e| e.kind == cascadeguard_redact::EntityKind::Card)
    {
        return Err(Violation::ContainsCardNumber);
    }
    let lower = text.to_lowercase();
    for clause in lower.split(['.', '!', '?', ';', ',', ':', '\n']) {
        let words: Vec<&str> = clause
            .split(|c: char| !(c.is_alphanumeric() || c == '\''))
            .filter(|w| !w.is_empty())
            .collect();
        let Some(secret) = secret_in(&words) else {
            continue;
        };
        let asks = words.iter().any(|w| REQUEST_WORDS.contains(w));
        let negated = words.iter().any(|w| NEGATIONS.contains(w));
        if asks && !negated {
            return Err(Violation::RequestsSecret(secret));
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    const CRITICAL: [&str; 8] = [
        "lost_or_stolen_card",
        "compromised_card",
        "card_payment_not_recognised",
        "cash_withdrawal_not_recognised",
        "transaction_charged_twice",
        "request_refund",
        "card_swallowed",
        "direct_debit_payment_not_recognised",
    ];

    fn repo_policy() -> Policy {
        let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../../policy/policy.yaml");
        match Policy::load(path) {
            Ok(p) => p,
            Err(e) => panic!("policy.yaml failed to load: {e}"),
        }
    }

    const MINIMAL: &str = "version: 1
actions: [answer_faq, ask_details, handoff_human]
critical_intents: [lost_or_stolen_card]
intent_actions:
  lost_or_stolen_card: handoff_human
  card_arrival: answer_faq
";

    #[test]
    fn every_critical_intent_is_critical_and_hands_off() {
        let p = repo_policy();
        for intent in CRITICAL {
            assert!(p.is_critical(intent), "{intent}");
            assert_eq!(p.action_for(intent), Some(Action::HandoffHuman), "{intent}");
        }
        assert_eq!(p.critical_intents().count(), CRITICAL.len());
    }

    #[test]
    fn repo_policy_maps_all_77_intents() {
        let p = repo_policy();
        assert_eq!(p.actions.len(), 77);
        assert_eq!(p.action_for("card_arrival"), Some(Action::AnswerFaq));
        assert_eq!(p.action_for("pending_transfer"), Some(Action::AskDetails));
        assert_eq!(
            p.action_for("reverted_card_payment?"),
            Some(Action::AskDetails)
        );
        assert!(!p.is_critical("card_arrival"));
        assert_eq!(p.action_for("not_an_intent"), None);
    }

    #[test]
    fn minimal_policy_loads() {
        assert!(Policy::from_yaml(MINIMAL).is_ok());
    }

    #[test]
    fn rejects_invalid_policies() {
        let cases = [
            (MINIMAL.replace("version: 1", "version: 2"), "version"),
            (
                MINIMAL.replace("[lost_or_stolen_card]", "[]"),
                "no critical",
            ),
            (
                MINIMAL.replace("[lost_or_stolen_card]", "[card_swallowed]"),
                "no action",
            ),
            (
                MINIMAL.replace(
                    "lost_or_stolen_card: handoff_human",
                    "lost_or_stolen_card: answer_faq",
                ),
                "handoff_human",
            ),
            (
                MINIMAL.replace(
                    "[lost_or_stolen_card]",
                    "[lost_or_stolen_card, lost_or_stolen_card]",
                ),
                "twice",
            ),
            (MINIMAL.replace("answer_faq, ", ""), "not declared"),
            (
                MINIMAL.replace("card_arrival: answer_faq", "card_arrival: refund_now"),
                "parse",
            ),
            (format!("{MINIMAL}  card_arrival: ask_details\n"), "parse"),
            (format!("{MINIMAL}extra: 1\n"), "parse"),
        ];
        for (yaml, want) in cases {
            match Policy::from_yaml(&yaml) {
                Ok(_) => panic!("accepted invalid policy ({want})"),
                Err(e) => assert!(e.to_string().contains(want), "{want}: {e}"),
            }
        }
    }

    #[test]
    fn missing_file_is_an_error() {
        assert!(matches!(
            Policy::load("/no/such/policy.yaml"),
            Err(PolicyError::Io(_))
        ));
    }

    #[test]
    fn blocks_requests_for_secrets() {
        let cases = [
            ("Please share the OTP you received.", Secret::Otp),
            ("Kindly send us your one-time password", Secret::Otp),
            ("Enter your PIN to continue", Secret::Pin),
            ("What is your CVV?", Secret::Cvv),
            ("To verify, reply with your password", Secret::Password),
            ("Please provide your full card number", Secret::CardNumber),
            ("Don't worry, just send your OTP", Secret::Otp),
            ("We need your MPIN", Secret::Pin),
        ];
        for (reply, secret) in cases {
            assert_eq!(
                check_reply(reply),
                Err(Violation::RequestsSecret(secret)),
                "{reply}"
            );
        }
    }

    #[test]
    fn blocks_full_card_number_in_reply() {
        assert_eq!(
            check_reply("Your card 4111 1111 1111 1111 is blocked."),
            Err(Violation::ContainsCardNumber)
        );
    }

    #[test]
    fn allows_safe_replies() {
        for reply in [
            "Never share your OTP, PIN or CVV with anyone.",
            "We will not ask for your password.",
            "We do not need your card number.",
            "Please confirm the last 4 digits of your card number.",
            "Your new card will arrive in 3-5 working days.",
            "You can reset your PIN in the app under Settings",
            "",
        ] {
            assert_eq!(check_reply(reply), Ok(()), "{reply}");
        }
    }

    #[test]
    fn violation_message_never_contains_reply_text() {
        let reply = "Please share OTP 482913";
        match check_reply(reply) {
            Err(v) => assert!(!v.to_string().contains("482913")),
            Ok(()) => panic!("should be blocked"),
        }
    }
}
