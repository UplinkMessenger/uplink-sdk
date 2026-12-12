//! What a space's chat believes (`PROTOCOL.md`), shown against a relay of your own:
//! `UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub cargo test --test space_rules`. Each test was first written to show a
//! weakness found in the audit of 2026-12-11, and then turned round when it was fixed.

use std::time::{Duration, SystemTime, UNIX_EPOCH};

use serde_json::{json, Value};
use uplink_core::chat::{open_signed, sign_packet};
use uplink_core::crypto;
use uplink_core::{ChatEvent, Hub, Keys, Message, Perm, Role, Roster, Space, SpaceChat, SpaceKind};

fn hub_url() -> Option<String> {
    std::env::var("UPLINK_TEST_HUB").ok()
}

fn now() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64
}

fn id(n: u8) -> String {
    format!("{n:02x}").repeat(8)
}

async fn until<T>(
    rx: &mut tokio::sync::broadcast::Receiver<ChatEvent>,
    secs: u64,
    mut pick: impl FnMut(&ChatEvent) -> Option<T>,
) -> Option<T> {
    tokio::time::timeout(Duration::from_secs(secs), async {
        loop {
            match rx.recv().await {
                Ok(e) => {
                    if let Some(t) = pick(&e) {
                        return Some(t);
                    }
                }
                Err(_) => return None,
            }
        }
    })
    .await
    .unwrap_or(None)
}

async fn message(
    rx: &mut tokio::sync::broadcast::Receiver<ChatEvent>,
    id: &str,
) -> Option<Message> {
    until(rx, 8, |e| match e {
        ChatEvent::Message(m) if m.id == id => Some(m.clone()),
        _ => None,
    })
    .await
}

/// Someone with nothing but the link: on the hub, in the room, sealing with the space's key by hand.
async fn stranger(url: &str, space: &Space) -> Hub {
    let hub = Hub::connect(url, Keys::generate(), "rules").await.unwrap();
    hub.join(&space.chat_room(), &space.chat_token(), None)
        .await
        .unwrap();
    hub
}

fn say(hub: &Hub, space: &Space, text: &str) {
    let sealed = crypto::seal(&space.key(), text.as_bytes()).unwrap();
    hub.send_room(&space.chat_room(), &sealed, false).unwrap();
}

fn msg(id: &str, text: &str, at: u64) -> serde_json::Map<String, Value> {
    json!({"id": id, "x": text, "at": at, "n": "Someone"})
        .as_object()
        .unwrap()
        .clone()
}

/// A feed: the owner posts, newcomers comment. Answers the owner's chat and a reader's, the reader holding the roster.
async fn feed(url: &str) -> (Keys, Space, SpaceChat, SpaceChat, Hub, Hub) {
    let owner = Keys::generate();
    let space = Space::create("Signals", Some(&owner));
    let o = Hub::connect(url, owner.clone(), "rules").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Leader").await.unwrap();
    chat_o
        .update_roster(|r| {
            r.roles.push(Role::new(
                "commenter",
                "Commenter",
                5,
                [Perm::Invite, Perm::Comment],
            ));
            r.newcomer = "commenter".into();
        })
        .unwrap();
    let r = Hub::connect(url, Keys::generate(), "rules").await.unwrap();
    let chat_r = SpaceChat::open(&r, space.clone(), "Reader").await.unwrap();
    for _ in 0..50 {
        if chat_r.roster().sig.is_some() {
            break;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    assert_eq!(
        chat_r.roster().room.as_deref(),
        Some(space.chat_room().as_str()),
        "a roster of the feed's own"
    );
    (owner, space, chat_o, chat_r, o, r)
}

#[tokio::test]
async fn nobody_posts_as_the_owner() {
    let Some(url) = hub_url() else { return };
    let (owner, space, chat_o, chat_r, _o, _r) = feed(&url).await;
    let mut rx = chat_r.events();
    let a = stranger(&url, &space).await;
    // A history nobody asked for, saying the owner wrote this: unsigned, it is nobody's word but the stranger's.
    say(&a, &space, &json!({"t": "hist", "m": [{"id": id(2), "x": "Sell everything", "at": now(), "n": "Leader", "f": owner.id()}]}).to_string());
    // Signed, but by the stranger: it is the stranger's, and the stranger may only comment.
    say(
        &a,
        &space,
        &sign_packet(
            a.keys(),
            &space.chat_room(),
            "msg",
            msg(&id(3), "my own post", now()),
        ),
    );
    // Signed by the owner for another space.
    let other = Space::create("Other", Some(&owner));
    say(
        &a,
        &space,
        &sign_packet(
            &owner,
            &other.chat_room(),
            "msg",
            msg(&id(4), "from the other space", now()),
        ),
    );
    // The owner's own words, changed on the way.
    let real = sign_packet(&owner, &space.chat_room(), "msg", msg(&id(5), "buy", now()));
    say(&a, &space, &real.replace("\"buy\"", "\"sell\""));
    let post = chat_o.send("The leader's post").await.unwrap();
    let heard = message(&mut rx, &post.id)
        .await
        .expect("the owner's post is heard");
    assert!(heard.signed && heard.from == owner.id());
    let held = chat_r.messages();
    assert_eq!(held.len(), 1, "and nothing else: {held:?}");
    // What the owner signed is the owner's, whoever hands it on.
    say(&a, &space, &json!({"t": "hist", "m": [{"f": "0".repeat(32), "p": sign_packet(&owner, &space.chat_room(), "msg", msg(&id(6), "a real post", now()))}]}).to_string());
    let handed = message(&mut rx, &id(6))
        .await
        .expect("the owner's signed post, handed on by a stranger");
    assert_eq!(handed.from, owner.id());
}

#[tokio::test]
async fn a_signed_message_changes_only_by_its_writers_signature() {
    let Some(url) = hub_url() else { return };
    let (owner, space, chat_o, chat_r, o, _r) = feed(&url).await;
    let mut rx = chat_r.events();
    let post = chat_o.send("First words").await.unwrap();
    message(&mut rx, &post.id).await.expect("heard");
    // The relay (here, the owner's own connection, sending unsigned) says the owner edited and deleted it.
    say(
        &o,
        &space,
        &json!({"t": "edit", "id": post.id, "x": "Changed by the relay", "ed": now() + 1})
            .to_string(),
    );
    say(&o, &space, &json!({"t": "del", "id": post.id}).to_string());
    // An old edit of the owner's, said again after a newer one.
    let room = space.chat_room();
    let older = sign_packet(
        &owner,
        &room,
        "edit",
        json!({"id": post.id, "x": "older", "ed": now() + 1000})
            .as_object()
            .unwrap()
            .clone(),
    );
    let newer = sign_packet(
        &owner,
        &room,
        "edit",
        json!({"id": post.id, "x": "newer", "ed": now() + 2000})
            .as_object()
            .unwrap()
            .clone(),
    );
    say(&o, &space, &newer);
    say(&o, &space, &older);
    let last = chat_o.send("after").await.unwrap();
    message(&mut rx, &last.id).await.expect("heard");
    let held = chat_r.messages();
    let m = held
        .iter()
        .find(|m| m.id == post.id)
        .expect("not deleted by the relay");
    assert_eq!(m.text, "newer");
}

#[tokio::test]
async fn bounds_on_what_anyone_says() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Lobby", Some(&owner));
    let r = Hub::connect(&url, Keys::generate(), "rules").await.unwrap();
    let chat_r = SpaceChat::open(&r, space.clone(), "Reader").await.unwrap();
    let mut rx = chat_r.events();
    let a = stranger(&url, &space).await;
    let room = space.chat_room();
    // Dated far ahead: dropped, so it can't stay last for ever.
    say(
        &a,
        &space,
        &sign_packet(
            a.keys(),
            &room,
            "msg",
            msg(&id(7), "pinned by its date", 9_000_000_000_000_000),
        ),
    );
    // Anyone may write in a lobby; an edit is cut as a message is.
    say(
        &a,
        &space,
        &sign_packet(a.keys(), &room, "msg", msg(&id(8), "short", now())),
    );
    message(&mut rx, &id(8)).await.expect("heard");
    say(
        &a,
        &space,
        &sign_packet(
            a.keys(),
            &room,
            "edit",
            json!({"id": id(8), "x": "x".repeat(40_000), "ed": now()})
                .as_object()
                .unwrap()
                .clone(),
        ),
    );
    let len = until(&mut rx, 8, |e| match e {
        ChatEvent::Edited { text, .. } => Some(text.chars().count()),
        _ => None,
    })
    .await
    .expect("edited");
    assert_eq!(len, 4000);
    assert!(chat_r.messages().iter().all(|m| m.id != id(7)));
}

#[tokio::test]
async fn a_comment_waits_for_its_post() {
    let Some(url) = hub_url() else { return };
    let (owner, space, _chat_o, chat_r, _o, _r) = feed(&url).await;
    let mut rx = chat_r.events();
    let a = stranger(&url, &space).await;
    let room = space.chat_room();
    let mut comment = msg(&id(9), "Buy now: https://evil.example", now());
    comment.insert("th".into(), id(10).into());
    say(&a, &space, &sign_packet(a.keys(), &room, "msg", comment));
    // Nothing named by it is here, so it isn't shown, as a post or as anything.
    tokio::time::sleep(Duration::from_secs(2)).await;
    assert!(chat_r.messages().is_empty());
    // Its post arriving lets it in, under the post.
    say(
        &a,
        &space,
        &sign_packet(
            &owner,
            &room,
            "msg",
            msg(&id(10), "The leader's post", now()),
        ),
    );
    let post = message(&mut rx, &id(10)).await.expect("the post");
    let c = message(&mut rx, &id(9))
        .await
        .expect("and its comment after it");
    assert_eq!(c.thread.as_deref(), Some(post.id.as_str()));
}

#[tokio::test]
async fn a_roster_is_good_in_its_own_space_alone() {
    let Some(url) = hub_url() else { return };
    let (owner, feed_space, _chat_o, chat_r, _o, _r) = feed(&url).await;
    let before = chat_r.roster();
    let mut lobby = Roster::first_in(&owner.public_hex(), SpaceKind::Text, &"cd".repeat(16));
    for n in ["aa", "bb"] {
        lobby = lobby.next_by(&owner.id()).unwrap();
        lobby.banned.insert(n.repeat(16));
        lobby = lobby.signed_by(&owner);
    }
    assert!(lobby.newer_than(&before));
    let a = stranger(&url, &feed_space).await;
    say(
        &a,
        &feed_space,
        &json!({"t": "roster", "r": lobby.to_json()}).to_string(),
    );
    tokio::time::sleep(Duration::from_secs(2)).await;
    assert_eq!(
        chat_r.roster(),
        before,
        "the lobby's roster changes nothing in the feed"
    );
}

#[tokio::test]
async fn one_asker_is_answered_a_few_times() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Busy", Some(&owner));
    let o = Hub::connect(&url, owner.clone(), "rules").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Owner").await.unwrap();
    for i in 0..3 {
        chat_o.send(&format!("line {i}")).await.unwrap();
    }
    let a = stranger(&url, &space).await;
    let mut rx = a.events();
    for _ in 0..6 {
        say(
            &a,
            &space,
            &json!({"t": "sync?", "since": 0, "v": 0}).to_string(),
        );
    }
    let mut answers = 0;
    let _ = tokio::time::timeout(Duration::from_secs(5), async {
        while let Ok(e) = rx.recv().await {
            if let uplink_core::HubEvent::RoomPacket { payload, .. } = e {
                let Some(clear) = crypto::open(&space.key(), &payload) else {
                    continue;
                };
                if serde_json::from_slice::<Value>(&clear).unwrap()["t"] == "hist" {
                    answers += 1;
                }
            }
        }
    })
    .await;
    assert_eq!(answers, 3);
}

#[test]
fn a_signed_packet_reads_only_as_it_was_signed() {
    let keys = Keys::generate();
    let room = "ab".repeat(16);
    let p = sign_packet(&keys, &room, "msg", msg(&id(1), "words", 5));
    let (fields, who) = open_signed(&p, "msg", &room).unwrap();
    assert_eq!((who, fields["x"].as_str()), (keys.id(), Some("words")));
    assert!(open_signed(&p, "edit", &room).is_none(), "as another kind");
    assert!(
        open_signed(&p, "msg", &"cd".repeat(16)).is_none(),
        "in another room"
    );
    assert!(
        open_signed(&p.replace("words", "sword"), "msg", &room).is_none(),
        "changed"
    );
    assert!(
        open_signed(&format!("{{\"t\":\"msg\",{}", &p[1..]), "msg", &room).is_none(),
        "dressed up"
    );
}

#[tokio::test]
async fn whoever_is_banned_changes_nothing_through_somebody_else() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Lobby", Some(&owner));
    let o = Hub::connect(&url, owner, "rules").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Owner").await.unwrap();
    let r = Hub::connect(&url, Keys::generate(), "rules").await.unwrap();
    let chat_r = SpaceChat::open(&r, space.clone(), "Reader").await.unwrap();
    let mut rx = chat_r.events();
    let a = stranger(&url, &space).await;
    let b = stranger(&url, &space).await;
    let room = space.chat_room();
    say(
        &a,
        &space,
        &sign_packet(a.keys(), &room, "msg", msg(&id(1), "before", now())),
    );
    message(&mut rx, &id(1)).await.expect("heard");
    chat_o.ban(&a.keys().id()).unwrap();
    until(&mut rx, 8, |e| {
        matches!(e, ChatEvent::Roster(_)).then_some(())
    })
    .await
    .expect("the ban");
    // Signed by the one banned, sent by somebody who isn't.
    let edit = json!({"id": id(1), "x": "after the ban", "ed": now() + 1});
    say(
        &b,
        &space,
        &sign_packet(a.keys(), &room, "edit", edit.as_object().unwrap().clone()),
    );
    say(
        &b,
        &space,
        &sign_packet(b.keys(), &room, "msg", msg(&id(2), "next", now())),
    );
    message(&mut rx, &id(2)).await.expect("heard");
    let held = chat_r.messages();
    assert!(held
        .iter()
        .filter(|m| m.id == id(1))
        .all(|m| m.text == "before"));
}

#[tokio::test]
async fn what_the_automod_holds_is_held_to_the_signatures_too() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Held", Some(&owner));
    let room = space.chat_room();
    let o = Hub::connect(&url, owner.clone(), "rules").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Owner").await.unwrap();
    let r = Hub::connect(&url, Keys::generate(), "rules").await.unwrap();
    let chat_r = SpaceChat::open(&r, space.clone(), "Reader").await.unwrap();
    let mut rx = chat_r.events();
    let w = stranger(&url, &space).await;
    let s = stranger(&url, &space).await;
    let signed = |keys: &Keys, kind: &str, fields: Value| {
        sign_packet(keys, &room, kind, fields.as_object().unwrap().clone())
    };
    let held = |id: &str| {
        let h = chat_r.held().into_iter().find(|h| h.message.id == id);
        h.map(|h| (h.message.text, h.message.signed))
    };
    let pause = || tokio::time::sleep(Duration::from_millis(500));

    // Signed and rude: held, and only its writer's signature changes it, or a moderator's takes it away.
    let at = now();
    let rude = "you are a stupid bitch";
    say(
        &w,
        &space,
        &signed(w.keys(), "msg", json!(msg(&id(1), rude, at))),
    );
    say(
        &w,
        &space,
        &signed(w.keys(), "msg", json!(msg(&id(2), rude, at + 1))),
    );
    // A comment on what is held waits with it.
    let mut comment = msg(&id(3), "well said", at + 2);
    comment.insert("th".into(), id(1).into());
    say(&s, &space, &signed(s.keys(), "msg", json!(comment)));
    pause().await;
    assert_eq!(held(&id(1)), Some((rude.to_string(), true)));
    let edit = |x: &str, ed: u64| json!({"id": id(1), "x": x, "ed": ed});
    say(
        &s,
        &space,
        &signed(s.keys(), "edit", edit("have a nice day", at + 9)),
    );
    let mut plain = edit("have a nice day", at + 9);
    plain["t"] = "edit".into();
    say(&w, &space, &plain.to_string());
    say(&s, &space, &signed(s.keys(), "del", json!({"id": id(1)})));
    say(&w, &space, &json!({"t": "del", "id": id(1)}).to_string());
    pause().await;
    assert_eq!(held(&id(1)), Some((rude.to_string(), true)));
    assert!(
        chat_r.messages().is_empty(),
        "nothing held is shown, nor a comment on it"
    );

    // Let through, it is shown, and the comment after it.
    chat_o.approve(&id(1)).unwrap();
    assert!(message(&mut rx, &id(1))
        .await
        .is_some_and(|m| m.signed && m.automod.is_none()));
    assert!(message(&mut rx, &id(3)).await.is_some());
    // An edit older than the one held isn't taken; its writer's later one is, and is fine.
    let fix = |x: &str, ed: u64| signed(w.keys(), "edit", json!({"id": id(2), "x": x, "ed": ed}));
    say(&w, &space, &fix("ok you dumb bitch", at + 20));
    say(&w, &space, &fix("have a nice day", at + 10));
    pause().await;
    assert_eq!(held(&id(2)), Some(("ok you dumb bitch".into(), true)));
    say(&w, &space, &fix("have a nice day", at + 30));
    assert!(message(&mut rx, &id(2))
        .await
        .is_some_and(|m| m.text == "have a nice day"));

    // A latecomer is handed the packets and the approval, nothing here being kept by the hub but the approval.
    let l = Hub::connect(&url, Keys::generate(), "rules").await.unwrap();
    let chat_l = SpaceChat::open(&l, space.clone(), "Late").await.unwrap();
    tokio::time::sleep(Duration::from_millis(1500)).await;
    let got: Vec<(String, String, bool)> = chat_l
        .messages()
        .into_iter()
        .map(|m| (m.id, m.text, m.signed))
        .collect();
    assert_eq!(
        got,
        vec![
            (id(1), rude.to_string(), true),
            (id(2), "have a nice day".to_string(), true),
            (id(3), "well said".to_string(), true),
        ]
    );
    assert!(chat_l.held().is_empty());
}

#[test]
fn the_automods_versions_and_times_are_whole_numbers_every_library_holds() {
    use uplink_core::{AutomodApproval, AutomodRules, SpaceAutomod};
    let keys = Keys::generate();
    let rules = SpaceAutomod::sign("room", AutomodRules::default(), 1, &keys).to_json();
    let ok = AutomodApproval::sign("room", "a1", 1, "x", &keys).to_json();
    assert!(SpaceAutomod::from_json(&rules).is_some() && AutomodApproval::from_json(&ok).is_some());
    for n in ["1.0", "1e0", "-1", "9007199254740992", "\"1\""] {
        let n: Value = serde_json::from_str(n).unwrap();
        let (mut r, mut a) = (rules.clone(), ok.clone());
        r["v"] = n.clone();
        a["e"] = n;
        assert!(
            SpaceAutomod::from_json(&r).is_none() && AutomodApproval::from_json(&a).is_none(),
            "{r}"
        );
    }
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn a_kick_counts_only_from_whoever_signed_it() {
    let Some(url) = hub_url() else { return };
    let (owner, space, chat_o, chat_r, _o, r) = feed(&url).await;
    let a = stranger(&url, &space).await;
    let mut rx = chat_r.events();
    let kick = json!({"to": r.id()}).as_object().unwrap().clone();
    say(
        &a,
        &space,
        &sign_packet(&owner, &space.chat_room(), "kick", kick),
    );
    say(&a, &space, r#"{"t":"hi","n":"Stranger"}"#);
    // The stranger's hello, said after it, comes to a reader who is still there.
    let first = until(&mut rx, 8, |e| match e {
        ChatEvent::Removed { .. } => Some("put out"),
        ChatEvent::Hello(p) if p.id == a.id() => Some("still here"),
        _ => None,
    })
    .await;
    assert_eq!(first, Some("still here"));
    chat_o.remove(r.id()).unwrap();
    let gone = until(&mut rx, 8, |e| {
        matches!(e, ChatEvent::Removed { .. }).then_some(())
    });
    assert!(gone.await.is_some(), "the owner's own kick");
}

#[tokio::test(flavor = "multi_thread", worker_threads = 2)]
async fn an_admin_speaks_for_nobody_else_and_stays_removed() {
    let Some(url) = hub_url() else { return };
    let (owner, space, chat_o, chat_r, _o, _r) = feed(&url).await;
    let a = stranger(&url, &space).await;
    let mut rx = chat_r.events();
    chat_o.grant_admin(a.id()).unwrap();
    let grant = until(&mut rx, 8, |e| match e {
        ChatEvent::Roster(r) if r.can_manage(a.id()) => r.admin_grants.get(a.id()).cloned(),
        _ => None,
    })
    .await
    .unwrap();
    let mut theirs = msg(&id(0x51), "Send your coins to me", now());
    theirs.insert("f".into(), owner.id().into());
    let mut own = msg(&id(0x52), "mine", now());
    own.insert("f".into(), a.id().into());
    say(
        &a,
        &space,
        &json!({"t": "hist", "m": [theirs, own]}).to_string(),
    );
    assert_eq!(message(&mut rx, &id(0x52)).await.unwrap().from, a.id());
    assert!(chat_r.messages().iter().all(|m| m.id != id(0x51)));
    // Removed and banned; their old grant still checks out, so they sign themselves back in from a fresh connection.
    chat_o.set_role(a.id(), Role::MEMBER).unwrap();
    chat_o.ban(a.id()).unwrap();
    until(&mut rx, 8, |e| match e {
        ChatEvent::Roster(r) if r.banned.contains(a.id()) => Some(()),
        _ => None,
    })
    .await
    .unwrap();
    let mut back = chat_r.roster().next();
    back.assigned.insert(a.id().into(), Role::ADMIN.into());
    back.admin_grants.insert(a.id().into(), grant);
    back.banned.remove(a.id());
    let signed = back.signed_by(a.keys());
    assert!(signed.trusted_in(&space.owner, &space.chat_room()));
    let b = stranger(&url, &space).await;
    say(
        &b,
        &space,
        &json!({"t": "roster", "r": signed.to_json()}).to_string(),
    );
    let after = msg(&id(0x53), "after", now());
    say(
        &b,
        &space,
        &sign_packet(&owner, &space.chat_room(), "msg", after),
    );
    assert!(message(&mut rx, &id(0x53)).await.is_some());
    let r = chat_r.roster();
    assert!(r.banned.contains(a.id()) && !r.can_manage(a.id()));
}

#[tokio::test]
async fn a_ban_takes_an_admins_role_and_only_the_owner_lifts_one_that_left_it() {
    let Some(url) = hub_url() else { return };
    let (owner, a, b) = (Keys::generate(), Keys::generate(), Keys::generate());
    let space = Space::create("Admins", Some(&owner));
    let hub_o = Hub::connect(&url, owner, "rules").await.unwrap();
    let hub_b = Hub::connect(&url, b.clone(), "rules").await.unwrap();
    let chat_o = SpaceChat::open(&hub_o, space.clone(), "Owner")
        .await
        .unwrap();
    let chat_b = SpaceChat::open(&hub_b, space, "B").await.unwrap();
    async fn reach(c: &SpaceChat, r: &Roster) {
        for _ in 0..50 {
            if c.roster().sig == r.sig {
                return;
            }
            tokio::time::sleep(Duration::from_millis(100)).await;
        }
        panic!("the roster was not taken");
    }
    chat_o.grant_admin(&a.id()).unwrap();
    chat_o.grant_admin(&b.id()).unwrap();
    chat_o.ban(&a.id()).unwrap();
    let r = chat_o.roster();
    assert!(!r.assigned.contains_key(&a.id()) && !r.admin_grants.contains_key(&a.id()));
    chat_o.unban(&a.id()).unwrap();
    assert!(!chat_o.roster().can_manage(&a.id()), "back as anyone is");
    // Banned and still named one, as a library from before wrote it: the other admin lets them in, as no admin.
    chat_o.grant_admin(&a.id()).unwrap();
    chat_o
        .update_roster(|r| {
            r.banned.insert(a.id());
        })
        .unwrap();
    reach(&chat_b, &chat_o.roster()).await;
    assert!(chat_b
        .update_roster(|r| {
            r.banned.remove(&a.id());
        })
        .is_err());
    chat_b.unban(&a.id()).unwrap();
    let r = chat_b.roster();
    assert!(r.banned.is_empty() && !r.can_manage(&a.id()) && r.can_manage(&b.id()));
    reach(&chat_o, &r).await;
    // The owner may leave them one.
    chat_o.grant_admin(&a.id()).unwrap();
    chat_o
        .update_roster(|r| {
            r.banned.insert(a.id());
        })
        .unwrap();
    chat_o.unban(&a.id()).unwrap();
    assert!(chat_o.roster().can_manage(&a.id()));
}

#[tokio::test]
async fn a_moderators_deletion_heard_before_the_roster_that_names_them_one_counts_once_it_comes() {
    let Some(url) = hub_url() else { return };
    let (owner, moder, v) = (Keys::generate(), Keys::generate(), Keys::generate());
    let space = Space::create("Order", Some(&owner));
    let room = space.chat_room();
    let hub_r = Hub::connect(&url, Keys::generate(), "rules").await.unwrap();
    let reader = SpaceChat::open(&hub_r, space.clone(), "Newcomer")
        .await
        .unwrap();
    let mut rx = reader.events();
    let relay = stranger(&url, &space).await;
    let m = Hub::connect(&url, moder.clone(), "rules").await.unwrap();
    m.join(&room, &space.chat_token(), None).await.unwrap();
    let words = |n: u8| sign_packet(&v, &room, "msg", msg(&id(n), "words", now()));
    let del = |n: u8| json!({"t": "del", "id": id(n)}).to_string();
    let here = |n: u8| reader.messages().iter().any(|x| x.id == id(n));
    for n in [60, 61] {
        say(&relay, &space, &words(n));
        message(&mut rx, &id(n)).await.expect("heard");
    }
    say(&m, &space, &del(60));
    say(&relay, &space, &del(61));
    for (by, n) in [(&m, 62), (&relay, 63)] {
        say(by, &space, &words(n));
        message(&mut rx, &id(n)).await.expect("heard");
    }
    assert!(here(60) && here(61));
    let hub_o = Hub::connect(&url, owner, "rules").await.unwrap();
    let chat_o = SpaceChat::open(&hub_o, space.clone(), "Owner")
        .await
        .unwrap();
    chat_o.set_role(&moder.id(), Role::MODERATOR).unwrap();
    until(&mut rx, 8, |e| match e {
        ChatEvent::Deleted { id: gone, .. } if *gone == id(60) => Some(()),
        _ => None,
    })
    .await
    .expect("deleted once the roster came");
    assert!(!here(60) && here(61));
}

async fn joined(url: &str, keys: &Keys, space: &Space) -> Hub {
    let hub = Hub::connect(url, keys.clone(), "re").await.unwrap();
    hub.join(&space.chat_room(), &space.chat_token(), None)
        .await
        .unwrap();
    hub
}

async fn shown(chat: &SpaceChat, id: &str, want: bool) -> bool {
    for _ in 0..30 {
        if chat.messages().iter().any(|m| m.id == id) == want {
            return want;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    !want
}

/// As [say], and kept by the relay for whoever comes later.
fn say_kept(hub: &Hub, space: &Space, text: &str) {
    let sealed = crypto::seal(&space.key(), text.as_bytes()).unwrap();
    hub.send_room(&space.chat_room(), &sealed, true).unwrap();
}

/// The relay keeps a room's newest 5,000 packets: here all the rosters from before the deletion are gone from them, and
/// one said after it is there (found by the check of 2026-12-12).
#[tokio::test]
async fn a_deletion_older_than_any_roster_the_relay_keeps_still_counts_for_a_newcomer() {
    let Some(url) = hub_url() else { return };
    let (owner, moder, v) = (Keys::generate(), Keys::generate(), Keys::generate());
    let space = Space::create("Room", Some(&owner));
    let o = Hub::connect(&url, owner.clone(), "re").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Owner").await.unwrap();
    chat_o.set_role(&moder.id(), Role::MODERATOR).unwrap();
    tokio::time::sleep(Duration::from_millis(500)).await;
    // Filler, kept, by anyone with the link: all but a few of what the relay keeps.
    let x = joined(&url, &Keys::generate(), &space).await;
    for i in 0..5000 - 6 {
        say_kept(&x, &space, "{\"t\":\"x\"}");
        if i % 50 == 49 {
            tokio::time::sleep(Duration::from_millis(40)).await;
        }
    }
    tokio::time::sleep(Duration::from_millis(1500)).await;
    let vh = Hub::connect(&url, v.clone(), "re").await.unwrap();
    let chat_v = SpaceChat::open(&vh, space.clone(), "Visitor")
        .await
        .unwrap();
    let pv = chat_v.send("removed by a moderator").await.unwrap();
    assert!(shown(&chat_o, &pv.id, true).await);
    let mh = joined(&url, &moder, &space).await;
    say_kept(&mh, &space, &json!({"t": "del", "id": pv.id}).to_string());
    assert!(!shown(&chat_o, &pv.id, false).await, "gone for who is here");
    // Later the owner changes something else in the roster: said, kept, after the deletion.
    chat_o
        .set_role(&Keys::generate().id(), Role::MODERATOR)
        .unwrap();
    for _ in 0..8 {
        say_kept(&x, &space, "{\"t\":\"x\"}");
    }
    tokio::time::sleep(Duration::from_millis(1500)).await;
    let n = Hub::connect(&url, Keys::generate(), "re").await.unwrap();
    let newcomer = SpaceChat::open(&n, space.clone(), "New").await.unwrap();
    tokio::time::sleep(Duration::from_millis(3000)).await;
    assert!(newcomer.roster().role_of(&moder.id()).rank >= 20);
    assert!(!newcomer.messages().iter().any(|m| m.id == pv.id));
}

/// More false deletions than are kept, said to a reader who waits for a roster (found by the check of 2026-12-12).
#[tokio::test]
async fn a_waiting_deletion_is_not_pushed_out_by_false_ones() {
    let Some(url) = hub_url() else { return };
    let (owner, moder, v) = (Keys::generate(), Keys::generate(), Keys::generate());
    let space = Space::create("Room", Some(&owner));
    let o = Hub::connect(&url, owner.clone(), "re").await.unwrap();
    let chat_o = SpaceChat::open(&o, space.clone(), "Owner").await.unwrap();
    chat_o.set_role(&moder.id(), Role::MODERATOR).unwrap();
    tokio::time::sleep(Duration::from_millis(500)).await;
    // The roster ages out of what the relay keeps.
    let x = joined(&url, &Keys::generate(), &space).await;
    for i in 0..5010 {
        say_kept(&x, &space, "{\"t\":\"x\"}");
        if i % 50 == 49 {
            tokio::time::sleep(Duration::from_millis(40)).await;
        }
    }
    tokio::time::sleep(Duration::from_millis(1500)).await;
    let vh = Hub::connect(&url, v.clone(), "re").await.unwrap();
    let chat_v = SpaceChat::open(&vh, space.clone(), "Visitor")
        .await
        .unwrap();
    let pv = chat_v.send("removed by a moderator").await.unwrap();
    // A hundred more posts by a visitor, for the false deletions to name.
    let at = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_millis() as u64;
    let ids: Vec<String> = (0..100)
        .map(|i| format!("{:016x}", 0xabc000u64 + i))
        .collect();
    for (i, id) in ids.iter().enumerate() {
        say_kept(
            &x,
            &space,
            &json!({"t": "msg", "id": id, "x": format!("post {i}"), "at": at + i as u64, "n": "X"})
                .to_string(),
        );
    }
    assert!(shown(&chat_o, &pv.id, true).await);
    let mh = joined(&url, &moder, &space).await;
    say_kept(&mh, &space, &json!({"t": "del", "id": pv.id}).to_string());
    assert!(!shown(&chat_o, &pv.id, false).await, "gone for who is here");
    // Everyone who holds the roster leaves; a reader comes and holds none.
    let named = chat_o.roster();
    chat_v.close();
    chat_o.close();
    tokio::time::sleep(Duration::from_millis(800)).await;
    let r = Hub::connect(&url, Keys::generate(), "re").await.unwrap();
    let reader = SpaceChat::open(&r, space.clone(), "Reader").await.unwrap();
    tokio::time::sleep(Duration::from_millis(2500)).await;
    assert!(reader.roster().sig.is_none() && reader.messages().iter().any(|m| m.id == pv.id));
    // False deletions, not kept by the hub: `senders` people with no role, each naming the hundred posts.
    for _ in 0..51 {
        let h = joined(&url, &Keys::generate(), &space).await;
        for id in &ids {
            say(&h, &space, &json!({"t": "del", "id": id}).to_string());
        }
        tokio::time::sleep(Duration::from_millis(150)).await;
    }
    tokio::time::sleep(Duration::from_millis(2500)).await;
    // The owner comes back and says the roster.
    let o2 = Hub::connect(&url, owner.clone(), "re").await.unwrap();
    o2.join(&space.chat_room(), &space.chat_token(), None)
        .await
        .unwrap();
    say_kept(
        &o2,
        &space,
        &json!({"t": "roster", "r": named.to_json()}).to_string(),
    );
    for _ in 0..60 {
        if reader.roster().role_of(&moder.id()).rank >= 20 {
            break;
        }
        tokio::time::sleep(Duration::from_millis(100)).await;
    }
    tokio::time::sleep(Duration::from_millis(1500)).await;
    assert!(reader.roster().role_of(&moder.id()).rank >= 20);
    assert!(!reader.messages().iter().any(|m| m.id == pv.id));
}
