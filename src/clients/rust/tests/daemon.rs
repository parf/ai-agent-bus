//! Conformance against the project's real Go core and HTTP face.
use agent_bus::*;
use serde_json::{Value, json};
use std::{
    io::{BufRead, BufReader},
    process::{Child, Command, Stdio},
    time::Duration,
};
struct Fixture(Child);
impl Drop for Fixture {
    fn drop(&mut self) {
        drop(self.0.stdin.take());
        let _ = self.0.wait();
    }
}
fn fixture() -> (Fixture, Value) {
    let source = std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../..");
    let mut command = if let Ok(binary) = std::env::var("AGENT_BUS_FIXTURE_BINARY") {
        Command::new(binary)
    } else {
        let mut c = Command::new("go");
        c.args(["run", "./clients/fixture"]);
        c.current_dir(source);
        c
    };
    let mut child = command
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(Stdio::inherit())
        .spawn()
        .expect("Go fixture requires the repository's Go toolchain");
    let mut line = String::new();
    BufReader::new(child.stdout.take().unwrap())
        .read_line(&mut line)
        .unwrap();
    let v = serde_json::from_str(&line).expect("fixture did not start");
    (Fixture(child), v)
}
async fn connect(v: &Value, name: &str) -> Bus {
    Bus::builder(name)
        .transport(v["addr"].as_str().unwrap())
        .credential(v["tokens"][name].as_str().unwrap())
        .timeout(Duration::from_secs(2))
        .connect()
        .await
        .unwrap()
}
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn schedule_limits_travel_and_a_stranger_reads_one_as_missing() {
    let (_fixture, v) = fixture();
    let worker = connect(&v, "#worker@fixture").await;
    let caller = connect(&v, "#caller@fixture").await;
    let sched = worker.record("#worker@fixture").unwrap().schedules();
    let spec = ScheduleSpec {
        expr: Some("*/5 * * * *".into()),
        target: "#caller@fixture".into(),
        body: "tick".into(),
        until: Some("2099-01-01T00:00:00Z".into()),
        max_runs: Some(3),
        max_late: Some("5m".into()),
        disabled: true,
        ..Default::default()
    };
    let added = sched.add(&spec).await.unwrap();
    let got = &added["schedule"];
    assert_eq!(
        json!([got["kind"], got["enabled"], got["max_runs"], got["max_late"], got["until"], added["warning"]]),
        json!(["recurring", false, 3, "5m", "2099-01-01T00:00:00Z", null])
    );
    let id = got["id"].as_str().unwrap();
    assert!(matches!(
        caller.record("#worker@fixture").unwrap().schedules().get(id).await,
        Err(BusError::Refusal { status: 404, .. })
    ));
    let once = ScheduleSpec { in_: Some("90s".into()), target: "#caller@fixture".into(), body: "once".into(), ..Default::default() };
    let edited = sched.edit(id, &once).await.unwrap();
    assert_eq!(json!([edited["kind"], edited["max_runs"], edited["enabled"]]), json!(["once", null, true]));
    assert!(worker.schedules().await.unwrap().iter().any(|s| s["id"] == id));
}
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn real_daemon_registry_private_storage_and_nested_serving() {
    let (_fixture, v) = fixture();
    let owner = connect(&v, "owner@fixture").await;
    let worker = connect(&v, "#worker@fixture").await;
    let helper = connect(&v, "#helper@fixture").await;
    let caller = connect(&v, "#caller@fixture").await;
    let outsider = connect(&v, "#outsider@fixture").await;
    assert_eq!(worker.config().await.unwrap().unwrap()["label"], "fixture");
    assert_eq!(
        worker.secret().await.unwrap().bytes(),
        b"TOKEN=dummy-fixture-only\n"
    );
    assert!(matches!(
        outsider.record("#worker@fixture").unwrap().secret().await,
        Err(BusError::Refusal { status: 403, .. })
    ));
    let jobs = owner.record("jobs@fixture").unwrap();
    assert_eq!(jobs.lookup().await.unwrap()["kind"], "queue");
    jobs.kv()
        .set("n", KvValue::Int(i64::MAX - 1), SetMode::Set)
        .await
        .unwrap();
    assert_eq!(jobs.kv().inc("n", 1).await.unwrap(), i64::MAX);
    jobs.kv()
        .set("raw", KvValue::Bytes(vec![0, 255, 2]), SetMode::Set)
        .await
        .unwrap();
    assert!(
        matches!(jobs.kv().get("raw",KvKind::String).await.unwrap(),KvValue::Bytes(b) if b==vec![0,255,2])
    );
    jobs.kv()
        .set("document", KvValue::Json(json!({"n":1})), SetMode::Set)
        .await
        .unwrap();
    let result = jobs
        .kv()
        .json(
            "document",
            &[JsonOp {
                op: "inc".into(),
                key: "n".into(),
                value: Some(json!(2)),
            }],
        )
        .await
        .unwrap();
    assert_eq!(result["results"][0]["value"], 3);
    assert!(jobs.kv().delete("raw", KvKind::String).await.unwrap());
    assert!(jobs.kv().list().await.unwrap()["values"].is_object());
    let mut lease = jobs
        .locks()
        .try_acquire("build", Duration::from_secs(3))
        .await
        .unwrap();
    assert!(matches!(
        jobs.locks()
            .try_acquire("build", Duration::from_secs(3))
            .await,
        Err(BusError::Refusal { status: 409, .. })
    ));
    lease.extend(Duration::from_secs(3)).await.unwrap();
    assert_eq!(
        jobs.locks().holders().await.unwrap()["locks"]["build"]["holder"],
        "owner@fixture"
    );
    lease.release().await.unwrap();
    jobs.manage(json!({"maintainers":["#worker@fixture"]}))
        .await
        .unwrap();
    let _held = jobs
        .locks()
        .try_acquire("force", Duration::from_secs(3))
        .await
        .unwrap();
    assert_eq!(
        worker
            .record("jobs@fixture")
            .unwrap()
            .locks()
            .force_release("force")
            .await
            .unwrap()
            .as_deref(),
        Some("owner@fixture")
    );
    caller
        .publish("jobs@fixture", "published", SendOptions::default())
        .await
        .unwrap();
    let published = caller
        .consume(ConsumeOptions {
            inbox: Some("jobs@fixture".into()),
            wait: Duration::from_secs(1),
            ..Default::default()
        })
        .await
        .unwrap()
        .unwrap();
    assert_eq!(published.body(), "published");
    let record = owner.record("temporary@fixture").unwrap();
    record
        .register(json!({"kind":"queue","allow":["*"]}))
        .await
        .unwrap();
    record
        .manage(json!({"descr":"Rust fixture"}))
        .await
        .unwrap();
    assert_eq!(record.lookup().await.unwrap()["descr"], "Rust fixture");
    record.unregister().await.unwrap();
    assert!(matches!(
        record.lookup().await,
        Err(BusError::Refusal { status: 404, .. })
    ));
    let cancel = CancellationToken::new();
    let helper_task = {
        let h = helper.clone();
        let c = cancel.clone();
        tokio::spawn(async move {
            h.serve(
                |m| async move {
                    Ok(if m.body() == "done" {
                        HandlerReply::Done
                    } else {
                        HandlerReply::Body(m.body().into())
                    })
                },
                ServeOptions::default(),
                c,
            )
            .await
            .unwrap()
        })
    };
    let worker_task = {
        let w = worker.clone();
        let h = w.clone();
        let c = cancel.clone();
        tokio::spawn(async move {
            w.serve(
                move |m| {
                    let h = h.clone();
                    async move {
                        match h
                            .call(
                                "#helper@fixture",
                                m.body(),
                                CallOptions {
                                    timeout: Duration::from_secs(3),
                                    ..Default::default()
                                },
                            )
                            .await?
                        {
                            CallOutcome::Reply(answer) => {
                                Ok(HandlerReply::Body(answer.body().into()))
                            }
                            CallOutcome::Done(_) => Ok(HandlerReply::Done),
                        }
                    }
                },
                ServeOptions::default(),
                c,
            )
            .await
            .unwrap()
        })
    };
    for text in ["round-trip", "", "done"] {
        let outcome = caller
            .call(
                "#worker@fixture",
                text,
                CallOptions {
                    timeout: Duration::from_secs(3),
                    ..Default::default()
                },
            )
            .await
            .unwrap();
        match outcome {
            CallOutcome::Reply(m) => {
                assert_ne!(text, "done");
                assert_eq!(m.body(), text);
            }
            CallOutcome::Done(m) => {
                assert_eq!(text, "done");
                assert!(!m.re().is_empty());
            }
        }
    }
    cancel.cancel();
    assert_eq!(helper_task.await.unwrap().failed, 0);
    assert_eq!(worker_task.await.unwrap().failed, 0);
    for b in [owner, worker, helper, caller, outsider] {
        b.close().await.unwrap();
    }
}
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn an_ask_travels_as_the_field_with_no_body_and_a_call_can_make_one() {
    let (_fixture, v) = fixture();
    let worker = connect(&v, "#worker@fixture").await;
    let caller = connect(&v, "#caller@fixture").await;
    let cancel = CancellationToken::new();
    let worker_task = {
        let w = worker.clone();
        let c = cancel.clone();
        tokio::spawn(async move {
            w.serve(
                |m| async move {
                    Ok(HandlerReply::Body(format!("ask={} body={}", m.ask(), m.body())))
                },
                ServeOptions::default(),
                c,
            )
            .await
            .unwrap()
        })
    };
    for (text, ask, want) in [
        ("", Some("help"), "ask=help body="),
        ("work", None, "ask= body=work"),
    ] {
        let outcome = caller
            .call(
                "#worker@fixture",
                text,
                CallOptions {
                    timeout: Duration::from_secs(3),
                    ask: ask.map(Into::into),
                    ..Default::default()
                },
            )
            .await
            .unwrap();
        match outcome {
            CallOutcome::Reply(m) => assert_eq!(m.body(), want),
            CallOutcome::Done(_) => panic!("{want}: done instead of an answer"),
        }
    }
    assert!(matches!(
        caller
            .send(
                "#worker@fixture",
                "text",
                SendOptions {
                    ask: Some("help".into()),
                    ..Default::default()
                },
            )
            .await,
        Err(BusError::Refusal { status: 400, .. })
    ));
    cancel.cancel();
    assert_eq!(worker_task.await.unwrap().failed, 0);
    for b in [worker, caller] {
        b.close().await.unwrap();
    }
}

// A wait of nothing is no wait: the daemon refuses a zero one, so a send
// carrying it must still be delivered.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn a_zero_wait_is_a_send_without_one() {
    let (_fixture, v) = fixture();
    let owner = connect(&v, "owner@fixture").await;
    let worker = connect(&v, "#worker@fixture").await;
    let sent = owner
        .send(
            "#worker@fixture",
            "zero",
            SendOptions {
                wait: Some(Duration::ZERO),
                ..Default::default()
            },
        )
        .await;
    assert!(sent.is_ok(), "a send with a zero wait was refused: {:?}", sent.err());
    let got = worker
        .consume(ConsumeOptions {
            wait: Duration::from_secs(1),
            ..Default::default()
        })
        .await
        .unwrap();
    assert_eq!(got.map(|m| m.body().to_string()), Some("zero".to_string()));
}

// SN1, the clients' shared case: the daemon decides whether the expected name
// is the caller's own record. #worker and #worker@fixture are one record; #twin
// and #twin@fixture are two, registered before the realm paired them; another
// realm, another agent and a user's realm spelling never match.
#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn sn1_expected_name_matches_only_the_record_the_daemon_resolves() {
    let (_fixture, v) = fixture();
    let connect_as = |name: &'static str, expected: &'static str| {
        let v = v.clone();
        async move {
            Bus::builder(expected)
                .transport(v["addr"].as_str().unwrap())
                .credential(v["tokens"][name].as_str().unwrap())
                .timeout(Duration::from_secs(2))
                .connect()
                .await
        }
    };
    for expected in ["#worker", "#WORKER@Fixture"] {
        match connect_as("#worker@fixture", expected).await {
            Ok(bus) => assert_eq!(bus.name(), "#worker@fixture", "expected as {expected}"),
            Err(e) => panic!("#worker@fixture expected as {expected}: {e}"),
        }
    }
    for (name, expected) in [
        ("#twin@fixture", "#twin"),
        ("#twin", "#twin@fixture"),
        ("#worker@fixture", "#worker@other"),
        ("#worker@fixture", "#caller"),
        ("owner@fixture", "owner"),
    ] {
        let result = connect_as(name, expected).await;
        assert!(
            matches!(result, Err(BusError::IdentityMismatch { .. })),
            "{name} expected as {expected}: {:?}",
            result.err()
        );
    }
}
