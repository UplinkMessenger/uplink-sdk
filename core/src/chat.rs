//! A space's chat (`lib/voice/hangout.dart`, `HangoutRoom`): its room on the hub, sealed with the space's key, where
//! messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its kind in `t`.
//!
//! Who wrote what: a message, an edit, a deletion and a kick are signed by whoever says them (`PROTOCOL.md`, and
//! [sign_packet] here), so neither the relay nor another member can say one in someone's name. What an app that
//! doesn't sign yet writes is read as before: its writer is the one the hub says sent it.
//!
//! History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
//! joins later; coming in, a device also asks (`sync?`) for what it missed, and the one there with the lowest name
//! answers (`hist`), so one copy comes back, not one from each. A signed message in an answer is read by its own
//! signature; an unsigned one only from an answerer who may manage the space.

use std::collections::{BTreeMap, HashMap};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use serde_json::{json, Map, Value};
use tokio::sync::broadcast;

use crate::crypto;
use crate::embed::{self, Embed};
use crate::hub::{Hub, HubEvent};
use crate::roster::{Perm, Roster};
use crate::space::Space;
use crate::text::{self, time_of, AHEAD_MOST_MS, NAME_MOST, WORDS_MOST};
use crate::Error;

/// The most messages kept here and handed to someone catching up.
pub const KEEP: usize = 5000;
const ANSWER_MOST: usize = 1000;
/// The most bytes in a message as said, to go in one of the hub's packets (64 KB, sealed) and one lot of a history.
pub const MESSAGE_MOST: usize = 48_000;
/// A history's entry for a signed message carries the message's own fields too, for readers that don't know signed
/// packets, where it stays under this many bytes.
const BOTH_MOST: usize = 24_000;
/// The most bytes in one entry of a history: with more it fits no packet, and the hub closes whoever sends it. A signed
/// message full of quotes can grow past it, its packet being written as a string in the entry.
const ENTRY_MOST: usize = 64_000;
/// The most messages waiting for the post their thread hangs from.
const WAITING_MOST: usize = 1000;
/// The most people held as here.
pub const PRESENT_MOST: usize = 1000;
/// How often one asker's catching up is answered: this many times in this long (a device coming back after a dropped
/// connection asks again).
const ANSWERS_MOST: usize = 3;
const ANSWERS_IN: Duration = Duration::from_secs(30);

/// What a signed packet signs: `ghost-hangout signed v1|<chat room>|<kind>|` and `fields`, the packet's fields as a
/// compact JSON object with the signer's public key in `k` (and no `t` or `sg`).
pub fn signed_message(room: &str, kind: &str, fields: &str) -> Vec<u8> {
    format!("ghost-hangout signed v1|{room}|{kind}|{fields}").into_bytes()
}

/// A packet of `kind` (`msg`, `edit`, `del`, `kick`) signed by `keys` for the chat room `room`: the text said in the
/// room, `{"t":"<kind>","sg":"<signature>",` and then `fields` (with `k` added) without its first brace.
pub fn sign_packet(
    keys: &crypto::Keys,
    room: &str,
    kind: &str,
    mut fields: Map<String, Value>,
) -> String {
    fields.remove("t");
    fields.remove("sg");
    fields.insert("k".into(), keys.public_hex().into());
    let body = Value::Object(fields).to_string();
    let sig = hex::encode(keys.sign(&signed_message(room, kind, &body)));
    format!("{{\"t\":\"{kind}\",\"sg\":\"{sig}\",{}", &body[1..])
}

/// Reads a signed packet's text (`clear`) of `kind` said in `room`: its fields and the name of whoever signed it, or
/// `None` where it is not exactly what [sign_packet] writes or its signature doesn't check out.
pub fn open_signed(clear: &str, kind: &str, room: &str) -> Option<(Value, String)> {
    let rest = clear.strip_prefix(&format!("{{\"t\":\"{kind}\",\"sg\":\""))?;
    let sig = rest.get(..128).filter(|s| text::is_hex(s, 128))?;
    let body = format!("{{{}", rest[128..].strip_prefix("\",")?);
    let fields: Value = serde_json::from_str(&body).ok()?;
    let o = fields.as_object()?;
    if o.contains_key("t") || o.contains_key("sg") {
        return None;
    }
    let key = hex::decode(o.get("k")?.as_str().filter(|k| text::is_hex(k, 66))?).ok()?;
    let sig = hex::decode(sig).ok()?;
    crypto::verify(&key, &signed_message(room, kind, &body), &sig)
        .then(|| (fields.clone(), crypto::id_of(&key)))
}

/// A message in a space's chat.
#[derive(Clone, Debug, PartialEq)]
pub struct Message {
    /// 16 hex digits, made by its writer.
    pub id: String,
    /// Its writer's name on the hub, as the hub said it.
    pub from: String,
    /// The name its writer wrote under.
    pub name: String,
    /// The words.
    pub text: String,
    /// When it was written, in milliseconds since 1970.
    pub at: u64,
    /// When it was last edited.
    pub edited: Option<u64>,
    /// The message it replies to.
    pub reply_to: Option<String>,
    /// The thread it is in: the id of the message the thread hangs from.
    pub thread: Option<String>,
    /// Its cards ([crate::embed]): what an app built on Uplink put in it.
    pub embeds: Vec<Embed>,
    /// Everything it said, for what this crate doesn't read yet (files, stickers, polls…).
    pub raw: Value,
    /// Whether its writer signed it: `from` is then the name of the key that signed, whatever the relay said.
    /// Where false, `from` is only who the relay (or, in a history, a manager of the space) says wrote it.
    pub signed: bool,
    /// The signed packet it came in, to hand on in a history.
    pub packet: Option<String>,
    /// Its latest signed edit's packet, handed on after it.
    pub edit_packet: Option<String>,
}

impl Message {
    /// As said in the room: who wrote it is not in it, since the hub says who sent it.
    pub fn to_json(&self) -> Value {
        let mut m = json!({"id": self.id, "x": self.text, "at": self.at, "n": self.name});
        if !self.embeds.is_empty() {
            m["x"] = embed::fallback(&self.text, &self.embeds).into();
            m["w"] = self.text.clone().into();
            m["em"] = self.embeds.iter().map(Embed::to_json).collect();
        }
        if let Some(e) = self.edited {
            m["ed"] = e.into();
        }
        if let Some(r) = &self.reply_to {
            m["rp"] = json!({"id": r});
        }
        if let Some(t) = &self.thread {
            m["th"] = t.clone().into();
        }
        m
    }

    /// From what `from` said; `None` where it is not a message.
    pub fn from_json(j: &Value, from: &str) -> Option<Message> {
        if text::depth(j) > text::MESSAGE_DEPTH_MOST {
            return None;
        }
        let id = j["id"].as_str()?;
        let x = j["x"].as_str()?;
        let at = time_of(j.get("at"))?;
        let embeds = Embed::list_from_json(j.get("em"));
        let extras = j.get("a").is_some()
            || j.get("st").is_some()
            || j.get("pl").is_some()
            || !embeds.is_empty();
        let text = if extras {
            j["w"].as_str().unwrap_or("")
        } else {
            x
        }
        .trim();
        if text.is_empty() && !extras {
            return None;
        }
        let text: String = text.chars().take(WORDS_MOST).collect();
        let thread = j["th"]
            .as_str()
            .filter(|t| !t.is_empty() && t.chars().count() <= 64 && *t != id)
            .map(String::from);
        Some(Message {
            id: id.into(),
            from: from.into(),
            name: text::cut(j["n"].as_str().unwrap_or(""), NAME_MOST),
            text,
            at,
            edited: time_of(j.get("ed")),
            reply_to: j["rp"]["id"].as_str().map(String::from),
            thread,
            embeds,
            raw: j.clone(),
            signed: false,
            packet: None,
            edit_packet: None,
        })
    }

    /// What a history says of it: a signed message by its packet (and its latest signed edit after it), with its own
    /// fields beside the packet where that stays small, for readers that don't know signed packets.
    fn stored(&self) -> Vec<Value> {
        let mut j = if self.raw.is_object() {
            self.raw.clone()
        } else {
            self.to_json()
        };
        if let Some(at) = self.edited {
            // The words as they stand now: what a reader that knows no packets shows.
            let now = self.to_json();
            j["x"] = now["x"].clone();
            // A message with files, a sticker, a poll or cards has its words in `w` ([Message::from_json]).
            if ["a", "st", "pl", "em"].iter().any(|k| j.get(k).is_some()) {
                j["w"] = self.text.clone().into();
            }
            j["ed"] = at.into();
        }
        j["f"] = self.from.clone().into();
        let fits = |j: &Value| j.to_string().len() <= ENTRY_MOST;
        let Some(p) = &self.packet else {
            return if fits(&j) { vec![j] } else { vec![] };
        };
        if let Some(o) = j.as_object_mut() {
            for k in ["k", "t", "sg"] {
                o.remove(k);
            }
            o.insert("p".into(), p.clone().into());
        }
        if j.to_string().len() > BOTH_MOST {
            j = json!({"f": self.from, "p": p});
        }
        let mut out = vec![j];
        if let Some(e) = &self.edit_packet {
            out.push(json!({"f": self.from, "p": e}));
        }
        out.retain(fits);
        out
    }
}

/// Someone in the space's chat.
#[derive(Clone, Debug, PartialEq)]
pub struct Person {
    pub id: String,
    pub name: String,
    pub username: Option<String>,
}

/// What happens in a space's chat.
#[derive(Clone, Debug)]
pub enum ChatEvent {
    /// A message, new or caught up on.
    Message(Message),
    /// A message was edited.
    Edited { id: String, text: String },
    /// A message was taken away.
    Deleted { id: String },
    /// Someone said who they are.
    Hello(Person),
    /// Someone left.
    Left { id: String },
    /// Someone started or stopped typing.
    Typing { id: String, on: bool },
    /// A newer roster was taken.
    Roster(Roster),
    /// This install was put out of the space.
    Removed { banned: bool },
    /// The relay connection closed (`code` as [HubEvent::Closed] said it).
    Closed { code: Option<u16> },
}

struct State {
    me: String,
    name: String,
    space: Space,
    room: String,
    roster: Roster,
    messages: BTreeMap<(u64, String), Message>,
    by_id: HashMap<String, (u64, String)>,
    present: HashMap<String, Person>,
    /// Messages in a thread whose post isn't held yet, by that post's id.
    waiting: HashMap<String, Vec<Message>>,
    waiting_count: usize,
    /// When each asker's catching up was last answered.
    answered: HashMap<String, Vec<Instant>>,
}

impl State {
    fn add(&mut self, m: Message) -> bool {
        if self.by_id.contains_key(&m.id) {
            return false;
        }
        let key = (m.at, m.id.clone());
        self.by_id.insert(m.id.clone(), key.clone());
        self.messages.insert(key, m);
        while self.messages.len() > KEEP {
            if let Some((k, m)) = self.messages.pop_first() {
                self.by_id.remove(&m.id);
                let _ = k;
            }
        }
        true
    }

    fn get(&self, id: &str) -> Option<&Message> {
        self.by_id.get(id).and_then(|k| self.messages.get(k))
    }

    /// Takes `m` where the roster lets its writer write it, its thread's post held (or held for later where the post
    /// isn't here yet). Answers what was added: itself, and the comments that were waiting for it.
    fn take(&mut self, m: Message) -> Vec<Message> {
        if self.by_id.contains_key(&m.id) || m.at > now_ms() + AHEAD_MOST_MS {
            return vec![];
        }
        match &m.thread {
            None => {
                if !self.roster.can(&m.from, Perm::Chat) || !self.add(m.clone()) {
                    return vec![];
                }
                let mut out = vec![m.clone()];
                for c in self.unwait(&m.id) {
                    if self.roster.can(&c.from, Perm::Comment) && self.add(c.clone()) {
                        out.push(c);
                    }
                }
                out
            }
            Some(post) => match self.get(post).map(|p| p.thread.is_some()) {
                // A thread hangs from a post, not from a comment.
                Some(true) => vec![],
                Some(false) => {
                    if self.roster.can(&m.from, Perm::Comment) && self.add(m.clone()) {
                        vec![m]
                    } else {
                        vec![]
                    }
                }
                None => {
                    if self.waiting_count < WAITING_MOST {
                        let lot = self.waiting.entry(post.clone()).or_default();
                        if lot.iter().all(|w| w.id != m.id) {
                            self.waiting_count += 1;
                            lot.push(m);
                        }
                    }
                    vec![]
                }
            },
        }
    }

    fn unwait(&mut self, post: &str) -> Vec<Message> {
        let lot = self.waiting.remove(post).unwrap_or_default();
        self.waiting_count -= lot.len();
        lot
    }
}

/// A space's chat, open: joined on the hub, hearing and saying.
#[derive(Clone)]
pub struct SpaceChat {
    hub: Hub,
    state: Arc<Mutex<State>>,
    events: broadcast::Sender<ChatEvent>,
}

fn now_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

impl SpaceChat {
    /// Joins `space`'s chat on `hub`, as `name`, and asks for what was missed.
    pub async fn open(hub: &Hub, space: Space, name: &str) -> Result<SpaceChat, Error> {
        Self::open_with_roster(hub, space, name, None).await
    }

    /// [SpaceChat::open], starting from a roster held from before (kept from a [ChatEvent::Roster], say), believed
    /// where it is signed for the space's owner: the hub keeps only a room's newest packets, so a roster said long ago
    /// may no longer be among them.
    pub async fn open_with_roster(
        hub: &Hub,
        space: Space,
        name: &str,
        held: Option<Roster>,
    ) -> Result<SpaceChat, Error> {
        let room = space.chat_room();
        let first = if space.owner.is_empty() {
            Roster::first("", space.kind)
        } else {
            Roster::first_in(&space.owner, space.kind, &room)
        };
        let roster = match held {
            Some(r) if r.newer_than(&first) && r.trusted_in(&space.owner, &room) => r,
            _ => first,
        };
        let state = State {
            me: hub.id().to_string(),
            name: name.to_string(),
            roster,
            room: room.clone(),
            space: space.clone(),
            messages: BTreeMap::new(),
            by_id: HashMap::new(),
            present: HashMap::new(),
            waiting: HashMap::new(),
            waiting_count: 0,
            answered: HashMap::new(),
        };
        let (events, _) = broadcast::channel(4096);
        let chat = SpaceChat {
            hub: hub.clone(),
            state: Arc::new(Mutex::new(state)),
            events,
        };

        // Listen before joining: the room's kept packets come right after the join's answer.
        let mut rx = hub.events();
        let weak = Arc::downgrade(&chat.state);
        let (hub2, events2) = (hub.clone(), chat.events.clone());
        tokio::spawn(async move {
            loop {
                let e = match rx.recv().await {
                    Ok(e) => e,
                    Err(broadcast::error::RecvError::Lagged(_)) => continue,
                    Err(_) => break,
                };
                let Some(state) = weak.upgrade() else { break };
                let chat = SpaceChat {
                    hub: hub2.clone(),
                    state,
                    events: events2.clone(),
                };
                match e {
                    HubEvent::RoomPacket {
                        room,
                        from,
                        payload,
                    } if room == chat.room() => chat.heard(&from, &payload),
                    HubEvent::RoomWent { room, id } if room == chat.room() => {
                        chat.state.lock().unwrap().present.remove(&id);
                        let _ = chat.events.send(ChatEvent::Left { id });
                    }
                    HubEvent::RoomCame { room, id } if room == chat.room() => {
                        // A newcomer is told who is here: once, to them alone.
                        chat.greet(Some(&id), false);
                    }
                    HubEvent::Closed { code } => {
                        let _ = chat.events.send(ChatEvent::Closed { code });
                        break;
                    }
                    _ => {}
                }
            }
        });

        hub.join(&room, &space.chat_token(), None).await?;
        chat.greet(None, true);
        chat.ask_sync();
        Ok(chat)
    }

    /// Everything that happens from now on.
    pub fn events(&self) -> broadcast::Receiver<ChatEvent> {
        self.events.subscribe()
    }

    /// The space.
    pub fn space(&self) -> Space {
        self.state.lock().unwrap().space.clone()
    }

    fn room(&self) -> String {
        self.state.lock().unwrap().room.clone()
    }

    /// The messages held, oldest first.
    pub fn messages(&self) -> Vec<Message> {
        self.state
            .lock()
            .unwrap()
            .messages
            .values()
            .cloned()
            .collect()
    }

    /// Who has said they are here.
    pub fn people(&self) -> Vec<Person> {
        self.state
            .lock()
            .unwrap()
            .present
            .values()
            .cloned()
            .collect()
    }

    /// The roster believed now.
    pub fn roster(&self) -> Roster {
        self.state.lock().unwrap().roster.clone()
    }

    fn say(&self, what: Value, keep: bool, to: Option<&str>) -> Result<(), Error> {
        self.say_text(&what.to_string(), keep, to)
    }

    /// Signs `fields` as a packet of `kind` and says it. Answers the packet's text, to hand on in a history.
    fn say_signed(
        &self,
        kind: &str,
        fields: Value,
        keep: bool,
        to: Option<&str>,
    ) -> Result<String, Error> {
        let fields = fields.as_object().cloned().unwrap_or_default();
        let packet = sign_packet(self.hub.keys(), &self.room(), kind, fields);
        self.say_text(&packet, keep, to)?;
        Ok(packet)
    }

    fn say_text(&self, text: &str, keep: bool, to: Option<&str>) -> Result<(), Error> {
        let (room, key) = {
            let s = self.state.lock().unwrap();
            (s.room.clone(), s.space.key())
        };
        let sealed = crypto::seal(&key, text.as_bytes())?;
        match to {
            Some(to) if !keep => self.hub.send_room_to(&room, to, &sealed),
            _ => self.hub.send_room(&room, &sealed, keep),
        }
    }

    fn greet(&self, to: Option<&str>, ask: bool) {
        let name = self.state.lock().unwrap().name.clone();
        let mut hi = json!({"t": "hi", "n": name, "a": false});
        if ask {
            hi["q"] = true.into();
        }
        let _ = self.say(hi, false, to);
    }

    fn ask_sync(&self) {
        let (since, version, epoch) = {
            let s = self.state.lock().unwrap();
            (
                s.messages.values().last().map(|m| m.at).unwrap_or(0),
                s.roster.version,
                s.roster.epoch,
            )
        };
        let _ = self.say(
            json!({"t": "sync?", "since": since, "v": version, "e": epoch, "av": 0, "pv": 0}),
            false,
            None,
        );
    }

    /// The name this install writes under.
    pub fn name(&self) -> String {
        self.state.lock().unwrap().name.clone()
    }

    /// Writes under `name` from now on, and tells everyone here.
    pub fn rename(&self, name: &str) {
        self.state.lock().unwrap().name = text::cut(name, NAME_MOST);
        self.greet(None, false);
    }

    /// Writes `text` in the chat. Answers the message as sent.
    pub async fn send(&self, text: &str) -> Result<Message, Error> {
        self.send_with(text, None, None).await
    }

    /// Writes `text` with cards ([Embed]) under it; `text` may be empty where there are cards. Refuses a card a reader
    /// would leave off, and a message too big for one of the hub's packets.
    pub async fn send_embeds(&self, text: &str, embeds: &[Embed]) -> Result<Message, Error> {
        self.send_full(text, embeds, None, None).await
    }

    /// Writes `text` as a reply to `reply_to`, or in the thread hanging from `thread`.
    pub async fn send_with(
        &self,
        text: &str,
        reply_to: Option<&str>,
        thread: Option<&str>,
    ) -> Result<Message, Error> {
        self.send_full(text, &[], reply_to, thread).await
    }

    /// Writes `text`, with cards, as a reply or in a thread: any of them.
    pub async fn send_full(
        &self,
        text: &str,
        embeds: &[Embed],
        reply_to: Option<&str>,
        thread: Option<&str>,
    ) -> Result<Message, Error> {
        let text = text.trim();
        if text.is_empty() && embeds.is_empty() {
            return Err(Error::Other("nothing to send".into()));
        }
        if embeds.len() > embed::MOST {
            return Err(Error::Other(format!(
                "a message has {} embeds at most",
                embed::MOST
            )));
        }
        for e in embeds {
            e.check().map_err(Error::Other)?;
        }
        // As every reader will read them: trimmed and cut.
        let embeds: Vec<Embed> = embeds
            .iter()
            .filter_map(|e| Embed::from_json(&e.to_json()))
            .collect();
        let (me, name, may, comments) = {
            let s = self.state.lock().unwrap();
            if let Some(post) = thread.and_then(|t| s.get(t)) {
                if post.thread.is_some() {
                    return Err(Error::Other(
                        "a thread hangs from a post, not from a comment".into(),
                    ));
                }
            }
            (
                s.me.clone(),
                s.name.clone(),
                s.roster.can(&s.me, Perm::to_write(thread.is_some())),
                s.roster.can(&s.me, Perm::Comment),
            )
        };
        if !may {
            return Err(Error::NotAllowed(if comments {
                "this space's roles let you comment, not post"
            } else {
                "this space's roles don't let you write"
            }));
        }
        let mut m = Message {
            id: hex::encode(crypto::random_bytes(8)),
            from: me,
            name: text::cut(&name, NAME_MOST),
            text: text.chars().take(WORDS_MOST).collect(),
            at: now_ms(),
            edited: None,
            reply_to: reply_to.map(String::from),
            thread: thread.map(String::from),
            embeds,
            raw: Value::Null,
            signed: true,
            packet: None,
            edit_packet: None,
        };
        let fields = m.to_json();
        if fields.to_string().len() > MESSAGE_MOST {
            return Err(Error::Other(format!(
                "too big: a message is {MESSAGE_MOST} bytes at most"
            )));
        }
        // With its signer's key, which nests nothing.
        if text::depth(&fields) > text::MESSAGE_DEPTH_MOST {
            return Err(Error::Other(format!(
                "too deep: a message nests {} objects and lists at most",
                text::MESSAGE_DEPTH_MOST
            )));
        }
        let packet = self.say_signed("msg", fields, true, None)?;
        m.raw = serde_json::from_str(&packet).unwrap_or(Value::Null);
        m.packet = Some(packet);
        self.state.lock().unwrap().take(m.clone());
        Ok(m)
    }

    /// Edits one of this install's own messages.
    pub fn edit(&self, id: &str, text: &str) -> Result<(), Error> {
        let text = text::cut(text, WORDS_MOST);
        let at = {
            let s = self.state.lock().unwrap();
            let m = s.get(id).ok_or(Error::Other("no such message".into()))?;
            if m.from != s.me {
                return Err(Error::NotAllowed("only its writer edits a message"));
            }
            // Later than the last edit, or no reader would take it.
            now_ms().max(m.edited.map_or(0, |e| e + 1))
        };
        let packet = self.say_signed("edit", json!({"id": id, "x": text, "ed": at}), true, None)?;
        let mut s = self.state.lock().unwrap();
        if let Some(k) = s.by_id.get(id).cloned() {
            let m = s.messages.get_mut(&k).unwrap();
            m.text = text;
            m.edited = Some(at);
            m.edit_packet = Some(packet);
        }
        Ok(())
    }

    /// Takes a message away: one's own, or anyone's below one with the right to manage messages.
    pub fn delete(&self, id: &str) -> Result<(), Error> {
        {
            let s = self.state.lock().unwrap();
            if let Some(m) = s.get(id) {
                let r = &s.roster;
                if !(m.from == s.me
                    || r.is_owner(&s.me)
                    || (r.can(&s.me, Perm::ManageMessages) && r.outranks(&s.me, &m.from)))
                {
                    return Err(Error::NotAllowed("you can't delete that message"));
                }
            }
        }
        self.say_signed("del", json!({"id": id}), true, None)?;
        self.drop_message(id);
        Ok(())
    }

    /// Says this install is typing, or stopped.
    pub fn typing(&self, on: bool) -> Result<(), Error> {
        self.say(json!({"t": "typing", "on": on}), false, None)
    }

    /// Signs and says a new roster, made by `change` from the one held. Only the owner and admins can; the owner's
    /// always replaces whatever an admin signed before it (it starts a new epoch: [Roster::next_by]).
    pub fn update_roster(&self, change: impl FnOnce(&mut Roster)) -> Result<Roster, Error> {
        let keys = self.hub.keys().clone();
        let (next, owner, room, held) = {
            let s = self.state.lock().unwrap();
            if !s.roster.can_manage(&s.me) {
                return Err(Error::NotAllowed(
                    "only the owner and admins change the roles",
                ));
            }
            let mut n = s.roster.next_by(&s.me).map_err(Error::NotAllowed)?;
            let (epoch, version) = (n.epoch, n.version);
            change(&mut n);
            (n.epoch, n.version) = (epoch, version);
            (
                n.signed_by(&keys),
                s.space.owner.clone(),
                s.room.clone(),
                s.roster.clone(),
            )
        };
        if !next.trusted_in(&owner, &room) || !next.newer_than(&held) {
            return Err(Error::NotAllowed("that roster would not be believed"));
        }
        self.say(json!({"t": "roster", "r": next.to_json()}), true, None)?;
        self.take_roster(next.clone());
        Ok(next)
    }

    /// Bans `id` for good and puts them out now.
    pub fn ban(&self, id: &str) -> Result<(), Error> {
        {
            let s = self.state.lock().unwrap();
            if !s.roster.can(&s.me, Perm::Ban) || !s.roster.outranks(&s.me, id) {
                return Err(Error::NotAllowed("you can't ban them"));
            }
        }
        let id2 = id.to_string();
        self.update_roster(move |r| {
            r.banned.insert(id2);
        })?;
        self.say_signed("kick", json!({"to": id}), false, None)
            .map(|_| ())
    }

    /// Lets `id` back in.
    pub fn unban(&self, id: &str) -> Result<(), Error> {
        let id2 = id.to_string();
        self.update_roster(move |r| {
            r.banned.remove(&id2);
        })
        .map(|_| ())
    }

    /// Mutes `id` in the space's calls, for everyone (`on` false lifts it). Written in the roster, so only the owner
    /// and admins can.
    pub fn mute(&self, id: &str, on: bool) -> Result<(), Error> {
        {
            let s = self.state.lock().unwrap();
            if !s.roster.can(&s.me, Perm::MuteOthers) || !s.roster.outranks(&s.me, id) {
                return Err(Error::NotAllowed("you can't mute them"));
            }
        }
        let id2 = id.to_string();
        self.update_roster(move |r| {
            if on {
                r.muted.insert(id2);
            } else {
                r.muted.remove(&id2);
            }
        })
        .map(|_| ())
    }

    /// Says the roster held again, kept, so the hub keeps it among the room's newest packets for whoever joins
    /// later. The hub keeps only so many (300 by default); in a busy space a keeper says it again now and then. It is
    /// the same signed roster, so nobody holding it changes anything. Does nothing where no one has signed one yet.
    pub fn announce_roster(&self) -> Result<(), Error> {
        let r = self.roster();
        if r.sig.is_none() {
            return Ok(());
        }
        self.say(json!({"t": "roster", "r": r.to_json()}), true, None)
    }

    /// Gives `id` a role (`moderator`, `member`, or one of the space's own). Admin is [SpaceChat::grant_admin].
    pub fn set_role(&self, id: &str, role: &str) -> Result<(), Error> {
        if role == crate::roster::Role::ADMIN {
            return self.grant_admin(id);
        }
        let (id2, role2) = (id.to_string(), role.to_string());
        self.update_roster(move |r| {
            r.assigned.insert(id2.clone(), role2);
            r.admin_grants.remove(&id2);
        })
        .map(|_| ())
    }

    /// Names `id` an admin: only the owner can.
    pub fn grant_admin(&self, id: &str) -> Result<(), Error> {
        let keys = self.hub.keys().clone();
        let id2 = id.to_string();
        if !self.state.lock().unwrap().roster.is_owner(&keys.id()) {
            return Err(Error::NotAllowed("only the owner names admins"));
        }
        self.update_roster(move |r| r.grant_admin(&keys, &id2))
            .map(|_| ())
    }

    /// Puts `id` out now; they can come back.
    pub fn remove(&self, id: &str) -> Result<(), Error> {
        {
            let s = self.state.lock().unwrap();
            if !s.roster.can(&s.me, Perm::RemoveMembers) || !s.roster.outranks(&s.me, id) {
                return Err(Error::NotAllowed("you can't remove them"));
            }
        }
        self.say_signed("kick", json!({"to": id}), false, None)
            .map(|_| ())
    }

    /// Leaves the chat's room.
    pub fn close(&self) {
        let _ = self.hub.leave(&self.room());
    }

    fn drop_message(&self, id: &str) {
        let mut s = self.state.lock().unwrap();
        if let Some(k) = s.by_id.remove(id) {
            s.messages.remove(&k);
            drop(s);
            let _ = self.events.send(ChatEvent::Deleted { id: id.into() });
        }
    }

    fn take_roster(&self, r: Roster) {
        self.state.lock().unwrap().roster = r.clone();
        let _ = self.events.send(ChatEvent::Roster(r));
    }

    /// Whether this install answers `asker`'s catching up: the lowest name of those here besides them.
    fn answers(&self, asker: &str) -> bool {
        let s = self.state.lock().unwrap();
        let lowest = s.present.keys().filter(|id| *id != asker).min();
        lowest.is_none_or(|l| s.me.as_str() <= l.as_str())
    }

    fn heard(&self, from: &str, payload: &[u8]) {
        let (key, me, room) = {
            let s = self.state.lock().unwrap();
            (s.space.key(), s.me.clone(), s.room.clone())
        };
        let Some(clear) = crypto::open(&key, payload) else {
            return;
        };
        let Ok(clear) = String::from_utf8(clear) else {
            return;
        };
        let Ok(m) = serde_json::from_str::<Value>(&clear) else {
            return;
        };
        if text::depth(&m) > text::DEPTH_MOST {
            return;
        }
        if let Some(to) = m["to"].as_str() {
            if to != me {
                return;
            }
        }
        if self.roster().banned.contains(from) {
            return;
        }
        self.read(&m, &clear, from, &me, &room, from);
    }

    /// Reads one packet (`m`, whose text is `clear`) that `from` sent: where it is signed, its writer is who signed it
    /// and its fields are the signed ones; where not, its writer is `from` (or, in a history, who it names).
    fn read(&self, m: &Value, clear: &str, from: &str, me: &str, room: &str, sender: &str) {
        let kind = m["t"].as_str().unwrap_or("");
        let (fields, writer, signed) = if m.get("sg").is_some() {
            match open_signed(clear, kind, room) {
                Some((f, id)) => (f, id, true),
                None => return,
            }
        } else {
            (m.clone(), from.to_string(), false)
        };
        let m = &fields;
        let roster = self.roster();
        // Banned, whoever hands on what they signed.
        if signed && roster.banned.contains(&writer) {
            return;
        }
        match kind {
            "typing" if writer != me => {
                let _ = self.events.send(ChatEvent::Typing {
                    id: writer,
                    on: m["on"] == true,
                });
            }
            "hi" if writer != me => {
                let p = Person {
                    id: writer.clone(),
                    name: text::cut(m["n"].as_str().unwrap_or(""), NAME_MOST),
                    username: m["u"].as_str().map(|u| text::cut(u, NAME_MOST)),
                };
                {
                    let mut s = self.state.lock().unwrap();
                    if s.present.len() >= PRESENT_MOST && !s.present.contains_key(&writer) {
                        return;
                    }
                    s.present.insert(writer.clone(), p.clone());
                }
                let _ = self.events.send(ChatEvent::Hello(p));
                if m["q"] == true {
                    self.greet(Some(&writer), false);
                }
            }
            "msg" => {
                if let Some(mut msg) = Message::from_json(m, &writer) {
                    msg.signed = signed;
                    msg.packet = signed.then(|| clear.to_string());
                    self.take(msg);
                }
            }
            "hist" => {
                let from_manager = roster.can_manage(sender);
                for j in m["m"].as_array().into_iter().flatten() {
                    if let Some(p) = j["p"].as_str() {
                        // Signed: read as it would be said live, by its own signature.
                        let Ok(inner) = serde_json::from_str::<Value>(p) else {
                            continue;
                        };
                        if inner.get("sg").is_some()
                            && matches!(inner["t"].as_str(), Some("msg" | "edit"))
                        {
                            self.read(&inner, p, from, me, room, sender);
                        }
                        continue;
                    }
                    // Unsigned: the writer it names is only the answerer's word, taken from who may manage the space.
                    let Some(f) = j["f"].as_str().filter(|_| from_manager) else {
                        continue;
                    };
                    if let Some(msg) = Message::from_json(j, f) {
                        self.take(msg);
                    }
                }
            }
            "edit" => {
                let (Some(id), Some(x), Some(at)) =
                    (m["id"].as_str(), m["x"].as_str(), time_of(m.get("ed")))
                else {
                    return;
                };
                if at > now_ms() + AHEAD_MOST_MS {
                    return;
                }
                let text = text::cut(x, WORDS_MOST);
                let mut s = self.state.lock().unwrap();
                let Some(k) = s.by_id.get(id).cloned() else {
                    return;
                };
                let msg = s.messages.get_mut(&k).unwrap();
                if msg.from == writer && (signed || !msg.signed) && at > msg.edited.unwrap_or(0) {
                    msg.text = text.clone();
                    msg.edited = Some(at);
                    msg.edit_packet = signed.then(|| clear.to_string());
                    drop(s);
                    let _ = self.events.send(ChatEvent::Edited {
                        id: id.into(),
                        text,
                    });
                }
            }
            "del" => {
                let Some(id) = m["id"].as_str() else { return };
                let ok = {
                    let s = self.state.lock().unwrap();
                    s.get(id).map(|msg| {
                        (signed || !msg.signed)
                            && (msg.from == writer
                                || roster.is_owner(&writer)
                                || (roster.can(&writer, Perm::ManageMessages)
                                    && roster.outranks(&writer, &msg.from)))
                    })
                };
                if ok == Some(true) {
                    self.drop_message(id);
                }
            }
            "roster" => {
                let owner = self.state.lock().unwrap().space.owner.clone();
                if let Some(r) = Roster::from_json(&m["r"]) {
                    if r.newer_than(&roster) && r.trusted_in(&owner, room) {
                        self.take_roster(r);
                    }
                }
            }
            "kick" if m["to"] == me => {
                if roster.can(&writer, Perm::RemoveMembers) && roster.outranks(&writer, me) {
                    let _ = self.events.send(ChatEvent::Removed {
                        banned: roster.banned.contains(me),
                    });
                    self.close();
                }
            }
            "sync?" if writer != me => {
                if !self.may_answer(&writer) {
                    return;
                }
                if self.answers(&writer) {
                    let since = time_of(m.get("since")).unwrap_or(0);
                    let have: Option<std::collections::HashSet<String>> =
                        m["have"].as_array().map(|a| {
                            a.iter()
                                .filter_map(|x| x.as_str().map(String::from))
                                .collect()
                        });
                    let from_at = time_of(m.get("from")).unwrap_or(0);
                    let missed: Vec<Value> = {
                        let s = self.state.lock().unwrap();
                        let all: Vec<&Message> = s
                            .messages
                            .values()
                            .filter(|x| match &have {
                                None => x.at > since,
                                Some(h) => {
                                    (x.at >= from_at || x.at > since)
                                        && !h.contains(&x.id.chars().take(12).collect::<String>())
                                }
                            })
                            .collect();
                        let start = all.len().saturating_sub(ANSWER_MOST);
                        all[start..].iter().flat_map(|x| x.stored()).collect()
                    };
                    // In lots that fit one packet of the relay's 64 KB.
                    let mut lot: Vec<Value> = vec![];
                    let mut size = 0;
                    for x in missed {
                        let n = x.to_string().len();
                        if size + n > 48_000 && !lot.is_empty() {
                            let _ = self.say(
                                json!({"t": "hist", "to": writer, "m": lot}),
                                false,
                                Some(&writer),
                            );
                            lot = vec![];
                            size = 0;
                        }
                        size += n;
                        lot.push(x);
                    }
                    if !lot.is_empty() {
                        let _ = self.say(
                            json!({"t": "hist", "to": writer, "m": lot}),
                            false,
                            Some(&writer),
                        );
                    }
                }
                let theirs = (
                    text::int_in(m.get("e"), 0, text::VERSION_MOST).unwrap_or(0),
                    text::int_in(m.get("v"), 0, text::VERSION_MOST).unwrap_or(-1),
                );
                if roster.sig.is_some() && (roster.epoch, roster.version) > theirs {
                    let _ = self.say(
                        json!({"t": "roster", "to": writer, "r": roster.to_json()}),
                        false,
                        Some(&writer),
                    );
                }
            }
            _ => {}
        }
    }

    /// Takes a message where the roster and its thread let it in, and tells of it (and of the comments it let in).
    fn take(&self, msg: Message) {
        let added = self.state.lock().unwrap().take(msg);
        for m in added {
            let _ = self.events.send(ChatEvent::Message(m));
        }
    }

    /// Whether `asker`'s catching up may be answered now: [ANSWERS_MOST] times in [ANSWERS_IN].
    fn may_answer(&self, asker: &str) -> bool {
        let mut s = self.state.lock().unwrap();
        let now = Instant::now();
        if !s.answered.contains_key(asker) && s.answered.len() >= PRESENT_MOST {
            s.answered
                .retain(|_, t| t.iter().any(|t| now - *t < ANSWERS_IN));
            if s.answered.len() >= PRESENT_MOST {
                return false;
            }
        }
        let times = s.answered.entry(asker.into()).or_default();
        times.retain(|t| now - *t < ANSWERS_IN);
        if times.len() >= ANSWERS_MOST {
            return false;
        }
        times.push(now);
        true
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_history_says_the_words_as_last_edited() {
        let said = json!({"t": "msg", "id": "a1", "x": "first", "at": 1, "n": "N"});
        let mut m = Message::from_json(&said, "w").unwrap();
        m.text = "second".into();
        m.edited = Some(5);
        let j = m.stored();
        let back = Message::from_json(&j[0], "w").unwrap();
        assert_eq!((back.text.as_str(), back.edited), ("second", Some(5)));
        // Words under a file are in `w`.
        let file = json!({"id": "a2", "x": "a photo", "w": "old", "a": [{}], "at": 1, "n": "N"});
        let mut f = Message::from_json(&file, "w").unwrap();
        f.text = "new".into();
        f.edited = Some(5);
        assert_eq!(Message::from_json(&f.stored()[0], "w").unwrap().text, "new");
        m.signed = true;
        m.packet = Some("P".into());
        m.edit_packet = Some("E".into());
        let j = m.stored();
        assert_eq!(
            (j.len(), &j[0]["p"], &j[1]["p"]),
            (2, &json!("P"), &json!("E"))
        );
        assert_eq!((&j[0]["x"], &j[0]["sg"]), (&json!("second"), &Value::Null));
    }

    #[test]
    fn what_is_too_big_to_hand_on_is_left_out_of_a_history() {
        let keys = crypto::Keys::generate();
        let room = "ab".repeat(16);
        let fields = json!({"id": "a1", "x": "\"".repeat(20_000), "at": 1, "n": "N"});
        let packet = sign_packet(&keys, &room, "msg", fields.as_object().unwrap().clone());
        assert!(packet.len() < MESSAGE_MOST, "it was said all the same");
        let mut m = Message::from_json(&fields, "w").unwrap();
        m.signed = true;
        m.packet = Some(packet);
        assert!(m.stored().is_empty());
        m.packet = Some("P".into());
        assert_eq!(m.stored().len(), 1);
    }

    #[test]
    fn a_message_nests_no_deeper_than_a_history_can_carry() {
        let deep = |n: usize| (0..n).fold(json!(1), |v, _| json!([v]));
        let said = |n| json!({"id": "a1", "x": "x", "at": 1, "new": deep(n)});
        assert!(Message::from_json(&said(47), "w").is_some());
        assert!(Message::from_json(&said(48), "w").is_none());
    }
}
