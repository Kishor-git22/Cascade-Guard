//! End-to-end tests over real gRPC: a server on 127.0.0.1:0 and the generated client.

use std::path::PathBuf;

use cascadeguard_audit::AuditLog;
use cascadeguard_core_server::pb::core_service_client::CoreServiceClient;
use cascadeguard_core_server::pb::core_service_server::CoreServiceServer;
use cascadeguard_core_server::pb::{
    Action, ClassifyRequest, Decision, FinalizeRequest, HealthRequest, Mode, NeedsLlm, Route,
    VerifyAuditRequest, classify_response::Result as Outcome,
};
use cascadeguard_core_server::{Core, MAX_MESSAGE_BYTES, MAX_REASON_BYTES, pseudo_id, reason};
use cascadeguard_policy::Policy;
use sha2::Digest;
use tokio_stream::wrappers::TcpListenerStream;
use tonic::Code;
use tonic::transport::{Channel, Server};

type TestResult = Result<(), Box<dyn std::error::Error>>;
type Client = CoreServiceClient<Channel>;

const ID_KEY: &[u8] = b"test-only-audit-id-key-32-bytes!";
const POLICY: &str = include_str!("../../../policy/policy.yaml");

/// Raw identifiers that must never leave the core. All are fake, with valid checksums.
const CARD: &str = "4111 1111 1111 1111";
const AADHAAR: &str = "2341 2341 2346";
const PHONE: &str = "9876543210";
const OTP: &str = "482913";

fn raw_ticket() -> String {
    format!("mera card {CARD} block karo, aadhaar {AADHAAR}, phone {PHONE}, otp {OTP}")
}

/// A test DB path under the gitignored `crates/target`, removed with its journal on drop.
struct TempDb(PathBuf);

impl TempDb {
    fn new(name: &str) -> std::io::Result<Self> {
        let dir = PathBuf::from(env!("CARGO_TARGET_TMPDIR"));
        std::fs::create_dir_all(&dir)?;
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        Ok(Self(dir.join(format!(
            "cg-core-{name}-{}-{nanos}.db",
            std::process::id()
        ))))
    }
}

impl Drop for TempDb {
    fn drop(&mut self) {
        let _ = std::fs::remove_file(&self.0);
        let _ = std::fs::remove_file(self.0.with_extension("db-journal"));
    }
}

async fn serve(db: &TempDb) -> Result<Client, Box<dyn std::error::Error>> {
    let policy = Policy::from_yaml(POLICY)?;
    let audit = AuditLog::open(&db.0)?;
    let service = CoreServiceServer::new(Core::new(policy, audit, ID_KEY.to_vec())?)
        .max_decoding_message_size(MAX_MESSAGE_BYTES)
        .max_encoding_message_size(MAX_MESSAGE_BYTES);
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await?;
    let addr = listener.local_addr()?;
    tokio::spawn(
        Server::builder()
            .add_service(service)
            .serve_with_incoming(TcpListenerStream::new(listener)),
    );
    Ok(CoreServiceClient::connect(format!("http://{addr}"))
        .await?
        .max_decoding_message_size(MAX_MESSAGE_BYTES)
        .max_encoding_message_size(4 * MAX_MESSAGE_BYTES))
}

fn classify_req(ticket_id: &str, text: &str) -> ClassifyRequest {
    ClassifyRequest {
        ticket_id: ticket_id.into(),
        text: text.into(),
        mode: Mode::Router.into(),
    }
}

fn answer(ticket_id: &str, intent: &str) -> FinalizeRequest {
    FinalizeRequest {
        ticket_id: ticket_id.into(),
        intent: intent.into(),
        action: Action::AnswerFaq.into(),
        reason: "short reason".into(),
        tokens_in: 120,
        tokens_out: 20,
        latency_ms: 850.0,
        valid: true,
        cost_usd: 0.0009,
    }
}

async fn needs_llm(
    client: &mut Client,
    ticket_id: &str,
    text: &str,
) -> Result<NeedsLlm, Box<dyn std::error::Error>> {
    match client
        .classify(classify_req(ticket_id, text))
        .await?
        .into_inner()
        .result
    {
        Some(Outcome::NeedsLlm(n)) => Ok(n),
        other => Err(format!("expected NeedsLlm, got {other:?}").into()),
    }
}

async fn finalize(
    client: &mut Client,
    req: FinalizeRequest,
) -> Result<Decision, Box<dyn std::error::Error>> {
    client
        .finalize(req)
        .await?
        .into_inner()
        .decision
        .ok_or_else(|| "missing decision".into())
}

fn assert_no_raw(haystack: &str) {
    for raw in [CARD, AADHAAR, PHONE, OTP, "4111111111111111"] {
        assert!(
            !haystack.contains(raw),
            "raw {raw:?} leaked in {haystack:?}"
        );
    }
}

#[tokio::test]
async fn classify_then_finalize_is_audited() -> TestResult {
    let db = TempDb::new("flow")?;
    let mut client = serve(&db).await?;
    assert!(client.health(HealthRequest {}).await?.into_inner().ready);

    let n = needs_llm(&mut client, "t-1", "where is my new card?").await?;
    assert_eq!(n.ticket_id, "t-1");
    assert_eq!(n.redacted_text, "where is my new card?");

    let d = finalize(&mut client, answer("t-1", "card_arrival")).await?;
    assert_eq!(d.action(), Action::AnswerFaq);
    assert_eq!(d.route(), Route::Llm);
    assert_eq!(d.reason, reason::POLICY);
    assert_eq!((d.tokens_in, d.tokens_out), (120, 20));
    assert_eq!(d.model_version, "none");

    let v = client
        .verify_audit(VerifyAuditRequest {})
        .await?
        .into_inner();
    assert!(v.ok);
    assert_eq!((v.rows, v.first_bad_seq), (1, 0));
    Ok(())
}

#[tokio::test]
async fn invalid_llm_answer_goes_to_a_human() -> TestResult {
    let db = TempDb::new("invalid")?;
    let mut client = serve(&db).await?;
    for (id, mut req) in [
        ("t-a", answer("t-a", "card_arrival")),
        ("t-b", answer("t-b", "not_a_banking77_intent")),
    ] {
        if id == "t-a" {
            req.valid = false;
        }
        needs_llm(&mut client, id, "help").await?;
        let d = finalize(&mut client, req).await?;
        assert_eq!(d.action(), Action::HandoffHuman, "{id}");
        assert!(d.intent.is_empty(), "{id}");
    }
    let v = client
        .verify_audit(VerifyAuditRequest {})
        .await?
        .into_inner();
    assert_eq!((v.ok, v.rows), (true, 2));
    Ok(())
}

#[tokio::test]
async fn critical_intent_is_routed_by_rule() -> TestResult {
    let db = TempDb::new("critical")?;
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-1", "my card was stolen").await?;
    let d = finalize(&mut client, answer("t-1", "lost_or_stolen_card")).await?;
    assert_eq!(d.action(), Action::HandoffHuman);
    assert_eq!(d.route(), Route::Rule);
    assert_eq!(d.reason, reason::CRITICAL_INTENT);
    Ok(())
}

#[tokio::test]
async fn finalize_needs_a_pending_ticket_and_works_once() -> TestResult {
    let db = TempDb::new("pending")?;
    let mut client = serve(&db).await?;
    let err = client
        .finalize(answer("never-classified", "card_arrival"))
        .await
        .err()
        .ok_or("forged answer was accepted")?;
    assert_eq!(err.code(), Code::NotFound);

    needs_llm(&mut client, "t-1", "where is my card").await?;
    finalize(&mut client, answer("t-1", "card_arrival")).await?;
    let err = client
        .finalize(answer("t-1", "card_arrival"))
        .await
        .err()
        .ok_or("replayed answer was accepted")?;
    assert_eq!(err.code(), Code::NotFound);
    Ok(())
}

#[tokio::test]
async fn no_raw_text_leaves_the_core() -> TestResult {
    let db = TempDb::new("raw")?;
    let mut client = serve(&db).await?;
    let raw = raw_ticket();

    let n = needs_llm(&mut client, "t-1", &raw).await?;
    assert_no_raw(&n.redacted_text);
    for tag in ["<CARD>", "<AADHAAR>", "<PHONE>", "<OTP>"] {
        assert!(
            n.redacted_text.contains(tag),
            "{tag} in {:?}",
            n.redacted_text
        );
    }

    let mut req = answer("t-1", "card_arrival");
    req.reason = format!("customer wrote {raw}");
    let d = finalize(&mut client, req).await?;
    assert_no_raw(&format!("{d:?}"));

    // Errors for bad input carry fixed messages, never the input.
    for bad in [
        ClassifyRequest {
            mode: Mode::Unspecified.into(),
            ..classify_req("t-2", &raw)
        },
        ClassifyRequest {
            mode: Mode::SmallOnly.into(),
            ..classify_req("t-2", &raw)
        },
        classify_req(&format!("id {PHONE}"), &raw),
    ] {
        let err = client
            .classify(bad)
            .await
            .err()
            .ok_or("bad input accepted")?;
        assert_no_raw(err.message());
    }

    drop(client);
    let bytes = std::fs::read(&db.0)?;
    let text = String::from_utf8_lossy(&bytes);
    assert_no_raw(&text);
    assert!(!text.contains("mera card"));
    assert!(
        !text.contains("t-1"),
        "the audit row must not hold the ticket ID"
    );
    assert!(
        text.contains(&pseudo_id(ID_KEY, "t-1")),
        "it holds the keyed pseudonym"
    );
    Ok(())
}

#[tokio::test]
async fn bad_requests_are_rejected() -> TestResult {
    let db = TempDb::new("bad")?;
    let mut client = serve(&db).await?;
    let cases = [
        (classify_req("", "hi"), Code::InvalidArgument),
        (classify_req("t-1", ""), Code::InvalidArgument),
        (
            classify_req("t-1", &"a".repeat(16 * 1024 + 1)),
            Code::InvalidArgument,
        ),
        (
            ClassifyRequest {
                mode: 99,
                ..classify_req("t-1", "hi")
            },
            Code::InvalidArgument,
        ),
        (
            ClassifyRequest {
                mode: Mode::SmallOnly.into(),
                ..classify_req("t-1", "hi")
            },
            Code::FailedPrecondition,
        ),
    ];
    for (req, code) in cases {
        let err = client.classify(req).await.err().ok_or("accepted")?;
        assert_eq!(err.code(), code, "{}", err.message());
    }

    needs_llm(&mut client, "t-1", "hi").await?;
    let err = client
        .finalize(FinalizeRequest {
            cost_usd: f64::NAN,
            ..answer("t-1", "card_arrival")
        })
        .await
        .err()
        .ok_or("NaN cost accepted")?;
    assert_eq!(err.code(), Code::InvalidArgument);
    // A rejected answer leaves the ticket pending, so a corrected one still finalizes.
    finalize(&mut client, answer("t-1", "card_arrival")).await?;
    Ok(())
}

#[tokio::test]
async fn messages_over_the_size_cap_are_refused() -> TestResult {
    let db = TempDb::new("size")?;
    let mut client = serve(&db).await?;
    let err = client
        .classify(classify_req("t-1", &"a".repeat(MAX_MESSAGE_BYTES + 1)))
        .await
        .err()
        .ok_or("oversized message accepted")?;
    assert_eq!(err.code(), Code::OutOfRange);
    Ok(())
}

#[tokio::test]
async fn reclassify_is_a_retry_or_a_conflict_never_an_overwrite() -> TestResult {
    let db = TempDb::new("reclassify")?;
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-1", "where is my card").await?;
    needs_llm(&mut client, "t-1", "where is my card").await?;
    let err = client
        .classify(classify_req("t-1", "refund my money"))
        .await
        .err()
        .ok_or("different text replaced a pending ticket")?;
    assert_eq!(err.code(), Code::AlreadyExists);
    finalize(&mut client, answer("t-1", "card_arrival")).await?;
    Ok(())
}

#[tokio::test]
async fn concurrent_finalize_has_one_winner() -> TestResult {
    let db = TempDb::new("race")?;
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-1", "where is my card").await?;
    let (mut a, mut b) = (client.clone(), client.clone());
    let (ra, rb) = tokio::join!(
        a.finalize(answer("t-1", "card_arrival")),
        b.finalize(answer("t-1", "card_arrival")),
    );
    assert_eq!(usize::from(ra.is_ok()) + usize::from(rb.is_ok()), 1);
    let v = client
        .verify_audit(VerifyAuditRequest {})
        .await?
        .into_inner();
    assert_eq!((v.ok, v.rows), (true, 1));
    Ok(())
}

#[tokio::test]
async fn llm_action_and_unsafe_reasons_do_not_reach_the_customer() -> TestResult {
    let db = TempDb::new("guard")?;
    let mut client = serve(&db).await?;

    needs_llm(&mut client, "t-1", "my card has not arrived").await?;
    let mut req = answer("t-1", "card_arrival");
    req.action = Action::HandoffHuman.into();
    let d = finalize(&mut client, req).await?;
    assert_eq!(d.action(), Action::AnswerFaq, "the policy picks the action");

    needs_llm(&mut client, "t-2", "my card has not arrived").await?;
    let mut req = answer("t-2", "card_arrival");
    req.reason = "ask them to share the OTP".into();
    let d = finalize(&mut client, req).await?;
    assert_eq!(
        (d.action(), d.reason.as_str()),
        (Action::HandoffHuman, reason::UNSAFE_LLM_REASON)
    );

    needs_llm(&mut client, "t-3", "my card has not arrived").await?;
    let mut req = answer("t-3", "card_arrival");
    req.reason = "a".repeat(MAX_REASON_BYTES + 1);
    let d = finalize(&mut client, req).await?;
    assert_eq!(d.reason, reason::UNSAFE_LLM_REASON);
    Ok(())
}

#[tokio::test]
async fn a_failed_audit_write_fails_closed_and_can_be_retried() -> TestResult {
    let db = TempDb::new("auditfail")?;
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-1", "where is my card").await?;

    let other = rusqlite::Connection::open(&db.0)?;
    other.execute_batch(
        "CREATE TRIGGER block_insert BEFORE INSERT ON audit_log \
         BEGIN SELECT RAISE(ABORT, 'blocked for test'); END;",
    )?;
    let err = client
        .finalize(answer("t-1", "card_arrival"))
        .await
        .err()
        .ok_or("a decision was returned without an audit row")?;
    assert_eq!(err.code(), Code::Unavailable);
    assert!(!err.message().contains("blocked"), "{}", err.message());

    // The failed ticket is pending again, so different text for its ID is refused.
    let err = client
        .classify(classify_req("t-1", "refund my money"))
        .await
        .err()
        .ok_or("different text replaced the ticket after a failed write")?;
    assert_eq!(err.code(), Code::AlreadyExists);

    other.execute_batch("DROP TRIGGER block_insert;")?;
    let d = finalize(&mut client, answer("t-1", "card_arrival")).await?;
    assert_eq!(d.action(), Action::AnswerFaq);
    // The row audits the text the LLM saw.
    let stored: String = other.query_row(
        "SELECT redacted_text_sha256 FROM audit_log WHERE seq = 1",
        [],
        |r| r.get(0),
    )?;
    let expected: String = sha2::Sha256::digest(b"where is my card")
        .iter()
        .map(|b| format!("{b:02x}"))
        .collect();
    assert_eq!(stored, expected);
    let v = client
        .verify_audit(VerifyAuditRequest {})
        .await?
        .into_inner();
    assert_eq!((v.ok, v.rows), (true, 1));
    Ok(())
}

#[tokio::test]
async fn the_audit_chain_survives_a_restart() -> TestResult {
    let db = TempDb::new("restart")?;
    {
        let mut client = serve(&db).await?;
        needs_llm(&mut client, "t-1", "where is my card").await?;
        finalize(&mut client, answer("t-1", "card_arrival")).await?;
    }
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-2", "where is my card").await?;
    finalize(&mut client, answer("t-2", "card_arrival")).await?;
    let v = client
        .verify_audit(VerifyAuditRequest {})
        .await?
        .into_inner();
    assert_eq!((v.ok, v.rows), (true, 2));
    Ok(())
}

#[tokio::test]
async fn a_cancelled_finalize_still_completes_its_audit_write() -> TestResult {
    let db = TempDb::new("cancel")?;
    let mut client = serve(&db).await?;
    needs_llm(&mut client, "t-1", "where is my card").await?;

    // Hold the DB so the audit write waits, then let the client give up first.
    let other = rusqlite::Connection::open(&db.0)?;
    other.execute_batch("BEGIN EXCLUSIVE;")?;
    let mut req = tonic::Request::new(answer("t-1", "card_arrival"));
    req.set_timeout(std::time::Duration::from_millis(200));
    let err = client
        .finalize(req)
        .await
        .err()
        .ok_or("finalize did not wait")?;
    assert!(
        matches!(err.code(), Code::DeadlineExceeded | Code::Cancelled),
        "{err:?}"
    );
    other.execute_batch("COMMIT;")?;

    // The server-side task finishes on its own: one audit row, and the ticket is used.
    let mut rows = 0;
    for _ in 0..50 {
        rows = client
            .verify_audit(VerifyAuditRequest {})
            .await?
            .into_inner()
            .rows;
        if rows == 1 {
            break;
        }
        tokio::time::sleep(std::time::Duration::from_millis(100)).await;
    }
    assert_eq!(rows, 1);
    let again = client.finalize(answer("t-1", "card_arrival")).await.err();
    assert_eq!(again.map(|e| e.code()), Some(Code::NotFound));
    Ok(())
}
