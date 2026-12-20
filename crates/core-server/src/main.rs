//! CascadeGuard Rust core server. Settings come from the environment:
//! - `CG_CORE_ADDR`: listen address, default `127.0.0.1:50051`. A non-loopback address is
//!   refused unless `CG_CORE_ALLOW_REMOTE=1`, because the port has no TLS or caller
//!   authentication yet (#36, #37).
//! - `CG_POLICY_PATH`: default `policy/policy.yaml`.
//! - `CG_AUDIT_DB`: default `data/audit.db`, kept readable and writable by its owner only.
//! - `CG_AUDIT_ID_KEY`: required, at least 32 bytes; keys the audit pseudonym.
//!
//! Nothing here logs ticket text.

use std::net::SocketAddr;
use std::path::Path;
use std::time::Duration;

use cascadeguard_audit::AuditLog;
use cascadeguard_core_server::pb::core_service_server::CoreServiceServer;
use cascadeguard_core_server::{Core, MAX_MESSAGE_BYTES, check_addr, make_private};
use cascadeguard_policy::Policy;
use tonic::transport::Server;

/// Per-request deadline and per-connection concurrency, so slow or repeated calls (for
/// example `VerifyAudit`) cannot tie up the server.
const REQUEST_TIMEOUT: Duration = Duration::from_secs(30);
const CONCURRENCY_PER_CONNECTION: usize = 32;

fn setting(name: &str, default: &str) -> String {
    std::env::var(name).unwrap_or_else(|_| default.to_owned())
}

/// Resolves on Ctrl-C or, on Unix, SIGTERM (containers and systemd stop with SIGTERM).
async fn shutdown_signal() {
    #[cfg(unix)]
    {
        use tokio::signal::unix::{SignalKind, signal};
        match signal(SignalKind::terminate()) {
            Ok(mut term) => {
                tokio::select! {
                    _ = tokio::signal::ctrl_c() => {}
                    _ = term.recv() => {}
                }
            }
            Err(_) => {
                let _ = tokio::signal::ctrl_c().await;
            }
        }
    }
    #[cfg(not(unix))]
    {
        let _ = tokio::signal::ctrl_c().await;
    }
}

#[tokio::main]
async fn main() -> Result<(), Box<dyn std::error::Error>> {
    let addr: SocketAddr = setting("CG_CORE_ADDR", "127.0.0.1:50051").parse()?;
    check_addr(addr, setting("CG_CORE_ALLOW_REMOTE", "0") == "1")?;
    let id_key = std::env::var("CG_AUDIT_ID_KEY")
        .map_err(|_| "CG_AUDIT_ID_KEY must be set")?
        .into_bytes();
    let policy = Policy::load(setting("CG_POLICY_PATH", "policy/policy.yaml"))?;
    let db = setting("CG_AUDIT_DB", "data/audit.db");
    make_private(Path::new(&db))?;
    let audit = AuditLog::open(&db)?;
    let service = CoreServiceServer::new(Core::new(policy, audit, id_key)?)
        .max_decoding_message_size(MAX_MESSAGE_BYTES)
        .max_encoding_message_size(MAX_MESSAGE_BYTES);
    eprintln!("cascadeguard core listening on {addr}");
    Server::builder()
        .timeout(REQUEST_TIMEOUT)
        .concurrency_limit_per_connection(CONCURRENCY_PER_CONNECTION)
        .add_service(service)
        .serve_with_shutdown(addr, shutdown_signal())
        .await?;
    Ok(())
}
