//! A space's chat (`lib/voice/hangout.dart`, `HangoutRoom`): its room on the hub, sealed with the space's key, where
//! messages, edits, deletions, the roster and moderation are said. Each packet is JSON with its kind in `t`.
//!
//! History: the hub keeps the newest kept packets of a room (a message, an edit, a deletion, the roster) for whoever
//! joins later; coming in, a device also asks (`sync?`) for what it missed, and the one there with the lowest name
//! answers (`hist`), so one copy comes back, not one from each.

use std::collections::{BTreeMap, HashMap};
use std::sync::{Arc, Mutex};
use std::time::{SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};
use tokio::sync::broadcast;

use crate::crypto;
use crate::embed::{self, Embed};
use crate::hub::{Hub, HubEvent};
use crate::roster::{Perm, Roster};
use crate::space::Space;
use crate::Error;

/// The most messages kept here and handed to someone catching up.
pub const KEEP: usize = 5000;
const ANSWER_MOST: usize = 1000;
/// The most bytes in a message as said, to go in one of the hub's packets (64 KB, sealed) and one lot of a history.
pub const MESSAGE_MOST: usize = 48_000;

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
        let id = j["id"].as_str()?;
        let x = j["x"].as_str()?;
        let at = j["at"].as_u64()?;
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
        let text: String = text.chars().take(4000).collect();
        let thread = j["th"]
            .as_str()
            .filter(|t| !t.is_empty() && t.len() <= 64 && *t != id)
            .map(String::from);
        Some(Message {
            id: id.into(),
            from: from.into(),
            name: j["n"].as_str().unwrap_or("").trim().into(),
            text,
            at,
            edited: j["ed"].as_u64(),
            reply_to: j["rp"]["id"].as_str().map(String::from),
            thread,
            embeds,
            raw: j.clone(),
        })
    }

    fn stored(&self) -> Value {
        let mut j = if self.raw.is_object() {
            self.raw.clone()
        } else {
            self.to_json()
        };
        j["f"] = self.from.clone().into();
        j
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
        let first = Roster::first(&space.owner, space.kind);
        let roster = match held {
            Some(r) if r.version > first.version && r.trusted_for(&space.owner) => r,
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
        let (room, key) = {
            let s = self.state.lock().unwrap();
            (s.room.clone(), s.space.key())
        };
        let sealed = crypto::seal(&key, what.to_string().as_bytes());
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
        let (since, version) = {
            let s = self.state.lock().unwrap();
            (
                s.messages.values().last().map(|m| m.at).unwrap_or(0),
                s.roster.version,
            )
        };
        let _ = self.say(
            json!({"t": "sync?", "since": since, "v": version, "av": 0, "pv": 0}),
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
        self.state.lock().unwrap().name = name.trim().to_string();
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
            name,
            text: text.chars().take(4000).collect(),
            at: now_ms(),
            edited: None,
            reply_to: reply_to.map(String::from),
            thread: thread.map(String::from),
            embeds,
            raw: Value::Null,
        };
        m.raw = m.to_json();
        if serde_json::to_string(&m.raw).map(|s| s.len()).unwrap_or(0) > MESSAGE_MOST {
            return Err(Error::Other(format!(
                "too big: a message is {MESSAGE_MOST} bytes at most"
            )));
        }
        let mut said = json!({"t": "msg"});
        for (k, v) in m.to_json().as_object().unwrap() {
            said[k] = v.clone();
        }
        self.say(said, true, None)?;
        self.state.lock().unwrap().add(m.clone());
        Ok(m)
    }

    /// Edits one of this install's own messages.
    pub fn edit(&self, id: &str, text: &str) -> Result<(), Error> {
        let at = now_ms();
        {
            let mut s = self.state.lock().unwrap();
            let me = s.me.clone();
            let key = s
                .by_id
                .get(id)
                .cloned()
                .ok_or(Error::Other("no such message".into()))?;
            let m = s.messages.get_mut(&key).unwrap();
            if m.from != me {
                return Err(Error::NotAllowed("only its writer edits a message"));
            }
            m.text = text.trim().into();
            m.edited = Some(at);
        }
        self.say(
            json!({"t": "edit", "id": id, "x": text.trim(), "ed": at}),
            true,
            None,
        )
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
        self.say(json!({"t": "del", "id": id}), true, None)?;
        self.drop_message(id);
        Ok(())
    }

    /// Says this install is typing, or stopped.
    pub fn typing(&self, on: bool) -> Result<(), Error> {
        self.say(json!({"t": "typing", "on": on}), false, None)
    }

    /// Signs and says a new roster, made by `change` from the one held. Only the owner and admins can.
    pub fn update_roster(&self, change: impl FnOnce(&mut Roster)) -> Result<Roster, Error> {
        let keys = self.hub.keys().clone();
        let (next, owner) = {
            let s = self.state.lock().unwrap();
            if !s.roster.can_manage(&s.me) {
                return Err(Error::NotAllowed(
                    "only the owner and admins change the roles",
                ));
            }
            let mut n = s.roster.next();
            change(&mut n);
            (n.signed_by(&keys), s.space.owner.clone())
        };
        if !next.trusted_for(&owner) {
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
        self.say(json!({"t": "kick", "to": id}), false, None)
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
        self.say(json!({"t": "kick", "to": id}), false, None)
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
        let key = self.state.lock().unwrap().space.key();
        let Some(clear) = crypto::open(&key, payload) else {
            return;
        };
        let Ok(m) = serde_json::from_slice::<Value>(&clear) else {
            return;
        };
        let me = self.state.lock().unwrap().me.clone();
        if let Some(to) = m["to"].as_str() {
            if to != me {
                return;
            }
        }
        let roster = self.roster();
        if roster.banned.contains(from) {
            return;
        }
        match m["t"].as_str().unwrap_or("") {
            "typing" if from != me => {
                let _ = self.events.send(ChatEvent::Typing {
                    id: from.into(),
                    on: m["on"] == true,
                });
            }
            "hi" if from != me => {
                let p = Person {
                    id: from.into(),
                    name: m["n"].as_str().unwrap_or("").trim().into(),
                    username: m["u"].as_str().map(String::from),
                };
                self.state
                    .lock()
                    .unwrap()
                    .present
                    .insert(from.into(), p.clone());
                let _ = self.events.send(ChatEvent::Hello(p));
                if m["q"] == true {
                    self.greet(Some(from), false);
                }
            }
            "msg" => {
                if let Some(msg) = Message::from_json(&m, from) {
                    let may = roster.can(from, Perm::to_write(msg.thread.is_some()));
                    if may && self.state.lock().unwrap().add(msg.clone()) {
                        let _ = self.events.send(ChatEvent::Message(msg));
                    }
                }
            }
            "hist" => {
                for j in m["m"].as_array().into_iter().flatten() {
                    let Some(f) = j["f"].as_str() else { continue };
                    // The writer a history names is held to the roster as a live message's is: the one answering
                    // could otherwise slip in words from someone banned, or a post where only leaders post.
                    if let Some(msg) = Message::from_json(j, f) {
                        let may = roster.can(f, Perm::to_write(msg.thread.is_some()));
                        if may && self.state.lock().unwrap().add(msg.clone()) {
                            let _ = self.events.send(ChatEvent::Message(msg));
                        }
                    }
                }
            }
            "edit" => {
                let (Some(id), Some(text), Some(at)) =
                    (m["id"].as_str(), m["x"].as_str(), m["ed"].as_u64())
                else {
                    return;
                };
                let mut s = self.state.lock().unwrap();
                if let Some(k) = s.by_id.get(id).cloned() {
                    let msg = s.messages.get_mut(&k).unwrap();
                    if msg.from == from {
                        msg.text = text.trim().into();
                        msg.edited = Some(at);
                        drop(s);
                        let _ = self.events.send(ChatEvent::Edited {
                            id: id.into(),
                            text: text.trim().into(),
                        });
                    }
                }
            }
            "del" => {
                let Some(id) = m["id"].as_str() else { return };
                let ok = {
                    let s = self.state.lock().unwrap();
                    s.get(id).map(|msg| {
                        msg.from == from
                            || roster.is_owner(from)
                            || (roster.can(from, Perm::ManageMessages)
                                && roster.outranks(from, &msg.from))
                    })
                };
                if ok == Some(true) {
                    self.drop_message(id);
                }
            }
            "roster" => {
                let owner = self.state.lock().unwrap().space.owner.clone();
                if let Some(r) = Roster::from_json(&m["r"]) {
                    if r.version > roster.version && r.trusted_for(&owner) {
                        self.take_roster(r);
                    }
                }
            }
            "kick" if m["to"] == me.as_str() => {
                if roster.can(from, Perm::RemoveMembers) && roster.outranks(from, &me) {
                    let _ = self.events.send(ChatEvent::Removed {
                        banned: roster.banned.contains(&me),
                    });
                    self.close();
                }
            }
            "sync?" if from != me => {
                if self.answers(from) {
                    let since = m["since"].as_u64().unwrap_or(0);
                    let have: Option<std::collections::HashSet<String>> =
                        m["have"].as_array().map(|a| {
                            a.iter()
                                .filter_map(|x| x.as_str().map(String::from))
                                .collect()
                        });
                    let from_at = m["from"].as_u64().unwrap_or(0);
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
                        all[start..].iter().map(|x| x.stored()).collect()
                    };
                    // In lots that fit one packet of the relay's 64 KB.
                    let mut lot: Vec<Value> = vec![];
                    let mut size = 0;
                    for x in missed {
                        let n = x.to_string().len();
                        if size + n > 48_000 && !lot.is_empty() {
                            let _ = self.say(
                                json!({"t": "hist", "to": from, "m": lot}),
                                false,
                                Some(from),
                            );
                            lot = vec![];
                            size = 0;
                        }
                        size += n;
                        lot.push(x);
                    }
                    if !lot.is_empty() {
                        let _ = self.say(
                            json!({"t": "hist", "to": from, "m": lot}),
                            false,
                            Some(from),
                        );
                    }
                }
                if roster.sig.is_some() && m["v"].as_i64().is_none_or(|v| roster.version > v) {
                    let _ = self.say(
                        json!({"t": "roster", "to": from, "r": roster.to_json()}),
                        false,
                        Some(from),
                    );
                }
            }
            _ => {}
        }
    }
}
