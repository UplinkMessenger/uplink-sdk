//! Every library refuses what is in ../vectors/refuse.json: keys, points, signatures and sealed packets that are not
//! what they should be. One wrong answer here is two libraries reading one input two ways.
use serde_json::Value;
use uplink_core::crypto::{open, verify, Keys};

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
    for c in cases(&v, "open") {
        assert!(
            open(&bytes(&c, "key"), &bytes(&c, "sealed")).is_none(),
            "open {}",
            c["what"]
        );
    }
}
