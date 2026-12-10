//! Writes vectors/core.json: what every Uplink library must reproduce byte for byte. Every value comes from fixed
//! inputs, so the file is the same each time it is written. `cargo run --example vectors > vectors/core.json`.

use serde_json::json;
use uplink_core::crypto::{self, Keys};
use uplink_core::hub::sign_in_message;
use uplink_core::{Roster, Space, SpaceKind};

fn main() {
    let a = Keys::from_hex(&"11".repeat(32)).unwrap();
    let b = Keys::from_hex(&"22".repeat(32)).unwrap();
    let seed = "3c".repeat(32);
    let space = Space {
        seed: seed.clone(),
        name: "Global chat".into(),
        owner: a.public_hex(),
        kind: SpaceKind::Text,
        relay: None,
    };
    let ro = space.read_only_room().unwrap();
    let nonce = [9u8; 12];
    let clear = json!({"t": "msg", "id": "0123456789abcdef", "x": "Hello, Uplink — ünïcödé ✓", "at": 1765000000000u64, "n": "Platform"}).to_string();
    let key = space.key();
    let mut roster = Roster::first(&a.public_hex(), SpaceKind::Text).next();
    roster.banned.insert(b.id());
    roster.grant_admin(&a, &"ab".repeat(16));
    let roster = roster.signed_by(&a);
    let hub_nonce = [5u8; 32];

    let out = json!({
        "about": "Uplink SDK test vectors: every library reproduces these. Keys are hex scalars; signatures are ECDSA P-256 over SHA-256, r||s; RFC 6979 makes them deterministic, but a library need only make signatures that verify and verify these.",
        "keys": [
            {"scalar": a.scalar_hex(), "public": a.public_hex(), "id": a.id()},
            {"scalar": b.scalar_hex(), "public": b.public_hex(), "id": b.id()},
        ],
        "conversation_key": hex::encode(crypto::conversation_key(&a, b.public()).unwrap()),
        "derive": [
            {"key": seed, "label": "voice room", "out": hex::encode(crypto::derive(&hex::decode(&seed).unwrap(), "voice room"))},
        ],
        "signature": {"key": a.public_hex(), "message": hex::encode(b"ghost-sdk vector"), "sig": hex::encode(a.sign(b"ghost-sdk vector"))},
        "sign_in": {
            "nonce": hex::encode(hub_nonce),
            "v1_message": hex::encode(sign_in_message(&hub_nonce, None)),
            "v2_host": "satellite.im",
            "v2_message": hex::encode(sign_in_message(&hub_nonce, Some("satellite.im"))),
        },
        "space": {
            "seed": seed,
            "name": space.name,
            "owner": space.owner,
            "kind": "text",
            "link": space.link(),
            "room": space.room(),
            "token": space.token(),
            "key": hex::encode(key),
            "chat_room": space.chat_room(),
            "chat_token": space.chat_token(),
            "read_only_room": ro.room,
            "read_only_base": ro.base,
        },
        "seal": {"key": hex::encode(key), "nonce": hex::encode(nonce), "clear": clear, "sealed": hex::encode(crypto::seal_with_nonce(&key, &nonce, clear.as_bytes()))},
        "roster": {"owner": a.public_hex(), "json": roster.to_json(), "signed": String::from_utf8(roster.signed_bytes()).unwrap()},
    });
    println!("{}", serde_json::to_string_pretty(&out).unwrap());
}
