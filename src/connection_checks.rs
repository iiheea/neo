//! Offline lifecycle tests. No engine, Windows proxy, TUN or external traffic.
use super::*;
use std::sync::mpsc;

fn fixture() -> RainApp {
    let path = std::env::temp_dir().join(format!("rain-offline-{}.json", std::process::id()));
    let mut app = RainApp::load(path);
    app.p = Profile::default();
    app.p.restart_kernel = true;
    app.p.selected = Some("test".into());
    app
}

#[test]
fn emergency_cancels_deferred_work_and_old_restarts_before_polling() {
    crate::proxy::tests::simulated_profile(false, |journal| {
        let mut app = fixture();
        app.emergency = Some(crate::recovery::Signal::listen(&journal).unwrap());
        app.retry_at = Some((Instant::now(), "test".into()));
        app.after_download = Some(("test".into(), crate::engine::Engine::SingBox));
        app.reconnect = true;
        assert!(!crate::recovery::restore(&journal).unwrap());
        app.poll_core(&Context::default());
        assert!(app.retry_at.is_none() && app.after_download.is_none());
        assert!(!app.reconnect && app.launching.is_none() && !app.restoring);
        assert!(!app.emergency.as_ref().unwrap().requested());
    });
}

#[test]
fn restart_does_not_follow_a_replaced_subscription_node() {
    let mut app = fixture();
    app.retry_at = Some((Instant::now() + Duration::from_secs(2), "test".into()));
    app.p.selected = Some("replacement".into());
    app.poll_core(&Context::default());
    assert!(app.retry_at.is_none());
    assert!(app.launching.is_none() && app.toast.0.is_empty());
}

#[test]
fn reports_distinguish_selection_exit_and_process_query_failure() {
    use std::os::windows::process::ExitStatusExt;
    let exit = std::process::ExitStatus::from_raw(23);
    assert!(kernel_interruption(true, Ok(None)).is_none());
    let reason = kernel_interruption(true, Ok(Some(exit))).unwrap();
    assert!(reason.contains("退出码 23"));
    assert!(
        !kernel_interruption(false, Ok(None))
            .unwrap()
            .contains("内核")
    );
    let failure =
        kernel_interruption(true, Err(std::io::ErrorKind::PermissionDenied.into())).unwrap();
    assert!(failure.contains("读取") && !failure.contains("退出码"));
}

#[test]
fn turning_off_restarts_during_backoff_disarms_retry() {
    let mut app = fixture();
    app.retry_at = Some((Instant::now() + Duration::from_secs(10), "test".into()));
    app.p.restart_kernel = false;
    app.poll_core(&Context::default());
    assert!(app.retry_at.is_none());
}

#[test]
fn closing_during_launch_signals_cancel_and_joins_the_worker() {
    let mut app = fixture();
    let token = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
    app.launch_cancel = Some(token.clone());
    let (tx, rx) = mpsc::channel();
    app.launching = Some(rx);
    app.launch_handle = Some(std::thread::spawn(move || {
        let limit = Instant::now() + Duration::from_secs(2);
        while !token.load(std::sync::atomic::Ordering::Acquire) {
            assert!(Instant::now() < limit);
            std::thread::sleep(Duration::from_millis(2));
        }
        let _ = tx.send(Err("cancelled".into()));
    }));
    eframe::App::on_exit(&mut app);
    assert!(app.launch_handle.is_none() && app.launching.is_none());
}

#[test]
fn failed_cleanup_invalidates_scheduled_restart() {
    let mut app = fixture();
    app.retry_at = Some((Instant::now() + Duration::from_secs(2), "test".into()));
    app.reconnect = true;
    let stop = std::thread::spawn(|| (Err("restore failed".to_owned()), 0));
    while !stop.is_finished() {
        std::thread::yield_now();
    }
    app.stopping = Some(stop);
    app.poll_core(&Context::default());
    assert!(app.stopping.is_none() && !app.reconnect);
    assert!(
        app.retry_at.is_none(),
        "cleanup failed but restart is armed"
    );
    assert!(app.toast.0.contains("清理"));
}

#[test]
fn late_retry_must_not_cancel_an_inflight_launch() {
    let mut app = fixture();
    let (tx, rx) = mpsc::channel();
    app.launching = Some(rx);
    app.retry_at = Some((Instant::now(), "test".into()));
    app.poll_core(&Context::default());
    assert!(app.retry_at.is_none());
    assert!(tx.send(Err("simulated launch error".into())).is_ok());
    app.poll_core(&Context::default());
    assert!(app.launching.is_none());
}

#[test]
fn withdrawn_active_node_does_not_force_catalogue_rebuilds() {
    let mut app = fixture();
    app.p.nodes = parser::parse_share_links(
        "socks5://192.0.2.4:1234#old\nsocks5://192.0.2.5:1234#other",
        None,
        "local",
    );
    app.p.normalize();
    app.p.session_only = Some(Box::new(app.p.nodes.remove(0)));
    app.p.normalize();
    assert!(app.p.current().is_some());
    let index = app.catalog();
    assert_eq!(index.active, 1);
    assert!(std::sync::Arc::ptr_eq(&index, &app.catalog()));
    app.disconnect();
    assert!(!std::sync::Arc::ptr_eq(&index, &app.catalog()));
}

#[test]
fn failed_launch_releases_subscription_snapshot() {
    for interrupted in [false, true] {
        let mut app = fixture();
        let nodes = |link| parser::parse_share_links(link, Some("s".into()), "s");
        app.p.subs.push(Subscription {
            id: "s".into(),
            name: "s".into(),
            url: String::new(),
            updated: 0,
            attempted: 0,
            partial: false,
            enabled: true,
            usage: Default::default(),
        });
        app.p.nodes = nodes("socks5://192.0.2.10:1234#old");
        app.p.normalize();
        let (tx, rx) = mpsc::channel();
        app.launching = Some(rx);
        let changed = nodes("socks5://192.0.2.11:1234#new");
        let wanted = changed[0].id.clone();
        assert!(app.p.update_catalog("s", changed, true));
        assert!(app.p.session_only.is_some());
        if !interrupted {
            tx.send(Err("simulated launch error".into())).unwrap();
        }
        drop(tx);
        app.poll_core(&Context::default());
        assert!(app.launching.is_none() && app.core.is_none());
        assert!(
            app.p.session_only.is_none(),
            "disconnected with a retired node"
        );
        assert_eq!(app.p.selected.as_ref(), Some(&wanted));
        assert!(app.dirty);
    }
}
