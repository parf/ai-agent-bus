//! SN1: a lookup refusal of the expected name is a mismatch; a daemon failure
//! is returned as itself, never as an identity it did not decide.
use agent_bus::*;
use std::time::Duration;
use tokio::io::{AsyncReadExt, AsyncWriteExt};

/// A daemon whose caller is #me@x, and whose GET /lookup answers `code`.
async fn lookup_answers(code: u16) -> String {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = format!("http://{}", listener.local_addr().unwrap());
    tokio::spawn(async move {
        loop {
            let (mut socket, _) = listener.accept().await.unwrap();
            tokio::spawn(async move {
                let mut buffer = [0; 8192];
                let n = socket.read(&mut buffer).await.unwrap_or(0);
                let request = String::from_utf8_lossy(&buffer[..n]).into_owned();
                let path = request.split_whitespace().nth(1).unwrap_or("").to_owned();
                let (status, body) = match path.split('?').next().unwrap_or("") {
                    "/identity" => (200, r#"{"protocol":1,"protocol_min":1}"#),
                    "/lookup" => (code, r#"{"error":"cause"}"#),
                    _ => (200, r##"{"you":"#me@x","realm":"x"}"##),
                };
                let head = format!(
                    "HTTP/1.1 {status} X\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                    body.len()
                );
                let _ = socket.write_all(head.as_bytes()).await;
                let _ = socket.write_all(body.as_bytes()).await;
            });
        }
    });
    address
}

#[tokio::test]
async fn sn1_lookup_refusal_is_a_mismatch_and_a_daemon_failure_is_not() {
    for (code, mismatch) in [(404, true), (403, true), (500, false), (503, false)] {
        let address = lookup_answers(code).await;
        let result = Bus::builder("#me")
            .transport(address.as_str())
            .credential("fixture")
            .timeout(Duration::from_secs(2))
            .connect()
            .await;
        match result {
            Err(BusError::IdentityMismatch { .. }) => assert!(mismatch, "lookup {code}: IdentityMismatch"),
            Err(BusError::Refusal { status, .. }) => {
                assert!(!mismatch, "lookup {code}: refusal {status}");
                assert_eq!(status, code);
            }
            Err(e) => panic!("lookup {code}: {e}"),
            Ok(_) => panic!("lookup {code}: connected"),
        }
    }
}
