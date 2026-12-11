//! Against a real relay: `UPLINK_TEST_HUB=ws://127.0.0.1:8787/hub cargo test --test live`. Skipped without it.
//! A relay of your own for it: `dart run bin/relay.dart --port 8787` in github.com/UplinkMessenger/uplink-relay.

use std::time::Duration;

use uplink_core::{ChatEvent, Hub, HubEvent, Keys, Roster, Space, SpaceChat};

fn hub_url() -> Option<String> {
    std::env::var("UPLINK_TEST_HUB").ok()
}

async fn next_message(rx: &mut tokio::sync::broadcast::Receiver<ChatEvent>, text: &str) -> bool {
    tokio::time::timeout(Duration::from_secs(10), async {
        loop {
            match rx.recv().await {
                Ok(ChatEvent::Message(m)) if m.text == text => return true,
                Ok(_) => {}
                Err(_) => return false,
            }
        }
    })
    .await
    .unwrap_or(false)
}

#[tokio::test]
async fn two_installs_talk_in_a_space() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Global chat", Some(&owner));

    let a = Hub::connect(&url, owner.clone(), "sdk-test").await.unwrap();
    let chat_a = SpaceChat::open(&a, space.clone(), "Platform")
        .await
        .unwrap();

    let b = Hub::connect(&url, Keys::generate(), "sdk-test")
        .await
        .unwrap();
    let chat_b = SpaceChat::open(&b, Space::from_link(&space.link()).unwrap(), "Guest")
        .await
        .unwrap();
    let mut rx_b = chat_b.events();
    let mut rx_a = chat_a.events();

    chat_a.send("hello from the platform").await.unwrap();
    assert!(
        next_message(&mut rx_b, "hello from the platform").await,
        "b heard a"
    );
    chat_b.send("hello back").await.unwrap();
    assert!(next_message(&mut rx_a, "hello back").await, "a heard b");

    // b takes a name: a is told, and b's messages carry it.
    chat_b.rename(" Guest Two ");
    assert_eq!(chat_b.name(), "Guest Two");
    let b_id = b.id().to_string();
    let told = tokio::time::timeout(Duration::from_secs(10), async {
        loop {
            match rx_a.recv().await {
                Ok(ChatEvent::Hello(p)) if p.id == b_id && p.name == "Guest Two" => return true,
                Ok(_) => {}
                Err(_) => return false,
            }
        }
    })
    .await
    .unwrap_or(false);
    assert!(told, "a heard the new name");
    let m = chat_b.send("named now").await.unwrap();
    assert_eq!(m.name, "Guest Two");

    // Someone who comes later is handed what the hub kept.
    let c = Hub::connect(&url, Keys::generate(), "sdk-test")
        .await
        .unwrap();
    let chat_c = SpaceChat::open(&c, space.clone(), "Late").await.unwrap();
    tokio::time::sleep(Duration::from_secs(2)).await;
    let texts: Vec<String> = chat_c.messages().into_iter().map(|m| m.text).collect();
    assert!(
        texts.contains(&"hello from the platform".to_string())
            && texts.contains(&"hello back".to_string()),
        "c caught up: {texts:?}"
    );

    // The owner bans b: everyone stops hearing b.
    chat_a.ban(b.id()).unwrap();
    tokio::time::sleep(Duration::from_secs(1)).await;
    assert!(
        chat_c.roster().banned.contains(b.id()),
        "c took the owner's roster"
    );
    let mut rx_c = chat_c.events();
    let _ = chat_b.send("am I still here?").await;
    assert!(
        !next_message_quick(&mut rx_c, "am I still here?").await,
        "nobody hears a banned install"
    );
}

async fn next_message_quick(
    rx: &mut tokio::sync::broadcast::Receiver<ChatEvent>,
    text: &str,
) -> bool {
    tokio::time::timeout(Duration::from_secs(2), async {
        loop {
            if let Ok(ChatEvent::Message(m)) = rx.recv().await {
                if m.text == text {
                    return true;
                }
            }
        }
    })
    .await
    .unwrap_or(false)
}

#[tokio::test]
async fn a_held_roster_is_believed_where_the_owner_signed_it_and_a_close_says_its_code() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Held roster", Some(&owner));
    let guest = Keys::generate();
    // Signed by the owner and kept from before, but no longer among the room's newest packets (here: never said).
    let mut next = Roster::first(&space.owner, space.kind).next();
    next.banned.insert(guest.id());
    let held = next.signed_by(&owner);

    let b = Hub::connect(&url, Keys::generate(), "sdk-test")
        .await
        .unwrap();
    let chat_b = SpaceChat::open_with_roster(&b, space.clone(), "Guest", Some(held.clone()))
        .await
        .unwrap();
    assert_eq!(chat_b.roster().version, held.version);
    assert!(chat_b.roster().banned.contains(&guest.id()));
    // One the owner didn't sign is not believed.
    let mut forged = held.clone();
    forged.sig = None;
    let c = Hub::connect(&url, Keys::generate(), "sdk-test")
        .await
        .unwrap();
    let chat_c = SpaceChat::open_with_roster(&c, space.clone(), "Guest", Some(forged))
        .await
        .unwrap();
    assert_eq!(chat_c.roster().version, 0);

    // The same name and device again takes the first one's place: it is told 4409. Closing one's own says no code.
    let closed = |hub: &Hub| {
        let mut rx = hub.events();
        async move {
            tokio::time::timeout(Duration::from_secs(10), async move {
                loop {
                    match rx.recv().await {
                        Ok(HubEvent::Closed { code }) => return Some(code),
                        Ok(_) => {}
                        Err(_) => return None,
                    }
                }
            })
            .await
            .ok()
            .flatten()
        }
    };
    let d1 = Hub::connect(&url, guest.clone(), "same device")
        .await
        .unwrap();
    let replaced = closed(&d1);
    let d2 = Hub::connect(&url, guest.clone(), "same device")
        .await
        .unwrap();
    assert_eq!(replaced.await, Some(Some(4409)));
    let mine = closed(&d2);
    d2.close();
    assert_eq!(mine.await, Some(None));
    b.close();
    c.close();
}

#[tokio::test]
async fn a_history_is_held_to_the_roster_as_live_messages_are() {
    let Some(url) = hub_url() else { return };
    let owner = Keys::generate();
    let space = Space::create("Held to the roster", Some(&owner));
    let a = Hub::connect(&url, owner.clone(), "sdk-test").await.unwrap();
    let chat_a = SpaceChat::open(&a, space.clone(), "Owner").await.unwrap();
    let banned = Keys::generate();
    let banned_id = Hub::connect(&url, banned, "sdk-test").await.unwrap().id().to_string();
    chat_a.ban(&banned_id).unwrap();

    // Someone answering a newcomer's catching up names a banned writer beside an ordinary one.
    let f = Hub::connect(&url, Keys::generate(), "sdk-test").await.unwrap();
    let _chat_f = SpaceChat::open(&f, space.clone(), "Forger").await.unwrap();
    let b = Hub::connect(&url, Keys::generate(), "sdk-test").await.unwrap();
    let chat_b = SpaceChat::open(&b, space.clone(), "Newcomer").await.unwrap();
    let mut rx_b = chat_b.events();
    tokio::time::sleep(Duration::from_secs(1)).await;
    assert!(chat_b.roster().banned.contains(&banned_id), "b took the owner's roster");
    let hist = serde_json::json!({"t": "hist", "to": b.id(), "m": [
        {"id": "aaaaaaaaaaaaaaaa", "x": "from the banned", "at": 1, "n": "Banned", "f": banned_id},
        {"id": "bbbbbbbbbbbbbbbb", "x": "from a member", "at": 2, "n": "Member", "f": "0123456789abcdef0123456789abcdef"},
    ]});
    let sealed = uplink_core::crypto::seal(&space.key(), hist.to_string().as_bytes());
    f.send_room_to(&space.chat_room(), b.id(), &sealed).unwrap();
    assert!(next_message(&mut rx_b, "from a member").await, "b took the member's words");
    let texts: Vec<String> = chat_b.messages().into_iter().map(|m| m.text).collect();
    assert!(!texts.contains(&"from the banned".to_string()), "b took a banned writer's words from a history: {texts:?}");
}
