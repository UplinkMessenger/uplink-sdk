//! A space's chat from the command line: joins it, says a line where one is given, and prints what it hears.
//!
//! `cargo run --example chat -- <hub url> <space link> <name> [line] [--for <seconds>]`
//!
//! With no link (`new`), makes a space owned by a fresh key and prints its link first.

use std::time::Duration;

use uplink_core::{ChatEvent, Hub, Keys, Space, SpaceChat};

#[tokio::main]
async fn main() -> Result<(), uplink_core::Error> {
    let mut args: Vec<String> = std::env::args().skip(1).collect();
    let mut wait = 10u64;
    if let Some(i) = args.iter().position(|a| a == "--for") {
        wait = args.get(i + 1).and_then(|s| s.parse().ok()).unwrap_or(10);
        args.drain(i..(i + 2).min(args.len()));
    }
    let [url, link, name, rest @ ..] = args.as_slice() else {
        eprintln!("chat <hub url> <space link | new> <name> [line] [--for <seconds>]");
        std::process::exit(2);
    };
    let keys = Keys::generate();
    let space = if link == "new" {
        let s = Space::create("Space", Some(&keys));
        println!("{}", s.link());
        s
    } else {
        Space::from_link(link)?
    };
    let hub = Hub::connect(url, keys, "cli").await?;
    let chat = SpaceChat::open(&hub, space, name).await?;
    let mut rx = chat.events();
    let print = |m: &uplink_core::Message| {
        println!(
            "{}",
            serde_json::json!({"from": m.from, "name": m.name, "text": m.text, "at": m.at})
        )
    };
    // What the hub kept came in with the join.
    for m in chat.messages() {
        print(&m);
    }
    if let Some(line) = rest.first() {
        chat.send(line).await?;
    }
    let _ = tokio::time::timeout(Duration::from_secs(wait), async {
        while let Ok(e) = rx.recv().await {
            match e {
                ChatEvent::Message(m) => print(&m),
                ChatEvent::Closed { .. } => break,
                _ => {}
            }
        }
    })
    .await;
    chat.close();
    hub.close();
    Ok(())
}
