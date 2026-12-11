//! `uplink`: make a space for your platform (its global chat, say), and run it from the command line or a server.
//!
//! ```sh
//! uplink new "Acme Lobby"        # a key and a space it owns: keep the two lines it prints
//! uplink tail                    # the chat as JSON lines, what is held and then what comes
//! uplink send "Welcome!"
//! uplink role <id> moderator     # and admin, member, ban, unban, remove, mute, unmute, delete
//! uplink keep                    # stay in the room, so whoever comes is handed the history and the roster
//! ```
//!
//! The space and its owner's key come from `UPLINK_SPACE` and `UPLINK_KEY` (or `--space` and `--key`); the relay from
//! `UPLINK_HUB` (or `--hub`), else the relay the link names, else Uplink's own.

use std::process::ExitCode;
use std::time::{Duration, Instant};

use serde_json::json;
use uplink_core::{
    ChatEvent, Embed, EmbedAction, EmbedField, Error, Hub, Keys, Message, Space, SpaceChat,
    SpaceKind,
};

const USAGE: &str = r##"uplink: make a space for your platform and run its chat

Making one:
  uplink new <name> [--kind text|voice|files|open] [--relay <host>]
      Makes a key and a space it owns, and prints both. Keep them: UPLINK_KEY is the
      space's owner (whoever holds it decides its roles), UPLINK_SPACE is its link.
  uplink keys                  Makes a key alone.
  uplink id                    The name (id) of UPLINK_KEY: what others see you as.
  uplink info [<link>]         What a link holds.

In it (as UPLINK_KEY, in UPLINK_SPACE):
  uplink tail [--for <s>]      The chat as JSON lines: what is held, then what comes.
  uplink send <text> [--reply <id>] [--thread <id>] [--embed <json>]...
      --embed adds a card under the words (up to 4; the text may then be ""), e.g.
      '{"kind":"trade","title":"Long BTC","link":"https://…","color":"#22aa66",
        "fields":[{"name":"Entry","value":"64,200"}],
        "actions":[{"label":"Open trade","id":"open"}],"footer":"…","data":{"trade":42}}'
  uplink people                Who is there now.
  uplink roster                The roles, as the space's signed roster says them.
  uplink role <id> <role>      admin (the owner alone), moderator, member, or one of the space's own.
  uplink ban <id> | unban <id> | remove <id> | mute <id> | unmute <id> | delete <message id>
  uplink keep                  Stays in the room, coming back when the connection drops: hands
                               the history and the roster to whoever comes, and says the roster
                               again now and then so the relay keeps it. Run it on your server.

Options:
  --key <hex>      The key (64 hex digits). Default: UPLINK_KEY.
  --space <link>   The space's link. Default: UPLINK_SPACE.
  --hub <url>      The relay's hub. Default: UPLINK_HUB, else the relay the link names,
                   else wss://satellite.im/hub.
  --name <name>    The name written under. Default: UPLINK_NAME, else the space's name.
"##;

/// What the command line said.
#[derive(Default)]
struct Args {
    words: Vec<String>,
    key: Option<String>,
    space: Option<String>,
    hub: Option<String>,
    name: Option<String>,
    kind: Option<String>,
    relay: Option<String>,
    secs: Option<u64>,
    reply: Option<String>,
    thread: Option<String>,
    embeds: Vec<String>,
}

fn parse(mut it: impl Iterator<Item = String>) -> Result<Args, String> {
    let mut a = Args::default();
    while let Some(w) = it.next() {
        let mut value = |flag: &str| it.next().ok_or(format!("{flag} needs a value"));
        match w.as_str() {
            "--key" => a.key = Some(value("--key")?),
            "--space" => a.space = Some(value("--space")?),
            "--hub" => a.hub = Some(value("--hub")?),
            "--name" => a.name = Some(value("--name")?),
            "--kind" => a.kind = Some(value("--kind")?),
            "--relay" => a.relay = Some(value("--relay")?),
            "--reply" => a.reply = Some(value("--reply")?),
            "--thread" => a.thread = Some(value("--thread")?),
            "--embed" => a.embeds.push(value("--embed")?),
            "--for" => {
                a.secs = Some(
                    value("--for")?
                        .parse()
                        .map_err(|_| "--for takes seconds".to_string())?,
                )
            }
            "-h" | "--help" => a.words.insert(0, "help".into()),
            f if f.starts_with("--") => return Err(format!("no option {f}")),
            _ => a.words.push(w),
        }
    }
    Ok(a)
}

fn env(name: &str) -> Option<String> {
    std::env::var(name).ok().filter(|v| !v.trim().is_empty())
}

impl Args {
    fn keys(&self) -> Result<Keys, String> {
        let hex = self
            .key
            .clone()
            .or_else(|| env("UPLINK_KEY"))
            .ok_or("no key: set UPLINK_KEY (uplink new makes one) or pass --key".to_string())?;
        Keys::from_hex(hex.trim()).map_err(|_| "UPLINK_KEY is not a key (64 hex digits)".into())
    }

    fn space(&self, given: Option<&String>) -> Result<Space, String> {
        let link = given
            .cloned()
            .or_else(|| self.space.clone())
            .or_else(|| env("UPLINK_SPACE"))
            .ok_or("no space: set UPLINK_SPACE (uplink new makes one) or pass --space")?;
        Space::from_link(link.trim()).map_err(|_| "UPLINK_SPACE is not a space's link".into())
    }

    fn hub_for(&self, space: &Space) -> String {
        self.hub
            .clone()
            .or_else(|| env("UPLINK_HUB"))
            .or_else(|| space.relay.as_ref().map(|r| format!("wss://{r}/hub")))
            .unwrap_or_else(|| "wss://satellite.im/hub".into())
    }

    fn name_for(&self, space: &Space) -> String {
        self.name
            .clone()
            .or_else(|| env("UPLINK_NAME"))
            .unwrap_or_else(|| space.name.clone())
    }
}

#[tokio::main]
async fn main() -> ExitCode {
    let args = match parse(std::env::args().skip(1)) {
        Ok(a) => a,
        Err(e) => {
            eprintln!("uplink: {e}\n\n{USAGE}");
            return ExitCode::from(2);
        }
    };
    match run(args).await {
        Ok(()) => ExitCode::SUCCESS,
        Err(e) => {
            eprintln!("uplink: {e}");
            ExitCode::FAILURE
        }
    }
}

async fn run(a: Args) -> Result<(), String> {
    let words: Vec<&str> = a.words.iter().map(String::as_str).collect();
    match words.as_slice() {
        [] | ["help"] => {
            print!("{USAGE}");
            Ok(())
        }
        ["keys"] => {
            let k = Keys::generate();
            println!("# A new key. Keep UPLINK_KEY secret: whoever holds it is this name.");
            println!("UPLINK_KEY={}", k.scalar_hex());
            println!("# Its name (id): {}", k.id());
            Ok(())
        }
        ["new", name] => new_space(&a, name),
        ["new", ..] => Err("uplink new <name>: one name, in quotes where it has spaces".into()),
        ["id"] => {
            let k = a.keys()?;
            println!("{}", k.id());
            Ok(())
        }
        ["info"] => info(&a.space(None)?),
        ["info", link] => info(&a.space(Some(&link.to_string()))?),
        ["tail"] => tail(&a).await,
        ["send", text] => {
            let embeds = a
                .embeds
                .iter()
                .map(|j| embed_arg(j))
                .collect::<Result<Vec<_>, _>>()?;
            let chat = Open::new(&a).await?;
            let m = chat
                .chat
                .send_full(text, &embeds, a.reply.as_deref(), a.thread.as_deref())
                .await
                .map_err(say)?;
            println!("{}", message_json(&m));
            chat.done().await
        }
        ["send", ..] => Err("uplink send <text>: one text, in quotes".into()),
        ["people"] => {
            let chat = Open::new(&a).await?;
            for p in chat.chat.people() {
                println!(
                    "{}",
                    json!({"id": p.id, "name": p.name, "username": p.username})
                );
            }
            chat.done().await
        }
        ["roster"] => {
            let chat = Open::new(&a).await?;
            let r = chat.chat.roster();
            if r.sig.is_none() {
                eprintln!("# No signed roster was heard: these are the space's first roles.");
            }
            println!(
                "{}",
                serde_json::to_string_pretty(&r.to_json()).unwrap_or_default()
            );
            chat.done().await
        }
        [verb @ ("role" | "ban" | "unban" | "remove" | "mute" | "unmute" | "delete"), rest @ ..] => {
            moderate(&a, verb, rest).await
        }
        ["keep"] => keep(&a).await,
        [other, ..] => Err(format!("no command {other}; uplink help lists them")),
    }
}

fn say(e: Error) -> String {
    e.to_string()
}

fn new_space(a: &Args, name: &str) -> Result<(), String> {
    let name = name.trim();
    if name.is_empty() {
        return Err("a space needs a name".into());
    }
    let made = a.key.is_none() && env("UPLINK_KEY").is_none();
    let keys = if made { Keys::generate() } else { a.keys()? };
    let kind = match a.kind.as_deref() {
        None | Some("text") => SpaceKind::Text,
        Some("voice") => SpaceKind::Voice,
        Some("files") => SpaceKind::Files,
        Some("open") => SpaceKind::Open,
        Some(k) => return Err(format!("no kind {k}: text, voice, files or open")),
    };
    let mut space = Space::create(name, Some(&keys)).with_kind(kind);
    if let Some(r) = &a.relay {
        space = space.on_relay(r);
    }
    if made {
        println!("# {name}: a space owned by a new key. Keep both lines, the key secret.");
        println!(
            "# UPLINK_KEY is the owner: whoever holds it decides who may write, moderate and ban."
        );
        println!("UPLINK_KEY={}", keys.scalar_hex());
    } else {
        println!(
            "# {name}: a space owned by the key you gave ({}).",
            keys.id()
        );
    }
    println!("# UPLINK_SPACE is its link: anyone who opens it, in Uplink or a browser, can join.");
    println!("UPLINK_SPACE={}", space.link());
    Ok(())
}

fn info(s: &Space) -> Result<(), String> {
    println!(
        "{}",
        serde_json::to_string_pretty(&json!({
            "name": s.name,
            "kind": s.kind.wire(),
            "owner": if s.owner.is_empty() { None } else { Some(&s.owner) },
            "ownerId": s.owner_id(),
            "relay": s.relay,
            "chatRoom": s.chat_room(),
            "link": s.link(),
        }))
        .unwrap_or_default()
    );
    Ok(())
}

fn message_json(m: &Message) -> serde_json::Value {
    let mut j = json!({"type": "message", "id": m.id, "from": m.from, "name": m.name, "text": m.text, "at": m.at,
           "edited": m.edited, "replyTo": m.reply_to, "thread": m.thread});
    if !m.embeds.is_empty() {
        j["embeds"] = m.embeds.iter().map(embed_json).collect();
    }
    j
}

/// A card as `--embed` takes it and `tail` writes it: the long names, not the message's short ones.
fn embed_json(e: &Embed) -> serde_json::Value {
    json!({
        "kind": e.kind, "title": e.title, "description": e.description, "link": e.link, "color": e.color,
        "fields": e.fields.iter().map(|f| json!({"name": f.name, "value": f.value})).collect::<Vec<_>>(),
        "actions": e.actions.iter().map(|a| json!({"label": a.label, "link": a.link, "id": a.id})).collect::<Vec<_>>(),
        "footer": e.footer, "data": e.data,
    })
}

/// `--embed`'s JSON as a card, checked as the library checks one before it is sent.
fn embed_arg(s: &str) -> Result<Embed, String> {
    let j: serde_json::Value =
        serde_json::from_str(s).map_err(|e| format!("--embed is not JSON: {e}"))?;
    let o = j.as_object().ok_or("--embed is a JSON object")?;
    if let Some(k) = o.keys().find(|k| {
        ![
            "kind",
            "title",
            "description",
            "link",
            "color",
            "fields",
            "actions",
            "footer",
            "data",
        ]
        .contains(&k.as_str())
    }) {
        return Err(format!("--embed has no {k:?}"));
    }
    let text = |v: &serde_json::Value, k: &str| -> Result<Option<String>, String> {
        match v.get(k) {
            None | Some(serde_json::Value::Null) => Ok(None),
            Some(serde_json::Value::String(s)) => Ok(Some(s.clone())),
            Some(_) => Err(format!("--embed's {k} is a string")),
        }
    };
    let mut e = Embed::new(&text(&j, "kind")?.unwrap_or_else(|| "card".into()));
    e.title = text(&j, "title")?.unwrap_or_default();
    e.description = text(&j, "description")?.unwrap_or_default();
    e.footer = text(&j, "footer")?.unwrap_or_default();
    e.link = text(&j, "link")?;
    e.color = text(&j, "color")?;
    for f in j
        .get("fields")
        .and_then(|f| f.as_array())
        .into_iter()
        .flatten()
    {
        e.fields.push(EmbedField {
            name: text(f, "name")?.unwrap_or_default(),
            value: text(f, "value")?.unwrap_or_default(),
        });
    }
    for a in j
        .get("actions")
        .and_then(|a| a.as_array())
        .into_iter()
        .flatten()
    {
        e.actions.push(EmbedAction {
            label: text(a, "label")?.unwrap_or_default(),
            link: text(a, "link")?,
            id: text(a, "id")?,
        });
    }
    e.data = j.get("data").filter(|d| !d.is_null()).cloned();
    e.check()?;
    Ok(e)
}

fn event_json(e: &ChatEvent) -> Option<serde_json::Value> {
    Some(match e {
        ChatEvent::Message(m) => message_json(m),
        ChatEvent::Edited { id, text } => json!({"type": "edited", "id": id, "text": text}),
        ChatEvent::Deleted { id } => json!({"type": "deleted", "id": id}),
        ChatEvent::Hello(p) => {
            json!({"type": "hello", "id": p.id, "name": p.name, "username": p.username})
        }
        ChatEvent::Left { id } => json!({"type": "left", "id": id}),
        ChatEvent::Typing { .. } => return None,
        ChatEvent::Roster(r) => json!({"type": "roster", "version": r.version}),
        ChatEvent::Removed { banned } => json!({"type": "removed", "banned": banned}),
        ChatEvent::Closed { code } => json!({"type": "closed", "code": code}),
        ChatEvent::Held { .. } | ChatEvent::Released { .. } | ChatEvent::Automod(_) => return None,
    })
}

/// The space's chat, open, once what the relay kept and the catching up have come in.
struct Open {
    hub: Hub,
    chat: SpaceChat,
}

impl Open {
    async fn new(a: &Args) -> Result<Open, String> {
        let space = a.space(None)?;
        let keys = a.keys()?;
        let url = a.hub_for(&space);
        let name = a.name_for(&space);
        let hub = Hub::connect(&url, keys, "cli")
            .await
            .map_err(|e| format!("{url}: {e}"))?;
        let chat = SpaceChat::open(&hub, space, &name).await.map_err(say)?;
        settle(&chat).await;
        Ok(Open { hub, chat })
    }

    /// Leaves, once what was said has gone out.
    async fn done(self) -> Result<(), String> {
        self.chat.close();
        self.hub.close();
        tokio::time::sleep(Duration::from_millis(400)).await;
        Ok(())
    }
}

/// Waits until the room has gone quiet for a moment (what the hub kept, and the answer to catching up, come in a
/// burst after the join), six seconds at most.
async fn settle(chat: &SpaceChat) {
    let mut rx = chat.events();
    let until = Instant::now() + Duration::from_secs(6);
    while Instant::now() < until {
        match tokio::time::timeout(Duration::from_millis(1200), rx.recv()).await {
            Ok(Ok(ChatEvent::Closed { .. })) | Err(_) => break,
            _ => {}
        }
    }
}

async fn tail(a: &Args) -> Result<(), String> {
    let space = a.space(None)?;
    let url = a.hub_for(&space);
    let hub = Hub::connect(&url, a.keys()?, "cli")
        .await
        .map_err(|e| format!("{url}: {e}"))?;
    let chat = SpaceChat::open(&hub, space.clone(), &a.name_for(&space))
        .await
        .map_err(say)?;
    let mut rx = chat.events();
    // What was held when the join answered; what comes after is printed as it comes, caught up on or new.
    for m in chat.messages() {
        println!("{}", message_json(&m));
    }
    let run = async {
        loop {
            match rx.recv().await {
                Ok(e) => {
                    if let Some(j) = event_json(&e) {
                        println!("{j}");
                    }
                    if matches!(e, ChatEvent::Closed { .. } | ChatEvent::Removed { .. }) {
                        break;
                    }
                }
                Err(tokio::sync::broadcast::error::RecvError::Lagged(_)) => {}
                Err(_) => break,
            }
        }
    };
    match a.secs {
        Some(s) => {
            let _ = tokio::time::timeout(Duration::from_secs(s), run).await;
        }
        None => {
            tokio::select! {
                _ = run => {}
                _ = tokio::signal::ctrl_c() => {}
            }
        }
    }
    chat.close();
    hub.close();
    tokio::time::sleep(Duration::from_millis(200)).await;
    Ok(())
}

async fn moderate(a: &Args, verb: &str, rest: &[&str]) -> Result<(), String> {
    let (id, role) = match (verb, rest) {
        ("role", [id, role]) => (id.to_string(), Some(role.to_string())),
        ("role", _) => return Err("uplink role <id> <role>".into()),
        (_, [id]) => (id.to_string(), None),
        _ => return Err(format!("uplink {verb} <id>")),
    };
    let open = Open::new(a).await?;
    let chat = &open.chat;
    if verb != "delete" && verb != "remove" && chat.roster().sig.is_none() {
        eprintln!(
            "# No signed roster was heard, so this starts from the space's first roles. If one was made before and has \
             gone from the relay, run `uplink keep` on a server so it is always there."
        );
    }
    let done = match verb {
        "role" => chat.set_role(&id, role.as_deref().unwrap_or("member")),
        "ban" => chat.ban(&id),
        "unban" => chat.unban(&id),
        "remove" => chat.remove(&id),
        "mute" => chat.mute(&id, true),
        "unmute" => chat.mute(&id, false),
        "delete" => chat.delete(&id),
        _ => unreachable!(),
    };
    done.map_err(say)?;
    let r = chat.roster();
    println!(
        "{}",
        json!({"ok": true, "did": verb, "id": id, "role": role, "rosterVersion": r.version})
    );
    open.done().await
}

/// Stays in the room for good: hands history and the roster to whoever comes (the library answers their catching
/// up), and says the roster again, kept, after every 150 kept packets heard and every six hours, so it never falls out
/// of the ones the relay keeps. Comes back when the connection drops, waiting longer each time up to a minute.
async fn keep(a: &Args) -> Result<(), String> {
    let space = a.space(None)?;
    let keys = a.keys()?;
    let url = a.hub_for(&space);
    let name = a.name_for(&space);
    let mut wait = 1u64;
    loop {
        let session = async {
            let hub = Hub::connect(&url, keys.clone(), "keeper")
                .await
                .map_err(|e| format!("{url}: {e}"))?;
            let chat = SpaceChat::open(&hub, space.clone(), &name)
                .await
                .map_err(say)?;
            let mut rx = chat.events();
            settle(&chat).await;
            let r = chat.roster();
            eprintln!(
                "uplink keep: in {} on {url} as {} ({} messages held, roster version {})",
                space.name,
                keys.id(),
                chat.messages().len(),
                r.version
            );
            let _ = chat.announce_roster();
            let mut since = 0u32;
            let mut said_at = Instant::now();
            loop {
                let heard = tokio::time::timeout(Duration::from_secs(600), rx.recv()).await;
                match heard {
                    Ok(Ok(ChatEvent::Closed { .. })) => break,
                    Ok(Ok(
                        ChatEvent::Message(_)
                        | ChatEvent::Edited { .. }
                        | ChatEvent::Deleted { .. },
                    )) => since += 1,
                    Ok(Ok(ChatEvent::Roster(_))) => {
                        since = 0;
                        said_at = Instant::now();
                    }
                    Ok(Err(tokio::sync::broadcast::error::RecvError::Closed)) => break,
                    _ => {}
                }
                if since >= 150 || said_at.elapsed() > Duration::from_secs(6 * 3600) {
                    let _ = chat.announce_roster();
                    since = 0;
                    said_at = Instant::now();
                }
            }
            Ok::<(), String>(())
        };
        tokio::select! {
            r = session => {
                match r {
                    Ok(()) => { eprintln!("uplink keep: the connection closed; coming back"); wait = 1; }
                    Err(e) => eprintln!("uplink keep: {e}; trying again in {wait}s"),
                }
            }
            _ = tokio::signal::ctrl_c() => return Ok(()),
        }
        tokio::time::sleep(Duration::from_secs(wait)).await;
        wait = (wait * 2).min(60);
    }
}
