# Uplink SDK

Build on [Uplink](https://satellite.im): give your platform a global chat, embed a circle's spaces in your own site or
app, or drive Uplink from your own UI. Everything said is sealed end to end, exactly as in the app; the relay carries
bytes it cannot read.

> **Early work.** This repository is being built in the open. The checklist below is where it stands.

## What is here

| Folder | What it is |
| --- | --- |
| `core/` | `uplink-core`: the Uplink protocol in Rust. Identity, the relay's hub, spaces and their chat, sealing. The reference every other library is held to. |
| `js/` | `@uplink/sdk`: TypeScript, for Node and the browser, written natively (WebCrypto). |
| `go/` | `uplink-go`: Go, written natively. |
| `dart/` | `uplink_sdk`: Dart and Flutter, written natively. |
| `vectors/` | Test vectors every library must reproduce byte for byte: keys, names, signatures, a space's room, token and key, sealed packets. |
| `docs/` | The SDK's guide and reference, with examples in each language. |

Each language has its own library, written the way that language's developers expect, where that makes sense. The
Rust core is the reference: it is checked against the real app and relay, and it writes the vectors the others are
checked against.

## Roadmap

- [ ] **Core protocol (Rust):** identity, hub sign-in, rooms, a space's seed → room, token and key, its chat
- [ ] **Test vectors** shared by every language, checked against the app's own
- [ ] **Headless libraries:** Rust, JavaScript/TypeScript, Go, Dart
- [ ] **Global chat:** create a space for a platform, owned by the platform's key, with signed roles for moderators
- [ ] **Embed a circle's spaces** through one platform-agnostic API
- [ ] **UI kits** for Flutter, React Native, iOS and Android that match the app's look and behaviour
- [ ] **Drop-in modules:** live chat, global chat and more, with a web dashboard for admins
- [ ] **API documentation** for every feature, with a picker for the language of the examples
- [ ] **All of the app's major features** reachable through the APIs

## Licence

AGPL-3.0, like the rest of Uplink. See `LICENSE`.
