//! Plain text and numbers as every library reads them (`PROTOCOL.md`): what is trimmed, which characters are format
//! characters, and which JSON numbers are numbers at all. The same rules in the TypeScript, Go and Dart libraries,
//! held by `vectors/core.json`, so that no packet reads one way here and another there.

use serde_json::Value;

/// The most characters in a message's words, or an edit's.
pub const WORDS_MOST: usize = 4000;
/// The most characters in a name (a message's `n`, a hello's).
pub const NAME_MOST: usize = 64;
/// The largest roster version or epoch.
pub const VERSION_MOST: i64 = 2_147_483_647;
/// The largest time (`at`, `ed`): 2^53 − 1, the largest whole number every library holds exactly.
pub const TIME_MOST: u64 = 9_007_199_254_740_991;
/// How far after the reader's clock a message or edit may be dated.
pub const AHEAD_MOST_MS: u64 = 5 * 60 * 1000;

/// How many objects and arrays deep a packet may nest.
pub const DEPTH_MOST: usize = 64;
/// How deep a message may: less, so that one in a history never makes the history too deep to read.
pub const MESSAGE_DEPTH_MOST: usize = 48;

/// How many objects and arrays deep `v` nests: a number is 0, `{}` is 1.
pub fn depth(v: &Value) -> usize {
    match v {
        Value::Object(o) => 1 + o.values().map(depth).max().unwrap_or(0),
        Value::Array(a) => 1 + a.iter().map(depth).max().unwrap_or(0),
        _ => 0,
    }
}

/// `s` with Unicode white space taken off both ends.
pub fn trim(s: &str) -> &str {
    s.trim()
}

/// `s` trimmed and cut at `most` characters.
pub fn cut(s: &str, most: usize) -> String {
    trim(s).chars().take(most).collect()
}

/// Whether `c` is one of the format characters every library refuses where they could hide what a link is.
pub fn is_format(c: char) -> bool {
    matches!(c as u32,
        0x00AD | 0x0600..=0x0605 | 0x061C | 0x06DD | 0x070F | 0x0890..=0x0891 | 0x08E2 | 0x180E
        | 0x200B..=0x200F | 0x202A..=0x202E | 0x2060..=0x2064 | 0x2066..=0x206F | 0xFEFF | 0xFFF9..=0xFFFB
        | 0x110BD | 0x110CD | 0x13430..=0x1343F | 0x1BCA0..=0x1BCA3 | 0x1D173..=0x1D17A | 0xE0001
        | 0xE0020..=0xE007F)
}

/// `v` where it is a JSON integer (no `.`, `e` or `E` written) between `lo` and `hi`.
pub fn int_in(v: Option<&Value>, lo: i64, hi: i64) -> Option<i64> {
    // serde_json reads a number written with `.` or an exponent as a float, which as_i64 refuses.
    let n = v?.as_i64()?;
    (lo..=hi).contains(&n).then_some(n)
}

/// `v` where it is a time: a JSON integer from 0 to [TIME_MOST].
pub fn time_of(v: Option<&Value>) -> Option<u64> {
    let n = v?.as_u64()?;
    (n <= TIME_MOST).then_some(n)
}

/// Whether `s` is an install's name: 32 lowercase hex digits.
pub fn is_id(s: &str) -> bool {
    s.len() == 32
        && s.bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

/// Whether `s` is `n` lowercase hex digits.
pub fn is_hex(s: &str, n: usize) -> bool {
    s.len() == n
        && s.bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn depth_counts_objects_and_arrays() {
        assert_eq!(depth(&json!(1)), 0);
        assert_eq!(depth(&json!({"a": [1, {"b": {}}], "c": []})), 4);
    }

    #[test]
    fn numbers_are_integers_in_range() {
        let v: Value =
            serde_json::from_str(r#"[1, 1.0, 1e0, -1, 2147483648, 9007199254740992]"#).unwrap();
        assert_eq!(int_in(v.get(0), 0, VERSION_MOST), Some(1));
        assert_eq!(int_in(v.get(1), 0, VERSION_MOST), None);
        assert_eq!(int_in(v.get(2), 0, VERSION_MOST), None);
        assert_eq!(int_in(v.get(3), 0, VERSION_MOST), None);
        assert_eq!(int_in(v.get(4), 0, VERSION_MOST), None);
        assert_eq!(time_of(v.get(5)), None);
        assert_eq!(time_of(Some(&json!(TIME_MOST))), Some(TIME_MOST));
    }

    #[test]
    fn white_space_and_format() {
        assert_eq!(trim("\u{85} a \u{3000}"), "a");
        assert_eq!(trim("\u{feff}"), "\u{feff}");
        assert!(is_format('\u{202e}') && is_format('\u{feff}') && !is_format('a'));
    }
}
