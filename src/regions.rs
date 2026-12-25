//! Display labels are hints. Only a probe through the node can confirm its exit.
use crate::parser::ProxyNode;

mod data {
    include!("../assets/regions.rs");
}
use data::{MAX_NAME, NAMES, REGIONS};
type Region = (&'static str, &'static str);
const OTHER: Region = ("other", "其他地区");

pub fn index(raw: &str) -> Option<usize> {
    let &[a, b] = raw.trim().as_bytes() else {
        return None;
    };
    let mut key = [a.to_ascii_lowercase(), b.to_ascii_lowercase()];
    if key == *b"uk" {
        key = *b"gb";
    }
    REGIONS.binary_search_by(|r| r.0.as_bytes().cmp(&key)).ok()
}
pub fn lookup(raw: &str) -> Option<Region> {
    index(raw).map(|i| REGIONS[i])
}
fn symbol(c: char) -> Option<u8> {
    ('🇦'..='🇿')
        .contains(&c)
        .then(|| (c as u32 - '🇦' as u32) as u8 + b'a')
}
fn han(c: char) -> bool {
    ('\u{3400}'..='\u{9fff}').contains(&c)
}
fn name_at(raw: &str) -> Option<(Region, usize)> {
    // Walk the sorted prefix range; don't search 900 labels per node.
    let mut found = None;
    for (i, c) in raw.char_indices() {
        let len = i + c.len_utf8();
        if len > MAX_NAME {
            break;
        }
        if c == ' ' {
            continue;
        }
        let prefix = &raw[..len];
        let ix = NAMES.partition_point(|x| x.0 < prefix);
        let Some(&(entry, key)) = NAMES.get(ix) else {
            break;
        };
        if !entry.starts_with(prefix) {
            break;
        }
        if prefix == entry && (han(c) || raw[len..].starts_with(' ') || len == raw.len()) {
            found = Some((REGIONS[key], len));
        }
    }
    found
}

pub fn infer(name: &str) -> Region {
    let mut flag = None;
    let mut prev = None;
    for c in name.chars() {
        if let Some(b) = symbol(c) {
            if let Some(a) = prev.take() {
                if let Some(r) = lookup(std::str::from_utf8(&[a, b]).unwrap()) {
                    if flag.is_some_and(|other| other != r) {
                        return OTHER;
                    }
                    flag = Some(r);
                }
            } else {
                prev = Some(b)
            }
        } else {
            prev = None
        }
    }
    if let Some(r) = flag {
        return r;
    }

    let mut label = String::with_capacity(name.len());
    let mut last_han = false;
    for c in name.chars().flat_map(char::to_lowercase) {
        if c.is_alphabetic() {
            if !label.is_empty() && !label.ends_with(' ') && last_han != han(c) {
                label.push(' ')
            }
            last_han = han(c);
            label.push(c);
        } else if !label.is_empty() && !label.ends_with(' ') {
            label.push(' ');
        }
    }
    let mut rest = label.trim();
    let mut named = None;
    while let Some(c) = rest.chars().next() {
        if let Some((r, n)) = name_at(rest) {
            if named.is_some_and(|other| other != r) {
                return OTHER;
            }
            named = Some(r);
            rest = &rest[n..];
        } else if han(c) {
            rest = &rest[c.len_utf8()..];
        } else {
            rest = rest.split_once(' ').map_or("", |(_, tail)| tail);
        }
        rest = rest.trim_start();
    }
    if let Some(r) = named {
        return r;
    }
    // Separate language/protocol labels and units from region codes.
    let name = name.trim();
    let mut code = None;
    for (offset, _) in name.match_indices(|c: char| c.is_ascii_alphabetic()) {
        if offset > 0 && name.as_bytes()[offset - 1].is_ascii_alphabetic() {
            continue;
        }
        let part = &name[offset..];
        let Some(prefix) = part.get(..2) else {
            continue;
        };
        if part.as_bytes().get(2).is_some_and(u8::is_ascii_alphabetic) {
            continue;
        }
        let Some(r) = lookup(prefix) else { continue };
        if !prefix.as_bytes()[1].is_ascii_alphabetic() {
            continue;
        }
        if name.len() > 2 {
            let unit = name[..offset]
                .trim_end()
                .as_bytes()
                .last()
                .is_some_and(u8::is_ascii_digit);
            if (unit && matches!(r.0, "gb" | "ms"))
                || (matches!(r.0, "ss" | "ws" | "cf" | "ip" | "ai" | "id" | "tv")
                    && !part.as_bytes().get(2).is_some_and(u8::is_ascii_digit))
                || (prefix.bytes().any(|b| b.is_ascii_lowercase())
                    && matches!(
                        r.0,
                        "in" | "as"
                            | "is"
                            | "at"
                            | "it"
                            | "am"
                            | "by"
                            | "to"
                            | "be"
                            | "no"
                            | "me"
                            | "my"
                            | "so"
                            | "do"
                    )
                    && !part.as_bytes().get(2).is_some_and(u8::is_ascii_digit))
            {
                continue;
            }
        }
        if code.is_some_and(|other| other != r) {
            return OTHER;
        }
        code = Some(r);
    }
    code.unwrap_or(OTHER)
}

impl ProxyNode {
    pub(crate) fn connection_details(&self) -> String {
        let server = if self.server.contains(':') {
            format!("[{}]", self.server)
        } else {
            self.server.clone()
        };
        let mut detail = format!(
            "{}\n节点入口  {server}:{}\n协议  {}",
            self.display_name(),
            self.port,
            self.proto
        );
        if !self.transport.is_empty() {
            detail.push_str(" · ");
            detail.push_str(&self.transport);
        }
        detail
    }

    // Windows text rendering may show a regional-indicator pair as two boxes.
    // Use the atlas on cards and retain the original name/link in the profile.
    pub fn display_name(&self) -> &str {
        let name = self.name.trim();
        let is_flag = |c: char| symbol(c).is_some() || c == '\u{fe0f}';
        let stripped = name.trim_matches(is_flag);
        if stripped.len() == name.len() {
            return name;
        }
        let text = stripped
            .trim_matches(|c: char| c.is_whitespace() || matches!(c, '·' | '|' | '-' | '_' | '｜'));
        if text.is_empty() { &self.region } else { text }
    }
    fn label_region(&self) -> Region {
        if self.name.starts_with(&self.proto)
            && self.name.strip_prefix(&self.proto).is_some_and(|part| {
                part.strip_prefix(" · ")
                    .is_some_and(|s| s.starts_with(&self.server))
            })
        {
            return OTHER;
        }
        infer(&self.name)
    }
    pub fn refresh_region(&mut self) {
        let declared = self.label_region();
        let measured = self
            .exit
            .confirmed
            .then(|| lookup(&self.exit.country_code))
            .flatten();
        let manual = !matches!(
            self.flag_origin.as_str(),
            "" | "名称推断" | "出口实测" | "name" | "inferred"
        );
        let (code, region) = if let Some(r) = measured {
            self.exit.matches = declared == OTHER || declared == r;
            r
        } else if manual {
            lookup(&self.flag).unwrap_or(declared)
        } else {
            declared
        };
        if !manual {
            self.flag_origin = if measured.is_some() {
                "出口实测"
            } else {
                "名称推断"
            }
            .into();
            self.flag = code.into();
            self.region = region.into();
        }
        if measured.is_some() || !self.exit.confirmed {
            self.exit.country_code = code.into();
            self.exit.country = region.into();
        }
    }
    pub fn display_flag(&self) -> &str {
        if self.exit.confirmed
            && let Some((code, _)) = lookup(&self.exit.country_code)
        {
            return code;
        }
        &self.flag
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{
        model::{Profile, Subscription},
        parser::parse_share_links,
    };

    #[test]
    fn atlas_and_names_are_round_trippable() {
        let atlas = image::load_from_memory(include_bytes!("../assets/flags.png"))
            .unwrap()
            .into_rgba8();
        assert_eq!(REGIONS.len(), 258);
        assert_eq!(atlas.dimensions(), (832, 612));
        for (i, &(code, title)) in REGIONS.iter().enumerate() {
            let emoji: String = code
                .bytes()
                .map(|b| char::from_u32('🇦' as u32 + u32::from(b - b'a')).unwrap())
                .collect();
            for sample in [
                code.to_string(),
                code.to_uppercase(),
                format!("[{}01]", code.to_uppercase()),
                title.to_string(),
                format!("{emoji} · 01"),
            ] {
                assert_eq!(infer(&sample).0, code, "{sample}");
            }
            let (x, y) = (i as u32 % 16 * 52, i as u32 / 16 * 36);
            assert_eq!(atlas.get_pixel(x, y).0[3], 0);
            let reference = image::imageops::crop_imm(&atlas, x + 2, y + 2, 48, 32).to_image();
            let flag = crate::icons::flag_pixels(i);
            assert!(
                flag == egui::ColorImage::from_rgba_unmultiplied([48, 32], reference.as_raw()),
                "wrong pixels {code}"
            );
            let opaque = image::imageops::crop_imm(&atlas, x + 2, y + 2, 48, 32)
                .to_image()
                .pixels()
                .filter(|p| p.0[3] > 220)
                .count();
            if code == "np" {
                assert_eq!(atlas.get_pixel(x + 14, y + 12).0[3], 255);
                assert_eq!(atlas.get_pixel(x + 16, y + 28).0[3], 255);
                assert_eq!(atlas.get_pixel(x + 40, y + 18).0[3], 0);
                assert!((480..530).contains(&opaque));
            } else {
                assert!(atlas.get_pixel(x + 26, y + 18).0[3] >= 245, "{code}");
                assert!(opaque > 1400, "{code}");
            }
        }
        for &(name, i) in NAMES {
            assert_eq!(infer(name), REGIONS[i], "{name}");
        }
        // Check order as well as coverage: Japan is white with a red centre.
        let i = index("JP").unwrap() as u32;
        let color = |dx| atlas.get_pixel(i % 16 * 52 + dx, i / 16 * 36 + 18).0;
        assert!(color(26)[0] > 130 && color(26)[1] < 50 && color(8)[1] > 230);
    }
    #[test]
    fn avoid_substrings_and_ambiguity() {
        for (s, expected) in [
            ("Node", "other"),
            ("unusual Server", "other"),
            ("Russia 01", "ru"),
            ("Indonesia", "id"),
            ("印度尼西亚 4", "id"),
            ("🇬🇧 Tokyo", "gb"),
            ("🇺🇸🇨🇦", "other"),
            ("JP → HK", "other"),
            ("Brazil #01", "br"),
            ("Paris FR", "fr"),
            ("uk-03", "gb"),
            ("SG01 | 100GB", "sg"),
            ("中国香港", "hk"),
            ("台灣", "tw"),
            ("JP东京", "jp"),
            ("VLESS WS TLS", "other"),
            ("SS 100GB", "other"),
            ("XXX 未知", "other"),
            ("North Korea", "kp"),
            ("Guinea-Bissau", "gw"),
            ("São Paulo", "br"),
            ("Node 01 - Premium", "other"),
            ("🇳🇿 新西兰 Auckland", "nz"),
        ] {
            assert_eq!(infer(s).0, expected, "{s}");
        }
        assert!(lookup("ZZ").is_none());
        let mut nodes = parse_share_links("socks://node.us:443", None, "");
        nodes[0].refresh_region();
        assert_eq!(nodes[0].flag, "other");
    }
    #[test]
    fn upgrade_refresh_and_measured_exit() {
        let links = "socks://localhost:9001#Russia\nsocks://localhost:9002#Paris";
        let nodes = || parse_share_links(links, Some("s".into()), "group");
        let mut p = Profile {
            nodes: nodes(),
            ..Default::default()
        };
        p.subs.push(Subscription {
            id: "s".into(),
            name: "g".into(),
            enabled: true,
            updated: 0,
            attempted: 0,
            partial: false,
            usage: Default::default(),
            url: String::new(),
        });
        p.nodes[0].flag = "us".into();
        p.nodes[1].flag_origin = "手动".into();
        p.nodes[1].flag = "AR".into();
        let path = std::env::temp_dir().join(format!("rain-flags-{}.json", std::process::id()));
        p.save_new(&path).unwrap();
        let mut p = Profile::read(&path).unwrap();
        std::fs::remove_file(&path).unwrap();
        assert_eq!(p.nodes[0].flag, "ru");
        let id = p.nodes[0].id.clone();
        assert!(!p.confirm_exit("stale", "HK"));
        assert!(!p.confirm_exit(&id, "XX"));
        assert!(p.confirm_exit(&id, "NZ"));
        assert!(!p.confirm_exit(&id, "NZ"));
        assert!(p.replace("s", nodes()));
        assert_eq!(p.nodes[0].display_flag(), "nz");
        assert_eq!(p.nodes[1].display_flag(), "AR");
        assert!(!p.nodes[0].exit.matches);
        assert!(p.replace(
            "s",
            parse_share_links(&links.replace("9001", "9099"), Some("s".into()), "group")
        ));
        assert_eq!(p.nodes[0].display_flag(), "ru");
    }
}
