//! Embeds: cards in a message, made by an app built on Uplink. A trade, an order, a match, a listing: a title, a few
//! words, facts in a row, a link and buttons, and the app's own data, which its own screens read to open the thing the
//! card is about. A message carries them in `em`, a list of at most [MOST] cards.
//!
//! ```json
//! {"t": "msg", "id": "…", "x": "BTC/USDT long · https://trade.example/t/123\nNew signal", "w": "New signal", "em": [{
//!   "k": "trade", "ti": "BTC/USDT long", "ds": "Swing entry on the 4h retest", "u": "https://trade.example/t/123",
//!   "c": "#16a34a", "fl": [{"n": "Entry", "v": "64,200"}, {"n": "Stop", "v": "63,100"}],
//!   "ac": [{"l": "Open trade", "u": "https://trade.example/t/123/open", "id": "open"}],
//!   "ft": "Pro signals", "d": {"trade": "123", "symbol": "BTCUSDT", "side": "long"}
//! }]}
//! ```
//!
//! Every library and the app read a card the same way ([Embed::from_json], held by `vectors/core.json`):
//!
//! - `k`, its kind: the app's own word for what it is, `[a-z0-9][a-z0-9_.-]{0,31}`; anything else reads as `card`.
//! - `ti` title (120 characters at most), `ds` words (1000), `ft` a footer (120): trimmed, cut where longer.
//! - `u`, the link the card opens, and an action's `u`: `https://` only, 1024 characters at most, no spaces or control
//!   characters; anything else is left off. Nothing in a card can start another program on the reader's device.
//! - `c`, an accent colour, `#rrggbb` (written in small letters).
//! - `fl`, facts: the first 8 with words in `v` (200), each with a name `n` (40).
//! - `ac`, buttons: the first 3 with a label `l` (40) and a link `u` or an id `id` (`[A-Za-z0-9_.:-]{1,64}`) for the
//!   app to act on.
//! - `d`, the app's own data: a JSON object of 2048 bytes at most, written compactly.
//! - A card with no title, words, facts or link is left off.
//!
//! A message with cards says its words in `w`, and in `x` a line for each card and then the words: what a reader that
//! doesn't know cards (an older build of the app) shows ([fallback]).

use serde_json::{json, Map, Value};

/// The most cards in one message.
pub const MOST: usize = 4;
/// The most characters in a title, a card's words, its footer, a fact's name and words, a button's label and a link.
pub const TITLE_MOST: usize = 120;
pub const DESCRIPTION_MOST: usize = 1000;
pub const FOOTER_MOST: usize = 120;
pub const FIELD_NAME_MOST: usize = 40;
pub const FIELD_VALUE_MOST: usize = 200;
pub const LABEL_MOST: usize = 40;
pub const LINK_MOST: usize = 1024;
/// The most facts and buttons on a card.
pub const FIELDS_MOST: usize = 8;
pub const ACTIONS_MOST: usize = 3;
/// The most bytes in a card's data, written compactly.
pub const DATA_MOST: usize = 2048;

/// A fact on a card: "Entry", "64,200".
#[derive(Clone, Debug, PartialEq)]
pub struct EmbedField {
    pub name: String,
    pub value: String,
}

/// A button on a card: its label, and the link it opens or the id the app acts on (or both).
#[derive(Clone, Debug, PartialEq)]
pub struct EmbedAction {
    pub label: String,
    pub link: Option<String>,
    pub id: Option<String>,
}

/// A card in a message (the module's comment has the rules).
#[derive(Clone, Debug, PartialEq)]
pub struct Embed {
    /// The app's word for what it is: `trade`.
    pub kind: String,
    pub title: String,
    pub description: String,
    /// What the card opens: `https://` only.
    pub link: Option<String>,
    /// An accent colour, `#rrggbb`.
    pub color: Option<String>,
    pub fields: Vec<EmbedField>,
    pub actions: Vec<EmbedAction>,
    pub footer: String,
    /// The app's own data: what its screens need to open the thing (`{"trade": "123"}`).
    pub data: Option<Value>,
}

fn cut(s: &str, most: usize) -> String {
    s.trim().chars().take(most).collect()
}

fn text_of(j: &Value, key: &str, most: usize) -> String {
    j.get(key)
        .and_then(Value::as_str)
        .map(|s| cut(s, most))
        .unwrap_or_default()
}

/// `s` where it may be a card's link: `https://` and something after, short enough, no white space, control or format
/// characters, a host with no `@` in it (`https://bank.example@evil.example/` opens evil.example), and no `\`. The host
/// is there: a browser skips more slashes, so `https:///bank.example@evil.example/` opens evil.example too.
pub fn link_of(s: &str) -> Option<String> {
    let s = s.trim();
    let ok = s.len() > 8
        && s.is_char_boundary(8)
        && s[..8].eq_ignore_ascii_case("https://")
        && s.chars().count() <= LINK_MOST
        && !s
            .chars()
            .any(|c| c == '\\' || c.is_whitespace() || c.is_control() || crate::text::is_format(c))
        && s[8..]
            .split(['/', '?', '#'])
            .next()
            .is_some_and(|host| !host.is_empty() && !host.contains('@'));
    ok.then(|| s.to_string())
}

fn is_kind(s: &str) -> bool {
    let b = s.as_bytes();
    !b.is_empty()
        && b.len() <= 32
        && (b[0].is_ascii_lowercase() || b[0].is_ascii_digit())
        && b.iter().all(|c| {
            c.is_ascii_lowercase() || c.is_ascii_digit() || matches!(c, b'_' | b'.' | b'-')
        })
}

fn is_action_id(s: &str) -> bool {
    !s.is_empty()
        && s.len() <= 64
        && s.bytes()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, b'_' | b'.' | b':' | b'-'))
}

fn color_of(s: &str) -> Option<String> {
    let ok = s.len() == 7 && s.starts_with('#') && s[1..].bytes().all(|c| c.is_ascii_hexdigit());
    ok.then(|| s.to_ascii_lowercase())
}

fn data_of(v: &Value) -> Option<Value> {
    let ok = v.is_object()
        && serde_json::to_string(v)
            .map(|s| s.len() <= DATA_MOST)
            .unwrap_or(false);
    ok.then(|| v.clone())
}

impl Embed {
    /// A card of `kind` (`trade`), to be filled in with the methods below.
    pub fn new(kind: &str) -> Embed {
        Embed {
            kind: kind.into(),
            title: String::new(),
            description: String::new(),
            link: None,
            color: None,
            fields: vec![],
            actions: vec![],
            footer: String::new(),
            data: None,
        }
    }

    pub fn title(mut self, title: &str) -> Embed {
        self.title = title.into();
        self
    }

    pub fn description(mut self, description: &str) -> Embed {
        self.description = description.into();
        self
    }

    pub fn link(mut self, link: &str) -> Embed {
        self.link = Some(link.into());
        self
    }

    pub fn color(mut self, color: &str) -> Embed {
        self.color = Some(color.into());
        self
    }

    pub fn field(mut self, name: &str, value: &str) -> Embed {
        self.fields.push(EmbedField {
            name: name.into(),
            value: value.into(),
        });
        self
    }

    /// A button: its label, the link it opens and the id the app acts on (one of the two at least).
    pub fn action(mut self, label: &str, link: Option<&str>, id: Option<&str>) -> Embed {
        self.actions.push(EmbedAction {
            label: label.into(),
            link: link.map(String::from),
            id: id.map(String::from),
        });
        self
    }

    pub fn footer(mut self, footer: &str) -> Embed {
        self.footer = footer.into();
        self
    }

    pub fn data(mut self, data: Value) -> Embed {
        self.data = Some(data);
        self
    }

    /// As said in a message.
    pub fn to_json(&self) -> Value {
        let mut j = Map::new();
        j.insert("k".into(), self.kind.clone().into());
        if !self.title.is_empty() {
            j.insert("ti".into(), self.title.clone().into());
        }
        if !self.description.is_empty() {
            j.insert("ds".into(), self.description.clone().into());
        }
        if let Some(u) = &self.link {
            j.insert("u".into(), u.clone().into());
        }
        if let Some(c) = &self.color {
            j.insert("c".into(), c.clone().into());
        }
        if !self.fields.is_empty() {
            j.insert(
                "fl".into(),
                self.fields
                    .iter()
                    .map(|f| json!({"n": f.name, "v": f.value}))
                    .collect(),
            );
        }
        if !self.actions.is_empty() {
            let ac = self.actions.iter().map(|a| {
                let mut o = json!({"l": a.label});
                if let Some(u) = &a.link {
                    o["u"] = u.clone().into();
                }
                if let Some(id) = &a.id {
                    o["id"] = id.clone().into();
                }
                o
            });
            j.insert("ac".into(), ac.collect());
        }
        if !self.footer.is_empty() {
            j.insert("ft".into(), self.footer.clone().into());
        }
        if let Some(d) = &self.data {
            j.insert("d".into(), d.clone());
        }
        Value::Object(j)
    }

    /// A card from what came, as much of it as a card may hold; `None` where it is not one.
    pub fn from_json(j: &Value) -> Option<Embed> {
        if !j.is_object() {
            return None;
        }
        let kind = j
            .get("k")
            .and_then(Value::as_str)
            .filter(|k| is_kind(k))
            .unwrap_or("card");
        let fields: Vec<EmbedField> = j
            .get("fl")
            .and_then(Value::as_array)
            .map(|l| {
                l.iter()
                    .filter_map(|f| {
                        let value = text_of(f, "v", FIELD_VALUE_MOST);
                        (!value.is_empty()).then(|| EmbedField {
                            name: text_of(f, "n", FIELD_NAME_MOST),
                            value,
                        })
                    })
                    .take(FIELDS_MOST)
                    .collect()
            })
            .unwrap_or_default();
        let actions: Vec<EmbedAction> = j
            .get("ac")
            .and_then(Value::as_array)
            .map(|l| {
                l.iter()
                    .filter_map(|a| {
                        let label = text_of(a, "l", LABEL_MOST);
                        let link = a.get("u").and_then(Value::as_str).and_then(link_of);
                        let id = a
                            .get("id")
                            .and_then(Value::as_str)
                            .filter(|s| is_action_id(s))
                            .map(String::from);
                        (!label.is_empty() && (link.is_some() || id.is_some()))
                            .then_some(EmbedAction { label, link, id })
                    })
                    .take(ACTIONS_MOST)
                    .collect()
            })
            .unwrap_or_default();
        let e = Embed {
            kind: kind.into(),
            title: text_of(j, "ti", TITLE_MOST),
            description: text_of(j, "ds", DESCRIPTION_MOST),
            link: j.get("u").and_then(Value::as_str).and_then(link_of),
            color: j.get("c").and_then(Value::as_str).and_then(color_of),
            fields,
            actions,
            footer: text_of(j, "ft", FOOTER_MOST),
            data: j.get("d").and_then(data_of),
        };
        let shows = !e.title.is_empty()
            || !e.description.is_empty()
            || !e.fields.is_empty()
            || e.link.is_some();
        shows.then_some(e)
    }

    /// The cards in a message's `em`: the first [MOST] that read as cards.
    pub fn list_from_json(em: Option<&Value>) -> Vec<Embed> {
        em.and_then(Value::as_array)
            .map(|l| l.iter().filter_map(Embed::from_json).take(MOST).collect())
            .unwrap_or_default()
    }

    /// Why this card can't be sent as it is, where it can't: what a reader would leave off is refused here instead, so
    /// a writer learns of it. Long words are cut, as a message's are.
    pub fn check(&self) -> Result<(), String> {
        if !is_kind(&self.kind) {
            return Err(format!(
                "an embed's kind is a short lowercase word ([a-z0-9_.-], 32 at most), not {:?}",
                self.kind
            ));
        }
        if let Some(u) = &self.link {
            if link_of(u).is_none() {
                return Err(format!(
                    "an embed's link is https:// only, 1024 characters at most: {u:?}"
                ));
            }
        }
        if let Some(c) = &self.color {
            if color_of(c).is_none() {
                return Err(format!("an embed's colour is #rrggbb, not {c:?}"));
            }
        }
        if self.fields.len() > FIELDS_MOST {
            return Err(format!("an embed has {FIELDS_MOST} fields at most"));
        }
        if self.fields.iter().any(|f| f.value.trim().is_empty()) {
            return Err("an embed's field needs a value".into());
        }
        if self.actions.len() > ACTIONS_MOST {
            return Err(format!("an embed has {ACTIONS_MOST} actions at most"));
        }
        for a in &self.actions {
            if a.label.trim().is_empty() {
                return Err("an embed's action needs a label".into());
            }
            if a.link.is_none() && a.id.is_none() {
                return Err("an embed's action needs a link or an id".into());
            }
            if a.link.as_deref().is_some_and(|u| link_of(u).is_none()) {
                return Err(
                    "an embed action's link is https:// only, 1024 characters at most".into(),
                );
            }
            if a.id.as_deref().is_some_and(|id| !is_action_id(id)) {
                return Err("an embed action's id is [A-Za-z0-9_.:-], 64 at most".into());
            }
        }
        if let Some(d) = &self.data {
            if data_of(d).is_none() {
                return Err(format!(
                    "an embed's data is a JSON object of {DATA_MOST} bytes at most"
                ));
            }
        }
        if self.title.trim().is_empty()
            && self.description.trim().is_empty()
            && self.fields.is_empty()
            && self.link.is_none()
        {
            return Err("an embed needs a title, a description, a field or a link".into());
        }
        Ok(())
    }

    /// The card's line for a reader that doesn't know cards: its title (or kind), and its link.
    pub fn line(&self) -> String {
        let head = if self.title.is_empty() {
            self.kind.as_str()
        } else {
            self.title.as_str()
        };
        match &self.link {
            Some(u) => format!("{head} · {u}"),
            None => head.to_string(),
        }
    }
}

/// A message's `x` where it has cards: a line for each, then its words.
pub fn fallback(text: &str, embeds: &[Embed]) -> String {
    let mut lines: Vec<String> = embeds.iter().map(Embed::line).collect();
    if !text.is_empty() {
        lines.push(text.to_string());
    }
    lines.join("\n")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::chat::Message;

    fn vectors() -> Value {
        serde_json::from_str(include_str!("../../vectors/core.json")).unwrap()
    }

    #[test]
    fn reads_the_vectors_cards() {
        let v = vectors();
        for c in v["embeds"]["cases"].as_array().unwrap() {
            let read: Vec<Value> = Embed::list_from_json(Some(&c["em"]))
                .iter()
                .map(Embed::to_json)
                .collect();
            assert_eq!(Value::from(read), c["read"]);
        }
    }

    #[test]
    fn reads_and_writes_the_vectors_messages() {
        let v = vectors();
        for c in v["embeds"]["messages"].as_array().unwrap() {
            let m = Message::from_json(&c["json"], "someone").unwrap();
            assert_eq!(m.text, c["text"].as_str().unwrap());
            assert_eq!(
                Value::from(m.embeds.iter().map(Embed::to_json).collect::<Vec<_>>()),
                c["json"]["em"]
            );
            let mut again = m.clone();
            again.raw = Value::Null;
            assert_eq!(again.to_json(), c["json"]);
        }
    }

    #[test]
    fn check_refuses_what_a_reader_would_leave_off() {
        let ok = Embed::new("trade")
            .title("BTC long")
            .link("https://x.example/t/1")
            .field("Entry", "1")
            .action("Open", None, Some("open"));
        assert!(ok.check().is_ok());
        assert!(Embed::new("Trade").title("x").check().is_err());
        assert!(Embed::new("trade").check().is_err());
        assert!(Embed::new("trade")
            .title("x")
            .link("http://x.example")
            .check()
            .is_err());
        assert!(Embed::new("trade")
            .title("x")
            .link("tradeapp://t/1")
            .check()
            .is_err());
        assert!(Embed::new("trade")
            .title("x")
            .color("green")
            .check()
            .is_err());
        assert!(Embed::new("trade")
            .title("x")
            .action("Open", None, None)
            .check()
            .is_err());
        assert!(Embed::new("trade")
            .title("x")
            .data(json!([1]))
            .check()
            .is_err());
        assert!(Embed::new("trade")
            .title("x")
            .data(json!({"a": "x".repeat(DATA_MOST)}))
            .check()
            .is_err());
    }
}
