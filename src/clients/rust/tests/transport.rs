mod common;
use common::{SocketDir, bind};
use agent_bus::*;
use sha2::{Digest, Sha256};
use std::{
    sync::{
        Arc,
        atomic::{AtomicUsize, Ordering},
    },
    time::Duration,
};
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};
async fn status<S: AsyncRead + AsyncWrite + Unpin>(mut socket: S, count: Arc<AtomicUsize>) {
    let mut buffer = [0; 4096];
    if let Ok(n) = socket.read(&mut buffer).await {
        if n == 0 {
            return;
        }
        let text = String::from_utf8_lossy(&buffer[..n]).to_lowercase();
        assert!(text.contains("x-agent-bus-token: token-secret"));
        count.fetch_add(1, Ordering::SeqCst);
        let body: &[u8] = if text.starts_with("get /identity ") {
            b"{\"protocol\":1,\"protocol_min\":1}"
        } else {
            b"{\"you\":\"#worker\"}"
        };
        let head = format!("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n", body.len());
        socket.write_all(head.as_bytes()).await.unwrap();
        socket.write_all(body).await.unwrap();
    }
}
#[tokio::test]
async fn pinned_tls_accepts_exact_certificate_and_rejects_before_credentials() {
    let generated = rcgen::generate_simple_self_signed(vec!["localhost".into()]).unwrap();
    let der = generated.cert.der().clone();
    let hash = Sha256::digest(der.as_ref());
    let pin = format!(
        "sha256:{}",
        hash.iter()
            .map(|n| format!("{n:02X}"))
            .collect::<Vec<_>>()
            .join(":")
    );
    let key = rustls::pki_types::PrivateKeyDer::Pkcs8(rustls::pki_types::PrivatePkcs8KeyDer::from(
        generated.signing_key.serialize_der(),
    ));
    let config = rustls::ServerConfig::builder_with_provider(Arc::new(
        rustls::crypto::ring::default_provider(),
    ))
    .with_safe_default_protocol_versions()
    .unwrap()
    .with_no_client_auth()
    .with_single_cert(vec![der], key)
    .unwrap();
    let acceptor = tokio_rustls::TlsAcceptor::from(Arc::new(config));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = format!(
        "https://localhost:{}",
        listener.local_addr().unwrap().port()
    );
    let count = Arc::new(AtomicUsize::new(0));
    let received = count.clone();
    tokio::spawn(async move {
        loop {
            let (socket, _) = listener.accept().await.unwrap();
            let acceptor = acceptor.clone();
            let count = received.clone();
            tokio::spawn(async move {
                if let Ok(socket) = acceptor.accept(socket).await {
                    status(socket, count).await;
                }
            });
        }
    });
    let bus = Bus::builder("#worker")
        .transport(&address)
        .credential("token-secret")
        .tls_fingerprint(&pin)
        .connect()
        .await
        .unwrap();
    assert_eq!(count.load(Ordering::SeqCst), 2, "status, then the identity that carries the protocol");
    bus.close().await.unwrap();
    let result = Bus::builder("#worker")
        .transport(&address)
        .credential("token-secret")
        .tls_fingerprint("00".repeat(32))
        .connect()
        .await;
    assert!(matches!(result, Err(BusError::Transport(_))));
    assert_eq!(
        count.load(Ordering::SeqCst),
        2,
        "wrong pin transmitted HTTP credentials"
    );
    let result = Bus::builder("#other")
        .transport(&address)
        .credential("token-secret")
        .tls_fingerprint(&pin)
        .connect()
        .await;
    assert!(matches!(result, Err(BusError::IdentityMismatch { .. })));
}
#[tokio::test]
async fn unix_socket_uses_same_authenticated_http_contract() {
    let directory = SocketDir::new();
    let path = directory.0.join("bus.sock");
    let listener = bind(path.clone());
    let count = Arc::new(AtomicUsize::new(0));
    let received = count.clone();
    let server = tokio::spawn(async move {
        for _ in 0..2 {
            let (socket, _) = listener.accept().await.unwrap();
            status(socket, received.clone()).await;
        }
    });
    let bus = Bus::builder("#worker")
        .unix_socket(&path)
        .credential("token-secret")
        .timeout(Duration::from_secs(1))
        .connect()
        .await
        .unwrap();
    assert_eq!(count.load(Ordering::SeqCst), 2);
    bus.close().await.unwrap();
    server.await.unwrap();
}

async fn loss_fixture() -> (Bus, Arc<AtomicUsize>, Arc<AtomicUsize>) {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let address = format!("http://{}", listener.local_addr().unwrap());
    let writes = Arc::new(AtomicUsize::new(0));
    let takes = Arc::new(AtomicUsize::new(0));
    let write_count = writes.clone();
    let take_count = takes.clone();
    tokio::spawn(async move {
        loop {
            let (mut socket, _) = listener.accept().await.unwrap();
            let writes = write_count.clone();
            let takes = take_count.clone();
            tokio::spawn(async move {
                let mut buffer = Vec::new();
                let mut chunk = [0; 4096];
                loop {
                    let n = socket.read(&mut chunk).await.unwrap();
                    if n == 0 {
                        return;
                    }
                    buffer.extend_from_slice(&chunk[..n]);
                    if let Some(end) = buffer.windows(4).position(|x| x == b"\r\n\r\n") {
                        let headers = String::from_utf8_lossy(&buffer[..end]).to_lowercase();
                        let length = headers
                            .lines()
                            .find_map(|line| {
                                line.strip_prefix("content-length:")
                                    .and_then(|n| n.trim().parse::<usize>().ok())
                            })
                            .unwrap_or(0);
                        if buffer.len() >= end + 4 + length {
                            break;
                        }
                    }
                }
                let request = String::from_utf8_lossy(&buffer);
                if request.starts_with("GET /identity ") {
                    let body = b"{\"protocol\":1,\"protocol_min\":1}";
                    socket.write_all(format!("HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n", body.len()).as_bytes()).await.unwrap();
                    socket.write_all(body).await.unwrap();
                } else if request.starts_with("GET /status ") {
                    socket.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 17\r\nConnection: close\r\n\r\n{\"you\":\"#worker\"}").await.unwrap();
                } else if request.starts_with("POST /try-lock") {
                    let body = b"{\"record\":\"jobs\",\"name\":\"build\",\"holder\":\"#worker\"}";
                    socket.write_all(format!("HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",body.len()).as_bytes()).await.unwrap();
                    socket.write_all(body).await.unwrap();
                } else if request.starts_with("GET /consume") {
                    takes.fetch_add(1, Ordering::SeqCst);
                    // The message was taken but its response body is truncated.
                    socket.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 100\r\nConnection: close\r\n\r\n{\"message_id\":").await.unwrap();
                } else if request.starts_with("POST ") {
                    writes.fetch_add(1, Ordering::SeqCst);
                    // Request body arrived in full; drop before confirming its outcome.
                }
            });
        }
    });
    let bus = Bus::builder("#worker")
        .transport(address)
        .credential("token-secret")
        .timeout(Duration::from_millis(300))
        .connect()
        .await
        .unwrap();
    (bus, writes, takes)
}
#[tokio::test]
async fn lost_write_and_consume_responses_are_uncertain_and_never_replayed() {
    let (bus, writes, takes) = loss_fixture().await;
    assert!(matches!(
        bus.send("#worker", "write", SendOptions::default()).await,
        Err(BusError::UncertainOutcome { .. })
    ));
    assert_eq!(writes.load(Ordering::SeqCst), 1);
    assert!(matches!(
        bus.consume(ConsumeOptions {
            wait: Duration::ZERO,
            ..Default::default()
        })
        .await,
        Err(BusError::UncertainOutcome { .. })
    ));
    assert_eq!(takes.load(Ordering::SeqCst), 1);
    assert!(matches!(
        bus.record("jobs").unwrap().lookup().await,
        Err(BusError::Transport(_))
    ));
    bus.close().await.unwrap();
}
#[tokio::test]
async fn leases_retire_after_uncertain_release_or_extend() {
    let (bus, writes, _) = loss_fixture().await;
    let locks = bus.record("jobs").unwrap().locks();
    let mut lease = locks
        .try_acquire("build", Duration::from_secs(2))
        .await
        .unwrap();
    assert!(matches!(
        lease.release().await,
        Err(BusError::UncertainOutcome { .. })
    ));
    assert!(matches!(
        lease.release().await,
        Err(BusError::Validation(_))
    ));
    assert_eq!(
        writes.load(Ordering::SeqCst),
        1,
        "lease replayed an uncertain release"
    );
    let mut lease = locks
        .try_acquire("build", Duration::from_secs(2))
        .await
        .unwrap();
    assert!(matches!(
        lease.extend(Duration::from_secs(1)).await,
        Err(BusError::UncertainOutcome { .. })
    ));
    assert!(matches!(
        lease.release().await,
        Err(BusError::Validation(_))
    ));
    assert_eq!(
        writes.load(Ordering::SeqCst),
        2,
        "lease mutated a hold after an uncertain extend"
    );
    bus.close().await.unwrap();
}

// The environment is a process's own, so the calls run in a child: this same test, told where to call.
#[tokio::test]
async fn loopback_is_direct_whatever_proxy_the_environment_names() {
    const TO: &str = "AB_TEST_PROXY_TO";
    if let Ok(to) = std::env::var(TO) {
        for address in to.split(' ') {
            if let Ok(bus) = Bus::builder("#worker")
                .transport(address)
                .credential("token-secret")
                .timeout(Duration::from_millis(500))
                .connect()
                .await
            {
                let _ = bus.status().await;
            }
        }
        return;
    }
    let serve = |listener: tokio::net::TcpListener| {
        let count = Arc::new(AtomicUsize::new(0));
        let seen = count.clone();
        tokio::spawn(async move {
            while let Ok((socket, _)) = listener.accept().await {
                tokio::spawn(status(socket, seen.clone()));
            }
        });
        count
    };
    let bus = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let proxy = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let port = bus.local_addr().unwrap().port();
    let named = format!("http://{}", proxy.local_addr().unwrap());
    let (direct, through) = (serve(bus), serve(proxy));
    let run = async |to: String| {
        let mut child = std::process::Command::new(std::env::current_exe().unwrap());
        child
            .args([
                "--exact",
                "loopback_is_direct_whatever_proxy_the_environment_names",
            ])
            .env(TO, to);
        for name in ["HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"] {
            child.env(name, &named);
        }
        for name in ["NO_PROXY", "no_proxy"] {
            child.env_remove(name);
        }
        let ran = tokio::task::spawn_blocking(move || child.output().unwrap()).await;
        assert!(ran.unwrap().status.success());
    };
    run(format!(
        "http://127.0.0.1:{port} http://localhost:{port} http://[::1]:9 http://127.0.0.2:9"
    ))
    .await;
    assert_eq!(through.load(Ordering::SeqCst), 0, "a proxy was asked");
    assert!(direct.load(Ordering::SeqCst) >= 2, "the bus was not asked");
    run("http://bus.example.invalid".into()).await;
    assert!(
        through.load(Ordering::SeqCst) > 0,
        "another host was not asked through the proxy"
    );
}

#[tokio::test]
async fn a_sessions_token_goes_to_its_own_bus_alone() {
    const CHILD: &str = "AB_TOKEN_BUS_CHILD";
    if let Ok(refused) = std::env::var(CHILD) {
        let other = std::env::var("AGENT_BUS_ADDR").unwrap();
        let token = std::env::var("AGENT_BUS_TOKEN").unwrap();
        for given in [false, true] {
            let mut builder = Bus::builder("#worker");
            if given {
                builder = builder.transport(&other).credential(&token);
            }
            match builder.connect().await {
                Err(BusError::Validation(said)) if refused == "yes" => {
                    assert!(said.contains("/run/session.sock") && said.contains(&other), "{said}");
                    assert!(!said.contains(&token));
                }
                got => assert!(refused == "no" && got.is_ok(), "{got:?}"),
            }
        }
        return;
    }
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let other = format!("http://{}", listener.local_addr().unwrap());
    let count = Arc::new(AtomicUsize::new(0));
    let seen = count.clone();
    tokio::spawn(async move {
        while let Ok((socket, _)) = listener.accept().await {
            tokio::spawn(status(socket, seen.clone()));
        }
    });
    // The stand-in bus takes token-secret alone.
    for (session, refused) in [("token-secret", "yes"), ("session-token", "no")] {
        let mut child = std::process::Command::new(std::env::current_exe().unwrap());
        child
            .args(["--exact", "a_sessions_token_goes_to_its_own_bus_alone"])
            .env(CHILD, refused)
            .env("AGENT_BUS_ADDR", &other)
            .env("AGENT_BUS_TOKEN", "token-secret")
            .env(
                "AGENT_BUS_TOKEN_BUS",
                format!("{:x} /run/session.sock", Sha256::digest(session)),
            );
        let ran = tokio::task::spawn_blocking(move || child.output().unwrap()).await.unwrap();
        assert!(ran.status.success(), "{}", String::from_utf8_lossy(&ran.stdout));
        assert_eq!(count.load(Ordering::SeqCst) == 0, refused == "yes");
    }
}
