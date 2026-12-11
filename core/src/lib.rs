//! # uplink-core
//!
//! The Uplink protocol in Rust, held byte for byte to the app (github.com/UplinkMessenger/Uplink): an install's keys and
//! name, signing in to a relay's hub, rooms, a space's room, token and key made from its seed, and the space's chat,
//! all sealed end to end. What a space's chat believes is in `PROTOCOL.md`: messages, edits and deletions are signed
//! by their writers, rosters by the space's owner or an admin, each bound to its space.
//!
//! ```no_run
//! # async fn run() -> Result<(), uplink_core::Error> {
//! use uplink_core::{Keys, Space, Hub, SpaceChat};
//! let keys = Keys::generate();
//! let space = Space::create("Lobby", Some(&keys));
//! let hub = Hub::connect("wss://satellite.im/hub", keys, "bot").await?;
//! let chat = SpaceChat::open(&hub, space, "Lobby bot").await?;
//! chat.send("Hello from Rust").await?;
//! # Ok(()) }
//! ```

pub mod chat;
pub mod crypto;
pub mod embed;
pub mod hub;
pub mod roster;
pub mod space;
pub mod text;

pub use chat::{ChatEvent, Message, SpaceChat};
pub use crypto::Keys;
pub use embed::{Embed, EmbedAction, EmbedField};
pub use hub::{Hub, HubEvent};
pub use roster::{Perm, Role, Roster};
pub use space::{Space, SpaceKind};

/// What can go wrong.
#[derive(Debug, thiserror::Error)]
pub enum Error {
    #[error("not a key")]
    BadKey,
    #[error("not a space link")]
    BadLink,
    #[error("the relay refused: {0}")]
    Refused(String),
    #[error("the connection closed")]
    Closed,
    #[error("no answer in time")]
    Timeout,
    #[error("websocket: {0}")]
    Socket(#[from] tokio_tungstenite::tungstenite::Error),
    #[error("not allowed: {0}")]
    NotAllowed(&'static str),
    #[error("{0}")]
    Other(String),
}
