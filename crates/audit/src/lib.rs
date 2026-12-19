//! Append-only, hash-chained audit log (`docs/design.md` §7, threat model B4).
//!
//! Each row stores `hash = sha256(prev_hash || canonical_json(row without hash))`, so editing,
//! removing or reordering any row breaks the chain and [`AuditLog::verify_chain`] names the first
//! broken row. Only the SHA-256 of the redacted text is stored, never the text itself.
//! Truncating the newest rows is not detected until the chain head is anchored outside the DB (#71).

use std::fmt;
use std::path::Path;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use rusqlite::types::ValueRef;
use rusqlite::{Connection, OptionalExtension, Row, TransactionBehavior, params};
use serde_json::{Value, json};
use sha2::{Digest, Sha256};

/// `prev_hash` of the first row.
pub const GENESIS_HASH: &str = "0000000000000000000000000000000000000000000000000000000000000000";

const MAX_PSEUDO_ID_LEN: usize = 64;

/// Largest decision accepted, as canonical JSON bytes.
pub const MAX_DECISION_BYTES: usize = 8 * 1024;

/// How long a writer waits for another handle's transaction before failing.
const BUSY_TIMEOUT: Duration = Duration::from_secs(5);

const SCHEMA: &str = "
CREATE TABLE IF NOT EXISTS audit_log (
    seq                  INTEGER PRIMARY KEY,
    ts_ms                INTEGER NOT NULL,
    ticket_pseudo_id     TEXT NOT NULL,
    redacted_text_sha256 TEXT NOT NULL,
    decision_json        TEXT NOT NULL,
    prev_hash            TEXT NOT NULL,
    hash                 TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS audit_log_no_update BEFORE UPDATE ON audit_log
BEGIN SELECT RAISE(ABORT, 'audit_log is append-only'); END;
CREATE TRIGGER IF NOT EXISTS audit_log_no_delete BEFORE DELETE ON audit_log
BEGIN SELECT RAISE(ABORT, 'audit_log is append-only'); END;
";

/// An error from the audit log. Messages never include stored values or ticket text.
#[derive(Debug)]
pub enum AuditError {
    /// The ticket pseudo ID is empty, longer than 64 bytes, or not `[A-Za-z0-9_-]`.
    InvalidPseudoId,
    /// The decision is not a JSON object.
    InvalidDecision,
    /// The decision is larger than [`MAX_DECISION_BYTES`].
    DecisionTooLarge,
    /// The system clock is before 1970 or past the year 292 million.
    Clock,
    /// The `seq` column reached its maximum.
    SeqOverflow,
    /// SQLite failed.
    Db(rusqlite::Error),
}

impl fmt::Display for AuditError {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        match self {
            Self::InvalidPseudoId => {
                f.write_str("ticket pseudo id must be 1-64 characters of [A-Za-z0-9_-]")
            }
            Self::InvalidDecision => f.write_str("decision must be a JSON object"),
            Self::DecisionTooLarge => write!(f, "decision exceeds {MAX_DECISION_BYTES} bytes"),
            Self::Clock => f.write_str("system clock is out of range"),
            Self::SeqOverflow => f.write_str("audit sequence number overflowed"),
            Self::Db(e) => write!(f, "audit database error: {e}"),
        }
    }
}

impl std::error::Error for AuditError {
    fn source(&self) -> Option<&(dyn std::error::Error + 'static)> {
        match self {
            Self::Db(e) => Some(e),
            _ => None,
        }
    }
}

impl From<rusqlite::Error> for AuditError {
    fn from(e: rusqlite::Error) -> Self {
        Self::Db(e)
    }
}

/// One stored audit row.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Entry {
    /// Position in the chain, starting at 1 with no gaps.
    pub seq: i64,
    /// Append time, Unix milliseconds.
    pub ts_ms: i64,
    /// Caller-derived pseudonymous ticket ID.
    pub ticket_pseudo_id: String,
    /// Lowercase hex SHA-256 of the redacted ticket text.
    pub redacted_text_sha256: String,
    /// Canonical JSON: keys sorted, no whitespace.
    pub decision_json: String,
    /// The previous row's `hash`, or [`GENESIS_HASH`] for the first row.
    pub prev_hash: String,
    /// `sha256(prev_hash || canonical_json(row without hash))`, lowercase hex.
    pub hash: String,
}

/// Why the chain is broken at a row.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum BreakReason {
    /// `seq` does not follow the previous row (a row is missing or the order changed).
    SeqGap,
    /// `prev_hash` is not the previous row's `hash`.
    PrevHashMismatch,
    /// `hash` does not match the row's contents.
    HashMismatch,
    /// A column holds a value of the wrong type, so the row cannot be read as written.
    Malformed,
}

/// The result of [`AuditLog::verify_chain`].
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum ChainStatus {
    /// Every row checks out. `head` is the last row's hash, or [`GENESIS_HASH`] when empty.
    Valid { rows: u64, head: String },
    /// The first broken row.
    Broken { seq: i64, reason: BreakReason },
}

/// The audit log, backed by one SQLite database.
pub struct AuditLog {
    conn: Connection,
}

impl AuditLog {
    /// Opens or creates the log at `path`.
    pub fn open(path: impl AsRef<Path>) -> Result<Self, AuditError> {
        Self::init(Connection::open(path)?)
    }

    /// An in-memory log, for tests.
    pub fn open_in_memory() -> Result<Self, AuditError> {
        Self::init(Connection::open_in_memory()?)
    }

    fn init(conn: Connection) -> Result<Self, AuditError> {
        conn.busy_timeout(BUSY_TIMEOUT)?;
        conn.execute_batch(SCHEMA)?;
        Ok(Self { conn })
    }

    /// Appends a decision. `redacted_text` must already be redacted; only its SHA-256 is stored.
    ///
    /// `ticket_pseudo_id` must be derived by the caller (a UUID or keyed hash), never a raw
    /// customer identifier: the charset check cannot tell a phone number from an ID.
    /// `decision` must hold only labels, scores, routes and versions, never ticket text,
    /// because it is stored as is.
    pub fn append(
        &mut self,
        ticket_pseudo_id: &str,
        redacted_text: &str,
        decision: &Value,
    ) -> Result<Entry, AuditError> {
        if !valid_pseudo_id(ticket_pseudo_id) {
            return Err(AuditError::InvalidPseudoId);
        }
        if !decision.is_object() {
            return Err(AuditError::InvalidDecision);
        }
        let decision_json = decision.to_string();
        if decision_json.len() > MAX_DECISION_BYTES {
            return Err(AuditError::DecisionTooLarge);
        }
        let ts_ms = now_ms()?;
        let tx = self
            .conn
            .transaction_with_behavior(TransactionBehavior::Immediate)?;
        let last: Option<(i64, String)> = tx
            .query_row(
                "SELECT seq, hash FROM audit_log ORDER BY seq DESC LIMIT 1",
                [],
                |r| Ok((r.get(0)?, r.get(1)?)),
            )
            .optional()?;
        let (seq, prev_hash) = match last {
            Some((s, h)) => (s.checked_add(1).ok_or(AuditError::SeqOverflow)?, h),
            None => (1, GENESIS_HASH.to_owned()),
        };
        let mut entry = Entry {
            seq,
            ts_ms,
            ticket_pseudo_id: ticket_pseudo_id.to_owned(),
            redacted_text_sha256: sha256_hex(redacted_text.as_bytes()),
            decision_json,
            prev_hash,
            hash: String::new(),
        };
        entry.hash = row_hash(&entry);
        tx.execute(
            "INSERT INTO audit_log (seq, ts_ms, ticket_pseudo_id, redacted_text_sha256, \
             decision_json, prev_hash, hash) VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)",
            params![
                entry.seq,
                entry.ts_ms,
                entry.ticket_pseudo_id,
                entry.redacted_text_sha256,
                entry.decision_json,
                entry.prev_hash,
                entry.hash,
            ],
        )?;
        tx.commit()?;
        Ok(entry)
    }

    /// Recomputes every row in `seq` order and reports the first break.
    pub fn verify_chain(&self) -> Result<ChainStatus, AuditError> {
        let mut stmt = self.conn.prepare(
            "SELECT seq, ts_ms, ticket_pseudo_id, redacted_text_sha256, decision_json, \
             prev_hash, hash FROM audit_log ORDER BY seq",
        )?;
        let mut rows = stmt.query([])?;
        let mut expected_seq: i64 = 1;
        let mut prev = GENESIS_HASH.to_owned();
        let mut count: u64 = 0;
        while let Some(row) = rows.next()? {
            let e = match read_entry(row) {
                Some(e) => e,
                None => {
                    let seq = match row.get_ref(0)? {
                        ValueRef::Integer(n) => n,
                        _ => expected_seq,
                    };
                    return Ok(ChainStatus::Broken {
                        seq,
                        reason: BreakReason::Malformed,
                    });
                }
            };
            let reason = if e.seq != expected_seq {
                Some(BreakReason::SeqGap)
            } else if e.prev_hash != prev {
                Some(BreakReason::PrevHashMismatch)
            } else if row_hash(&e) != e.hash {
                Some(BreakReason::HashMismatch)
            } else {
                None
            };
            if let Some(reason) = reason {
                return Ok(ChainStatus::Broken { seq: e.seq, reason });
            }
            expected_seq = expected_seq.checked_add(1).ok_or(AuditError::SeqOverflow)?;
            count += 1;
            prev = e.hash;
        }
        Ok(ChainStatus::Valid {
            rows: count,
            head: prev,
        })
    }
}

/// Reads a row only if every column has the type it was written with; `None` means tampered.
fn read_entry(row: &Row<'_>) -> Option<Entry> {
    let int = |i| match row.get_ref(i) {
        Ok(ValueRef::Integer(n)) => Some(n),
        _ => None,
    };
    let text = |i| match row.get_ref(i) {
        Ok(ValueRef::Text(t)) => std::str::from_utf8(t).ok().map(str::to_owned),
        _ => None,
    };
    Some(Entry {
        seq: int(0)?,
        ts_ms: int(1)?,
        ticket_pseudo_id: text(2)?,
        redacted_text_sha256: text(3)?,
        decision_json: text(4)?,
        prev_hash: text(5)?,
        hash: text(6)?,
    })
}

/// `sha256(prev_hash || canonical_json(row without hash))`, lowercase hex.
fn row_hash(e: &Entry) -> String {
    let mut h = Sha256::new();
    h.update(e.prev_hash.as_bytes());
    h.update(canonical_json(e).as_bytes());
    hex(&h.finalize())
}

/// The row without `hash`, as JSON with sorted keys and no whitespace. The decision is embedded
/// as a string, exactly as stored, so verification does not depend on re-parsing it.
fn canonical_json(e: &Entry) -> String {
    json!({
        "decision_json": e.decision_json,
        "prev_hash": e.prev_hash,
        "redacted_text_sha256": e.redacted_text_sha256,
        "seq": e.seq,
        "ticket_pseudo_id": e.ticket_pseudo_id,
        "ts_ms": e.ts_ms,
    })
    .to_string()
}

fn sha256_hex(data: &[u8]) -> String {
    hex(&Sha256::digest(data))
}

fn hex(bytes: &[u8]) -> String {
    const DIGITS: &[u8; 16] = b"0123456789abcdef";
    let mut s = String::with_capacity(bytes.len() * 2);
    for &b in bytes {
        s.push(char::from(DIGITS[usize::from(b >> 4)]));
        s.push(char::from(DIGITS[usize::from(b & 0x0f)]));
    }
    s
}

fn valid_pseudo_id(id: &str) -> bool {
    !id.is_empty()
        && id.len() <= MAX_PSEUDO_ID_LEN
        && id
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b == b'_' || b == b'-')
}

fn now_ms() -> Result<i64, AuditError> {
    let d = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_err(|_| AuditError::Clock)?;
    i64::try_from(d.as_millis()).map_err(|_| AuditError::Clock)
}

#[cfg(test)]
mod tests {
    use super::*;

    type TestResult = Result<(), Box<dyn std::error::Error>>;

    fn decision(intent: &str) -> Value {
        json!({"intent": intent, "action": "answer_faq", "route": "small", "confidence": 0.93})
    }

    fn filled(n: usize) -> Result<AuditLog, AuditError> {
        let mut log = AuditLog::open_in_memory()?;
        for i in 0..n {
            log.append(
                &format!("t-{i}"),
                "my card <CARD> is blocked",
                &decision("card_lost"),
            )?;
        }
        Ok(log)
    }

    /// Edits a stored row behind the triggers' back, as an attacker with file access could.
    fn tamper(log: &AuditLog, sql: &str) -> TestResult {
        log.conn.execute_batch(&format!(
            "DROP TRIGGER audit_log_no_update; DROP TRIGGER audit_log_no_delete; {sql}"
        ))?;
        Ok(())
    }

    /// A test DB path that is removed, with its journal, when dropped, even if the test fails.
    struct TempDb(std::path::PathBuf);

    impl TempDb {
        /// Under the gitignored `crates/target`, not the shared system temp directory.
        fn new(name: &str) -> Result<Self, Box<dyn std::error::Error>> {
            let dir =
                std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../target/audit-test-tmp");
            std::fs::create_dir_all(&dir)?;
            Ok(Self(dir.join(format!(
                "cg-audit-{name}-{}-{}.db",
                std::process::id(),
                now_ms()?
            ))))
        }
    }

    impl Drop for TempDb {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(&self.0);
            let _ = std::fs::remove_file(self.0.with_extension("db-journal"));
        }
    }

    fn broken(log: &AuditLog) -> Result<(i64, BreakReason), Box<dyn std::error::Error>> {
        match log.verify_chain()? {
            ChainStatus::Broken { seq, reason } => Ok((seq, reason)),
            ChainStatus::Valid { .. } => Err("tampering was not detected".into()),
        }
    }

    #[test]
    fn empty_chain_is_valid() -> TestResult {
        let log = AuditLog::open_in_memory()?;
        assert_eq!(
            log.verify_chain()?,
            ChainStatus::Valid {
                rows: 0,
                head: GENESIS_HASH.to_owned()
            }
        );
        Ok(())
    }

    #[test]
    fn rows_link_to_each_other_and_verify() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        let a = log.append("t-1", "hello <PHONE>", &decision("card_lost"))?;
        let b = log.append("t-2", "refund please", &decision("refund"))?;
        assert_eq!((a.seq, b.seq), (1, 2));
        assert_eq!(a.prev_hash, GENESIS_HASH);
        assert_eq!(b.prev_hash, a.hash);
        assert_eq!(a.hash.len(), 64);
        assert_eq!(
            log.verify_chain()?,
            ChainStatus::Valid {
                rows: 2,
                head: b.hash
            }
        );
        Ok(())
    }

    #[test]
    fn hash_matches_the_spec_formula() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        let e = log.append("t-1", "x", &json!({"b": 1, "a": 2}))?;
        assert_eq!(e.decision_json, r#"{"a":2,"b":1}"#);
        let body = format!(
            r#"{{"decision_json":"{{\"a\":2,\"b\":1}}","prev_hash":"{GENESIS_HASH}","redacted_text_sha256":"{}","seq":1,"ticket_pseudo_id":"t-1","ts_ms":{}}}"#,
            sha256_hex(b"x"),
            e.ts_ms
        );
        assert_eq!(canonical_json(&e), body);
        assert_eq!(
            e.hash,
            sha256_hex(format!("{GENESIS_HASH}{body}").as_bytes())
        );
        Ok(())
    }

    #[test]
    fn key_order_does_not_change_the_stored_decision() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        let a: Value = serde_json::from_str(r#"{"route":"llm","intent":"refund"}"#)?;
        let b: Value = serde_json::from_str(r#"{"intent":"refund","route":"llm"}"#)?;
        let ea = log.append("t-1", "x", &a)?;
        let eb = log.append("t-2", "x", &b)?;
        assert_eq!(ea.decision_json, eb.decision_json);
        Ok(())
    }

    #[test]
    fn tampering_with_any_field_is_detected() -> TestResult {
        let edits = [
            (
                "decision_json = '{\"intent\":\"refund\"}'",
                BreakReason::HashMismatch,
            ),
            ("ts_ms = ts_ms + 1", BreakReason::HashMismatch),
            ("ticket_pseudo_id = 't-x'", BreakReason::HashMismatch),
            ("redacted_text_sha256 = '00'", BreakReason::HashMismatch),
            ("prev_hash = '11'", BreakReason::PrevHashMismatch),
        ];
        for (set, reason) in edits {
            let log = filled(5)?;
            tamper(&log, &format!("UPDATE audit_log SET {set} WHERE seq = 3;"))?;
            assert_eq!(broken(&log)?, (3, reason), "{set}");
        }
        Ok(())
    }

    #[test]
    fn replacing_a_hash_is_detected() -> TestResult {
        let log = filled(5)?;
        tamper(
            &log,
            &format!("UPDATE audit_log SET hash = '{GENESIS_HASH}' WHERE seq = 3;"),
        )?;
        assert_eq!(broken(&log)?, (3, BreakReason::HashMismatch));
        Ok(())
    }

    #[test]
    fn deleting_the_first_row_is_detected() -> TestResult {
        let log = filled(3)?;
        tamper(&log, "DELETE FROM audit_log WHERE seq = 1;")?;
        assert_eq!(broken(&log)?, (2, BreakReason::SeqGap));
        Ok(())
    }

    #[test]
    fn wrong_column_types_are_reported_as_malformed() -> TestResult {
        for set in ["ts_ms = 'abc'", "hash = X'00ff'", "decision_json = X'ff'"] {
            let log = filled(5)?;
            tamper(&log, &format!("UPDATE audit_log SET {set} WHERE seq = 3;"))?;
            assert_eq!(broken(&log)?, (3, BreakReason::Malformed), "{set}");
        }
        Ok(())
    }

    /// Known limit, closed by #71: removing the newest rows leaves a valid, shorter chain.
    #[test]
    fn truncating_the_newest_row_is_not_detected_yet() -> TestResult {
        let log = filled(3)?;
        tamper(&log, "DELETE FROM audit_log WHERE seq = 3;")?;
        assert!(matches!(
            log.verify_chain()?,
            ChainStatus::Valid { rows: 2, .. }
        ));
        Ok(())
    }

    #[test]
    fn two_handles_on_one_file_keep_one_chain() -> TestResult {
        let db = TempDb::new("two")?;
        let path = db.0.clone();
        AuditLog::open(&path)?;
        let writers: Vec<_> = (0..2)
            .map(|w| {
                let path = path.clone();
                std::thread::spawn(move || -> Result<(), AuditError> {
                    let mut log = AuditLog::open(&path)?;
                    for i in 0..50 {
                        log.append(&format!("w{w}-{i}"), "x", &decision("refund"))?;
                    }
                    Ok(())
                })
            })
            .collect();
        for h in writers {
            h.join().map_err(|_| "writer panicked")??;
        }
        let status = AuditLog::open(&path)?.verify_chain()?;
        assert!(
            matches!(status, ChainStatus::Valid { rows: 100, .. }),
            "{status:?}"
        );
        Ok(())
    }

    #[test]
    fn nested_and_float_decisions_round_trip() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        log.append(
            "t-1",
            "x",
            &json!({"pred_set": ["a", "b"], "scores": {"z": 0.1, "a": 1e-7}, "cost_usd": 0.000123}),
        )?;
        assert!(matches!(
            log.verify_chain()?,
            ChainStatus::Valid { rows: 1, .. }
        ));
        Ok(())
    }

    #[test]
    fn oversized_decisions_are_rejected() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        let big = json!({"reason": "a".repeat(MAX_DECISION_BYTES)});
        assert!(matches!(
            log.append("t-1", "x", &big),
            Err(AuditError::DecisionTooLarge)
        ));
        assert!(matches!(
            log.verify_chain()?,
            ChainStatus::Valid { rows: 0, .. }
        ));
        Ok(())
    }

    #[test]
    fn deleting_a_middle_row_is_detected() -> TestResult {
        let log = filled(5)?;
        tamper(&log, "DELETE FROM audit_log WHERE seq = 2;")?;
        assert_eq!(broken(&log)?, (3, BreakReason::SeqGap));
        Ok(())
    }

    #[test]
    fn renumbering_after_a_delete_is_detected() -> TestResult {
        let log = filled(5)?;
        tamper(
            &log,
            "DELETE FROM audit_log WHERE seq = 2; UPDATE audit_log SET seq = seq - 1 WHERE seq > 2;",
        )?;
        assert_eq!(broken(&log)?, (2, BreakReason::PrevHashMismatch));
        Ok(())
    }

    #[test]
    fn swapping_two_rows_is_detected() -> TestResult {
        let log = filled(5)?;
        tamper(
            &log,
            "UPDATE audit_log SET seq = -1 WHERE seq = 2; \
             UPDATE audit_log SET seq = 2 WHERE seq = 3; \
             UPDATE audit_log SET seq = 3 WHERE seq = -1;",
        )?;
        assert_eq!(broken(&log)?, (2, BreakReason::PrevHashMismatch));
        Ok(())
    }

    #[test]
    fn triggers_reject_update_and_delete() -> TestResult {
        let log = filled(2)?;
        for sql in [
            "UPDATE audit_log SET ts_ms = 0 WHERE seq = 1",
            "DELETE FROM audit_log WHERE seq = 1",
        ] {
            let err = log
                .conn
                .execute(sql, [])
                .err()
                .ok_or("statement succeeded")?;
            assert!(err.to_string().contains("append-only"), "{err}");
        }
        assert!(matches!(
            log.verify_chain()?,
            ChainStatus::Valid { rows: 2, .. }
        ));
        Ok(())
    }

    #[test]
    fn text_is_stored_only_as_a_hash() -> TestResult {
        let db = TempDb::new("text")?;
        let path = db.0.clone();
        let text = "mera card <CARD> block karo, otp <OTP>";
        {
            let mut log = AuditLog::open(&path)?;
            log.append("t-1", text, &decision("card_lost"))?;
        }
        let bytes = std::fs::read(&path)?;
        let haystack = String::from_utf8_lossy(&bytes);
        assert!(!haystack.contains("mera card"));
        assert!(!haystack.contains("<CARD>"));
        assert!(haystack.contains(&sha256_hex(text.as_bytes())));
        Ok(())
    }

    #[test]
    fn chain_continues_after_reopening() -> TestResult {
        let db = TempDb::new("reopen")?;
        let path = db.0.clone();
        let first = {
            let mut log = AuditLog::open(&path)?;
            log.append("t-1", "a", &decision("refund"))?
        };
        let status = {
            let mut log = AuditLog::open(&path)?;
            let second = log.append("t-2", "b", &decision("refund"))?;
            assert_eq!(second.prev_hash, first.hash);
            log.verify_chain()?
        };
        assert!(matches!(status, ChainStatus::Valid { rows: 2, .. }));
        Ok(())
    }

    #[test]
    fn bad_inputs_are_rejected_without_writing() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        let long = "a".repeat(65);
        for id in ["", "9876543210 x", "a@b.com", "राम", long.as_str()] {
            assert!(matches!(
                log.append(id, "x", &decision("refund")),
                Err(AuditError::InvalidPseudoId)
            ));
        }
        assert!(
            log.append(&"a".repeat(64), "x", &decision("refund"))
                .is_ok()
        );
        assert!(matches!(
            log.append("t-1", "x", &json!(["not", "an", "object"])),
            Err(AuditError::InvalidDecision)
        ));
        assert!(matches!(
            log.verify_chain()?,
            ChainStatus::Valid { rows: 1, .. }
        ));
        Ok(())
    }

    #[test]
    fn database_errors_do_not_echo_stored_values() -> TestResult {
        let mut log = AuditLog::open_in_memory()?;
        log.append("t-marker", "x", &json!({"intent": "MARKER_VALUE_42"}))?;
        let err = log
            .conn
            .execute(
                "UPDATE audit_log SET decision_json = ?1 WHERE seq = 1",
                ["NEW_MARKER_99"],
            )
            .err()
            .ok_or("update succeeded")?;
        let msg = AuditError::Db(err).to_string();
        for marker in ["MARKER_VALUE_42", "NEW_MARKER_99", "t-marker"] {
            assert!(!msg.contains(marker), "{msg}");
        }
        Ok(())
    }

    #[test]
    fn hex_encodes_lowercase() {
        assert_eq!(hex(&[0x00, 0x0f, 0xa5, 0xff]), "000fa5ff");
        assert_eq!(
            sha256_hex(b"abc"),
            "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
        );
    }

    mod props {
        use super::*;
        use proptest::prelude::*;

        proptest! {
            #![proptest_config(ProptestConfig::with_cases(64))]

            /// Any chain verifies; editing any one row's decision breaks it at that row.
            #[test]
            fn any_single_edit_is_detected(
                intents in prop::collection::vec("[a-z_]{1,20}", 1..30),
                pick in any::<prop::sample::Index>(),
                new_intent in "[A-Z]{1,8}",
            ) {
                let mut log = AuditLog::open_in_memory().map_err(|e| TestCaseError::fail(e.to_string()))?;
                for (i, intent) in intents.iter().enumerate() {
                    log.append(&format!("t-{i}"), intent, &decision(intent))
                        .map_err(|e| TestCaseError::fail(e.to_string()))?;
                }
                let rows = intents.len() as u64;
                let valid = matches!(log.verify_chain(), Ok(ChainStatus::Valid { rows: r, .. }) if r == rows);
                prop_assert!(valid);
                let seq = i64::try_from(pick.index(intents.len())).unwrap_or(0) + 1;
                tamper(&log, &format!(
                    "UPDATE audit_log SET decision_json = '{{\"intent\":\"{new_intent}\"}}' WHERE seq = {seq};"
                )).map_err(|e| TestCaseError::fail(e.to_string()))?;
                let got = broken(&log).map_err(|e| TestCaseError::fail(e.to_string()))?;
                prop_assert_eq!(got, (seq, BreakReason::HashMismatch));
            }
        }
    }
}
