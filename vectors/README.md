# Test vectors

`core.json` holds what every Uplink library must reproduce byte for byte, from fixed inputs: keys and names, the
conversation key, a derived key, a signature, the hub's sign-in messages, a space's link, rooms, tokens and key, a
sealed packet, and a signed roster.

- Written by the Rust core: `cargo run -q --example vectors > vectors/core.json`.
- Checked with the Uplink app's own code (`test/sdk_vectors_test.dart` in the app): all of it agrees, signatures
  included (both sign deterministically, RFC 6979).
- Every language's library has a test that reads this file.

`refuse.json` holds what every library must refuse: private keys that are not 64 hex digits or not a number on the
curve, points that are not a compressed point on the curve, signatures and sealed packets that are bent, cut or of the
wrong length. Every language's library has a test that reads it (`refuse` in each test folder).
