//! Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
//! what they should be. One wrong answer here is two libraries reading one input two ways.
use serde_json::Value;
use uplink_core::chat::open_signed;
use uplink_core::crypto::{open, verify, Keys};
use uplink_core::{text, Role, Roster};

fn cases(v: &Value, set: &str) -> Vec<Value> {
    v[set]
        .as_array()
        .unwrap_or_else(|| panic!("no {set}"))
        .clone()
}

fn bytes(c: &Value, key: &str) -> Vec<u8> {
    hex::decode(c[key].as_str().unwrap()).unwrap()
}

#[test]
fn what_must_be_refused_is() {
    let raw = std::fs::read_to_string(concat!(
        env!("CARGO_MANIFEST_DIR"),
        "/../vectors/refuse.json"
    ))
    .unwrap();
    let v: Value = serde_json::from_str(&raw).unwrap();
    let mine = Keys::from_hex(v["scalar"].as_str().unwrap()).unwrap();
    for c in cases(&v, "hex_scalar") {
        assert!(
            Keys::from_hex(c["in"].as_str().unwrap()).is_err(),
            "hex_scalar {}",
            c["what"]
        );
    }
    for c in cases(&v, "scalar_bytes") {
        assert!(
            Keys::from_scalar(&bytes(&c, "hex")).is_err(),
            "scalar_bytes {}",
            c["what"]
        );
    }
    for c in cases(&v, "agree") {
        assert!(
            mine.agree(&bytes(&c, "pub")).is_err(),
            "agree {}",
            c["what"]
        );
    }
    for c in cases(&v, "verify") {
        assert!(
            !verify(&bytes(&c, "key"), &bytes(&c, "msg"), &bytes(&c, "sig")),
            "verify {}",
            c["what"]
        );
    }
    let room = v["signed_room"].as_str().unwrap();
    for c in cases(&v, "signed") {
        assert!(
            open_signed(
                c["clear"].as_str().unwrap(),
                c["kind"].as_str().unwrap(),
                room
            )
            .is_none(),
            "signed {}",
            c["what"]
        );
    }
    for c in cases(&v, "role_reads") {
        let j = text::read_json(c["json"].as_str().unwrap()).unwrap();
        assert_eq!(
            Role::from_json(&j).is_some(),
            c["reads"] == true,
            "role {}",
            c["what"]
        );
    }
    for c in cases(&v, "open") {
        assert!(
            open(&bytes(&c, "key"), &bytes(&c, "sealed")).is_none(),
            "open {}",
            c["what"]
        );
    }
}

#[test]
fn an_admin_taken_away_does_not_come_back() {
    let raw = include_str!("../../vectors/refuse.json");
    let v: Value = serde_json::from_str(raw).unwrap();
    let o = &v["roster_order"];
    let (owner, room) = (o["owner"].as_str().unwrap(), o["room"].as_str().unwrap());
    let roster = |set: &str, name: &str| {
        let t = o[set][name].as_str().unwrap();
        Roster::from_json(&text::read_json(t).unwrap()).unwrap()
    };
    for name in o["believed"].as_object().unwrap().keys() {
        assert!(roster("believed", name).trusted_in(owner, room), "{name}");
    }
    for name in o["not_believed"].as_object().unwrap().keys() {
        assert!(
            !roster("not_believed", name).trusted_in(owner, room),
            "{name}"
        );
    }
    for c in o["takes"].as_array().unwrap() {
        let of = |k: &str| roster("believed", c[k].as_str().unwrap());
        assert_eq!(of("next").replaces(&of("held")), c["takes"] == true, "{c}");
    }
}
