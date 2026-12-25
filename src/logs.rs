//! Session only. No file append, backlog, or index that can outlive a row.
use std::collections::VecDeque;
use std::fmt::Write;

const LIMIT: usize = 20;
const MAX_BYTES: usize = 1024;
const LABELS: [&str; 4] = ["", "INFO", "PROXY", "WARN"];
#[derive(Clone, Debug)]
pub struct Report {
    pub time: String,
    pub level: usize,
    pub display: String,
    message_len: usize,
    extra: u64,
    second: u64,
}
impl Report {
    fn message(&self) -> &str {
        &self.display[..self.message_len]
    }
    fn repeat(&mut self, now: u64) {
        self.extra = self.extra.saturating_add(1);
        if self.second != now {
            self.second = now;
            self.time = crate::model::clock(now);
        }
        self.display.truncate(self.message_len);
        let _ = write!(self.display, " +{}", self.extra);
    }
    pub fn badge(&self) -> &'static str {
        LABELS[self.level]
    }
}
#[derive(Clone, Default)]
pub struct Reports(VecDeque<Report>);
impl Reports {
    pub fn len(&self) -> usize {
        self.0.len()
    }
    pub fn clear(&mut self) {
        self.0.clear()
    }
    pub fn rows(&self, filter: usize) -> impl Iterator<Item = &Report> {
        self.0
            .iter()
            .filter(move |r| filter == 0 || r.level == filter)
    }
    pub fn export(&self, filter: usize) -> String {
        let mut buf = String::new();
        for row in self.rows(filter) {
            let _ = writeln!(buf, "{} [{}] {}", row.time, row.badge(), row.display);
        }
        buf
    }

    pub fn push(&mut self, level: usize, raw: &str, now: u64) {
        let Some(text) = clean(raw) else { return };
        let level = level.clamp(1, 3);
        if let Some(i) = self
            .0
            .iter()
            .rposition(|r| r.level == level && r.message() == text)
        {
            if i + 1 == self.len() {
                self.0[i].repeat(now);
            } else if let Some(mut row) = self.0.remove(i) {
                row.repeat(now);
                self.0.push_back(row);
            }
            return;
        }
        if self.len() == LIMIT {
            self.0.pop_front();
        }
        self.0.push_back(Report {
            time: crate::model::clock(now),
            level,
            second: now,
            message_len: text.len(),
            display: text,
            extra: 0,
        });
    }
}

fn clean(raw: &str) -> Option<String> {
    let mut s = String::with_capacity(raw.len().min(MAX_BYTES));
    for word in raw.split_whitespace() {
        if word.contains("://")
            || word.contains('@')
            || word.contains("token=")
            || word.contains("password=")
        {
            continue;
        }
        if !s.is_empty() {
            s.push(' ')
        }
        if s.len() + word.len() > MAX_BYTES {
            let mut end = MAX_BYTES - 3;
            if s.len() > end {
                while !s.is_char_boundary(end) {
                    end -= 1
                }
                s.truncate(end);
            } else {
                end -= s.len();
                while !word.is_char_boundary(end) {
                    end -= 1
                }
                s.push_str(&word[..end]);
            }
            s.push('…');
            break;
        }
        s.push_str(word);
    }
    if matches!(
        s.as_str(),
        "" | "已就绪" | "连接已取消" | "地址已隐藏" | "已取消" | "请查看日志"
    ) {
        None
    } else {
        Some(s)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::app::RainApp;
    #[test]
    fn pause_filter_export_and_restart() {
        let dir = std::env::temp_dir().join(format!("rain-log-test-{}", std::process::id()));
        std::fs::create_dir(&dir).unwrap();
        let path = dir.join("rain-rust.json");
        let mut app = RainApp::load(path.clone());
        for _ in 0..50 {
            app.notice("订阅已更新", false);
            app.notice("请先连接节点", true);
            app.notice("连接失败，请查看日志", true);
        }
        assert_eq!(app.logs.len(), 0);
        app.problem("请求超时");
        app.log(1, "已更新内核".into());
        app.problem("请求超时");
        app.problem("请求超时");
        app.log(2, "已验证备用节点".into());
        assert_eq!(app.logs.len(), 3);
        app.paused = Some(app.logs.clone());
        app.problem("请求超时");
        assert_eq!(app.logs.rows(3).next().unwrap().display, "请求超时 +3");
        let paused = app.paused.as_ref().unwrap();
        assert_eq!(paused.rows(0).nth(1).unwrap().display, "请求超时 +2");
        let text = paused.export(3);
        app.export("Rain-logs.txt", &text);
        let exported = std::fs::read_to_string(dir.join("Rain-logs.txt")).unwrap();
        assert_eq!(exported.lines().count(), 1);
        assert!(exported.ends_with(" [WARN] 请求超时 +2\n"));
        assert_eq!(app.logs.len(), 3);
        app.flush();
        drop(app);
        let reopened = RainApp::load(path.clone());
        assert_eq!(reopened.logs.len(), 0);
        assert!(reopened.paused.is_none());
        drop(reopened);
        std::fs::remove_file(path).unwrap();
        std::fs::remove_file(dir.join("Rain-logs.txt")).unwrap();
        std::fs::remove_dir(dir).unwrap();
    }
    #[test]
    fn bounded_reports_and_recency() {
        let mut logs = Reports::default();
        for s in [
            "",
            " ",
            "已就绪",
            "请查看日志",
            "已取消",
            "地址已隐藏",
            "https://example.invalid/?token=secret",
        ] {
            logs.push(1, s, 1);
        }
        assert_eq!(logs.len(), 0);
        for i in 0..20 {
            logs.push(1, &format!("报告{i}"), 1);
        }
        logs.push(1, "报告0", 2);
        logs.push(1, "报告20", 3);
        assert_eq!(logs.rows(0).next().unwrap().display, "报告2");
        assert_eq!(logs.rows(0).nth(18).unwrap().display, "报告0 +1");
        logs.push(3, "报告0", 4);
        assert_eq!(logs.len(), 20);
        assert_eq!(logs.rows(3).next().unwrap().display, "报告0");
        logs.push(3, "更新失败    https://example.invalid/secret\n  TLS", 5);
        logs.push(3, "更新失败 TLS", 6);
        assert!(logs.export(3).ends_with("更新失败 TLS +1\n"));
        logs.push(3, &"长".repeat(200_000), 7);
        let last = logs.rows(0).last().unwrap();
        assert!(last.display.len() <= MAX_BYTES && last.display.ends_with('…'));
        logs.0.back_mut().unwrap().extra = u64::MAX;
        logs.push(3, &"长".repeat(200_000), 7);
        assert!(
            logs.0
                .back()
                .unwrap()
                .display
                .ends_with("+18446744073709551615")
        );
        logs.clear();
        assert!(logs.export(0).is_empty());
    }
    #[test]
    fn stress() {
        let mut logs = Reports::default();
        let start = std::time::Instant::now();
        for _ in 0..1_000_000 {
            logs.push(3, "更新订阅：请求超时", 1)
        }
        assert_eq!(logs.len(), 1);
        assert!(logs.export(0).ends_with("请求超时 +999999\n"));
        let repeated = start.elapsed();
        let start = std::time::Instant::now();
        for i in 0..100_000 {
            logs.push(1, &format!("第 {i} 个问题"), i);
            logs.push(3, "交错问题", i);
        }
        let mixed = start.elapsed();
        assert_eq!(logs.len(), 20);
        assert_eq!(logs.rows(3).next().unwrap().display, "交错问题 +99999");
        let cap = logs.0.capacity() * std::mem::size_of::<Report>()
            + logs
                .0
                .iter()
                .map(|r| r.time.capacity() + r.display.capacity())
                .sum::<usize>();
        println!("1000000 repeat {repeated:?}, 200000 mixed {mixed:?}, entry storage {cap} bytes");
        assert!(cap < 32 * 1024);
    }
}
