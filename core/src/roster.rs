//! A space's roles, signed by its owner or an admin (`lib/voice/roles.dart`): who may write, moderate, remove and
//! ban. Every device enforces what the roster says of what it hears, since the relay checks none of it; a roster is
//! believed only where its signature checks out and its signer may manage the space.

use std::collections::{BTreeMap, BTreeSet};

use serde_json::{json, Map, Value};

use crate::crypto::{self, Keys};
use crate::space::SpaceKind;

/// What a role lets someone do. The order is the app's, and is the order a role's list is written in.
#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord, Hash)]
pub enum Perm {
    Speak,
    Video,
    Chat,
    Invite,
    MuteOthers,
    RemoveMembers,
    Ban,
    ManageMessages,
    UploadFiles,
    ManageFiles,
    /// Writes under a post, in its thread, without starting one: a feed where leaders post and everyone comments.
    /// Send messages ([Perm::Chat]) covers it, so a role with Chat need not name it; new permissions go at the end.
    Comment,
}

impl Perm {
    pub const ALL: [Perm; 11] = [
        Perm::Speak,
        Perm::Video,
        Perm::Chat,
        Perm::Invite,
        Perm::MuteOthers,
        Perm::RemoveMembers,
        Perm::Ban,
        Perm::ManageMessages,
        Perm::UploadFiles,
        Perm::ManageFiles,
        Perm::Comment,
    ];

    /// Its word on the wire.
    pub fn wire(self) -> &'static str {
        match self {
            Perm::Speak => "speak",
            Perm::Video => "video",
            Perm::Chat => "chat",
            Perm::Invite => "invite",
            Perm::MuteOthers => "muteOthers",
            Perm::RemoveMembers => "removeMembers",
            Perm::Ban => "ban",
            Perm::ManageMessages => "manageMessages",
            Perm::UploadFiles => "uploadFiles",
            Perm::ManageFiles => "manageFiles",
            Perm::Comment => "comment",
        }
    }

    pub fn named(s: &str) -> Option<Perm> {
        Perm::ALL.into_iter().find(|p| p.wire() == s)
    }

    /// The permissions a space of `kind` has.
    pub fn of(kind: SpaceKind) -> BTreeSet<Perm> {
        Perm::ALL
            .into_iter()
            .filter(|p| {
                kind == SpaceKind::Files || !matches!(p, Perm::UploadFiles | Perm::ManageFiles)
            })
            .collect()
    }

    /// What writing `thread`'s way takes: Comment in a thread, Send messages anywhere else.
    pub fn to_write(in_thread: bool) -> Perm {
        if in_thread {
            Perm::Comment
        } else {
            Perm::Chat
        }
    }
}

/// A role.
#[derive(Clone, Debug, PartialEq)]
pub struct Role {
    pub id: String,
    pub name: String,
    pub perms: BTreeSet<Perm>,
    /// Permissions from a newer build, kept as they came.
    pub extra: Vec<String>,
    /// Higher outranks lower.
    pub rank: i64,
    /// `#rrggbb`.
    pub color: Option<String>,
    /// Anything else a newer build wrote, kept so its signature still checks out.
    pub rest: Map<String, Value>,
}

impl Role {
    pub const ADMIN: &'static str = "admin";
    pub const MODERATOR: &'static str = "moderator";
    pub const MEMBER: &'static str = "member";

    /// A role of the space's own: `Role::new("commenter", "Commenter", 5, [Perm::Invite, Perm::Comment])`.
    pub fn new(id: &str, name: &str, rank: i64, perms: impl IntoIterator<Item = Perm>) -> Role {
        Role {
            id: id.into(),
            name: name.into(),
            perms: perms.into_iter().collect(),
            extra: vec![],
            rank,
            color: None,
            rest: Map::new(),
        }
    }

    /// Admin, Moderator and Member, as a new space has them.
    pub fn defaults_for(kind: SpaceKind) -> Vec<Role> {
        let files = kind == SpaceKind::Files;
        use Perm::*;
        let mut moderator = vec![
            Speak,
            Video,
            Chat,
            Invite,
            MuteOthers,
            RemoveMembers,
            ManageMessages,
        ];
        let mut member = vec![Speak, Video, Chat, Invite];
        if files {
            moderator.extend([UploadFiles, ManageFiles]);
            member.push(UploadFiles);
        }
        // Send messages covers Comment, so the admins' role doesn't name it: a new space's roster reads as it did.
        let admin = Perm::of(kind).into_iter().filter(|p| *p != Comment);
        vec![
            Role::new(Role::ADMIN, "Admin", 30, admin),
            Role::new(Role::MODERATOR, "Moderator", 20, moderator),
            Role::new(Role::MEMBER, "Member", 10, member),
        ]
    }

    pub fn to_json(&self) -> Value {
        let mut m = Map::new();
        for (k, v) in &self.rest {
            if !v.is_null() {
                m.insert(k.clone(), v.clone());
            }
        }
        m.insert("id".into(), self.id.clone().into());
        m.insert("n".into(), self.name.clone().into());
        let mut p: Vec<Value> = Perm::ALL
            .into_iter()
            .filter(|x| self.perms.contains(x))
            .map(|x| x.wire().into())
            .collect();
        p.extend(self.extra.iter().map(|x| Value::from(x.clone())));
        m.insert("p".into(), p.into());
        m.insert("r".into(), self.rank.into());
        if let Some(c) = &self.color {
            m.insert("c".into(), c.clone().into());
        }
        Value::Object(m)
    }

    pub fn from_json(j: &Value) -> Option<Role> {
        let o = j.as_object()?;
        let names: Vec<String> = o
            .get("p")?
            .as_array()?
            .iter()
            .map(|p| match p {
                Value::String(s) => s.clone(),
                other => other.to_string(),
            })
            .collect();
        let c = o.get("c").and_then(|c| c.as_str()).filter(|c| {
            c.len() == 7 && c.starts_with('#') && c[1..].bytes().all(|b| b.is_ascii_hexdigit())
        });
        Some(Role {
            id: o.get("id")?.as_str()?.into(),
            name: o.get("n")?.as_str()?.into(),
            rank: o.get("r")?.as_i64()?,
            perms: names.iter().filter_map(|p| Perm::named(p)).collect(),
            extra: names
                .iter()
                .filter(|p| Perm::named(p).is_none())
                .cloned()
                .collect(),
            color: c.map(|c| c.to_lowercase()),
            rest: o
                .iter()
                .filter(|(k, _)| !["id", "n", "p", "r", "c"].contains(&k.as_str()))
                .map(|(k, v)| (k.clone(), v.clone()))
                .collect(),
        })
    }
}

/// A space's roster: its roles, who holds which, who is banned or muted, and the signature that makes it believed.
#[derive(Clone, Debug, PartialEq)]
pub struct Roster {
    /// The owner's public key (33 bytes as hex); empty for a space with no owner.
    pub owner: String,
    /// Only a higher version replaces one held.
    pub version: i64,
    pub roles: Vec<Role>,
    /// Name → role id.
    pub assigned: BTreeMap<String, String>,
    /// Name → the owner's signature naming them admin (128 hex).
    pub admin_grants: BTreeMap<String, String>,
    pub banned: BTreeSet<String>,
    pub muted: BTreeSet<String>,
    /// The role of anyone not assigned one.
    pub newcomer: String,
    pub by: Option<String>,
    pub by_key: Option<String>,
    pub sig: Option<String>,
}

impl Roster {
    /// A new space's roster: the default roles, nobody assigned.
    pub fn first(owner: &str, kind: SpaceKind) -> Roster {
        Roster {
            owner: owner.into(),
            version: 0,
            roles: Role::defaults_for(kind),
            assigned: BTreeMap::new(),
            admin_grants: BTreeMap::new(),
            banned: BTreeSet::new(),
            muted: BTreeSet::new(),
            newcomer: Role::MEMBER.into(),
            by: None,
            by_key: None,
            sig: None,
        }
    }

    fn owner_id(&self) -> String {
        hex::decode(&self.owner)
            .map(|k| crypto::id_of(&k))
            .unwrap_or_default()
    }

    pub fn has_owner(&self) -> bool {
        !self.owner.is_empty()
    }

    pub fn is_owner(&self, id: &str) -> bool {
        self.has_owner() && id == self.owner_id()
    }

    fn roles(&self) -> Vec<Role> {
        if self.roles.is_empty() {
            Role::defaults_for(SpaceKind::Voice)
        } else {
            self.roles.clone()
        }
    }

    pub fn role_by_id(&self, id: &str) -> Option<Role> {
        self.roles().into_iter().find(|r| r.id == id)
    }

    /// The message an owner signs to name `id` an admin.
    pub fn grant_message(owner: &str, id: &str) -> Vec<u8> {
        format!("ghost-hangout admin|{owner}|{id}").into_bytes()
    }

    fn granted(&self, id: &str) -> bool {
        let (Some(g), true) = (self.admin_grants.get(id), self.has_owner()) else {
            return false;
        };
        let (Ok(owner), Ok(sig)) = (hex::decode(&self.owner), hex::decode(g)) else {
            return false;
        };
        crypto::verify(&owner, &Roster::grant_message(&self.owner, id), &sig)
    }

    /// The role `id` holds.
    pub fn role_of(&self, id: &str) -> Role {
        let defaults = Role::defaults_for(SpaceKind::Voice);
        if self.is_owner(id) {
            return self
                .role_by_id(Role::ADMIN)
                .unwrap_or_else(|| defaults[0].clone());
        }
        let mut named = self
            .assigned
            .get(id)
            .cloned()
            .unwrap_or_else(|| self.newcomer.clone());
        if named == Role::ADMIN && !self.granted(id) {
            named = if self.newcomer == Role::ADMIN {
                Role::MEMBER.into()
            } else {
                self.newcomer.clone()
            };
        }
        self.role_by_id(&named)
            .or_else(|| self.role_by_id(Role::MEMBER))
            .unwrap_or_else(|| defaults[2].clone())
    }

    /// Whether `id` may do `p`.
    pub fn can(&self, id: &str, p: Perm) -> bool {
        if self.is_owner(id) {
            return true;
        }
        if self.banned.contains(id) {
            return false;
        }
        if p == Perm::Speak && self.muted.contains(id) {
            return false;
        }
        let perms = if self.has_owner() {
            self.role_of(id).perms
        } else {
            Role::defaults_for(SpaceKind::Voice)[2].perms.clone()
        };
        // Whoever may send messages may comment.
        perms.contains(&p) || (p == Perm::Comment && perms.contains(&Perm::Chat))
    }

    /// Whether `id` may change the roster.
    pub fn can_manage(&self, id: &str) -> bool {
        self.is_owner(id) || (self.has_owner() && self.role_of(id).id == Role::ADMIN)
    }

    /// Whether `actor` is above `target`.
    pub fn outranks(&self, actor: &str, target: &str) -> bool {
        if actor == target || self.is_owner(target) {
            return false;
        }
        if self.is_owner(actor) {
            return true;
        }
        self.role_of(actor).rank > self.role_of(target).rank
    }

    fn body(&self) -> Map<String, Value> {
        let mut m = Map::new();
        m.insert("o".into(), self.owner.clone().into());
        m.insert("v".into(), self.version.into());
        m.insert(
            "roles".into(),
            self.roles
                .iter()
                .map(Role::to_json)
                .collect::<Vec<_>>()
                .into(),
        );
        m.insert("a".into(), json!(self.assigned));
        m.insert("g".into(), json!(self.admin_grants));
        m.insert("b".into(), json!(self.banned));
        m.insert("m".into(), json!(self.muted));
        m.insert("n".into(), self.newcomer.clone().into());
        m
    }

    /// What is signed: `ghost-hangout roster|` and the roster as JSON, its signer in it.
    pub fn signed_bytes(&self) -> Vec<u8> {
        let mut b = self.body();
        b.insert("by".into(), self.by.clone().into());
        b.insert("k".into(), self.by_key.clone().into());
        format!("ghost-hangout roster|{}", Value::Object(b)).into_bytes()
    }

    pub fn to_json(&self) -> Value {
        let mut b = self.body();
        b.insert("by".into(), self.by.clone().into());
        b.insert("k".into(), self.by_key.clone().into());
        b.insert("s".into(), self.sig.clone().into());
        Value::Object(b)
    }

    pub fn from_json(j: &Value) -> Option<Roster> {
        let o = j.as_object()?;
        let strs = |k: &str| -> BTreeMap<String, String> {
            o.get(k)
                .and_then(|v| v.as_object())
                .map(|m| {
                    m.iter()
                        .map(|(k, v)| {
                            (
                                k.clone(),
                                v.as_str()
                                    .map(String::from)
                                    .unwrap_or_else(|| v.to_string()),
                            )
                        })
                        .collect()
                })
                .unwrap_or_default()
        };
        let set = |k: &str| -> BTreeSet<String> {
            o.get(k)
                .and_then(|v| v.as_array())
                .map(|a| {
                    a.iter()
                        .map(|v| {
                            v.as_str()
                                .map(String::from)
                                .unwrap_or_else(|| v.to_string())
                        })
                        .collect()
                })
                .unwrap_or_default()
        };
        Some(Roster {
            owner: o.get("o")?.as_str()?.into(),
            version: o.get("v")?.as_i64()?,
            roles: o
                .get("roles")
                .and_then(|r| r.as_array())
                .map(|a| a.iter().filter_map(Role::from_json).collect())
                .unwrap_or_default(),
            assigned: strs("a"),
            admin_grants: strs("g"),
            banned: set("b"),
            muted: set("m"),
            newcomer: o
                .get("n")
                .and_then(|n| n.as_str())
                .unwrap_or(Role::MEMBER)
                .into(),
            by: o.get("by").and_then(|v| v.as_str()).map(String::from),
            by_key: o.get("k").and_then(|v| v.as_str()).map(String::from),
            sig: o.get("s").and_then(|v| v.as_str()).map(String::from),
        })
    }

    /// Whether this roster is to be believed for a space owned by `owner`.
    pub fn trusted_for(&self, owner: &str) -> bool {
        if owner.is_empty() || self.owner != owner {
            return false;
        }
        let (Some(by), Some(key), Some(sig)) = (&self.by, &self.by_key, &self.sig) else {
            return false;
        };
        let (Ok(k), Ok(s)) = (hex::decode(key), hex::decode(sig)) else {
            return false;
        };
        if crypto::id_of(&k) != *by
            || !crypto::verify(&k, &self.signed_bytes(), &s)
            || !self.can_manage(by)
        {
            return false;
        }
        if self
            .assigned
            .iter()
            .any(|(id, r)| r == Role::ADMIN && !self.granted(id))
        {
            return false;
        }
        let oid = self.owner_id();
        if self.banned.contains(&oid) || self.muted.contains(&oid) {
            return false;
        }
        self.role_by_id(Role::ADMIN).is_some()
            && self.role_by_id(&self.newcomer).is_some()
            && self.newcomer != Role::ADMIN
    }

    /// The next version, unsigned: change what you like, then [Roster::signed_by].
    pub fn next(&self) -> Roster {
        Roster {
            version: self.version + 1,
            by: None,
            by_key: None,
            sig: None,
            ..self.clone()
        }
    }

    /// This roster signed by `keys`.
    pub fn signed_by(mut self, keys: &Keys) -> Roster {
        self.by = Some(keys.id());
        self.by_key = Some(keys.public_hex());
        self.sig = None;
        self.sig = Some(hex::encode(keys.sign(&self.signed_bytes())));
        self
    }

    /// Names `id` an admin: only the owner can.
    pub fn grant_admin(&mut self, owner: &Keys, id: &str) {
        let sig = owner.sign(&Roster::grant_message(&self.owner, id));
        self.admin_grants.insert(id.into(), hex::encode(sig));
        self.assigned.insert(id.into(), Role::ADMIN.into());
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn owner_signs_and_is_believed() {
        let owner = Keys::generate();
        let r = Roster::first(&owner.public_hex(), SpaceKind::Text);
        let mut n = r.next();
        n.banned.insert("00".repeat(16));
        let s = n.signed_by(&owner);
        assert!(s.trusted_for(&owner.public_hex()));
        assert!(!s.can(&"00".repeat(16), Perm::Chat));
        let back = Roster::from_json(&s.to_json()).unwrap();
        assert!(back.trusted_for(&owner.public_hex()));
        let stranger = Keys::generate();
        assert!(!r
            .next()
            .signed_by(&stranger)
            .trusted_for(&owner.public_hex()));
    }

    #[test]
    fn comment_is_writing_under_a_post() {
        let owner = Keys::generate();
        let mut n = Roster::first(&owner.public_hex(), SpaceKind::Text).next();
        let commenter = Role::from_json(
            &json!({"id": "commenter", "n": "Commenter", "p": ["comment", "invite"], "r": 5}),
        )
        .unwrap();
        n.roles.push(commenter);
        n.newcomer = "commenter".into();
        let leader = "cd".repeat(16);
        n.assigned.insert(leader.clone(), Role::MEMBER.into());
        let s = n.signed_by(&owner);
        let reader = "ef".repeat(16);
        assert!(s.can(&reader, Perm::Comment) && !s.can(&reader, Perm::Chat));
        assert!(s.can(&leader, Perm::Comment) && s.can(&leader, Perm::Chat));
        assert!(s.can(&owner.id(), Perm::Comment));
        // Written in the enum's order, Comment last: what a build before it keeps (as `extra`) and writes back.
        let j = s.to_json();
        assert_eq!(j["roles"][3]["p"], json!(["invite", "comment"]));
        let back = Roster::from_json(&j).unwrap();
        assert!(back.trusted_for(&owner.public_hex()));
        // A new space's roles don't name it: Send messages covers it.
        for kind in [SpaceKind::Voice, SpaceKind::Text, SpaceKind::Files] {
            assert!(Role::defaults_for(kind)
                .iter()
                .all(|r| !r.perms.contains(&Perm::Comment)));
        }
        let none = Roster::first("", SpaceKind::Text);
        assert!(none.can(&reader, Perm::Comment));
    }

    #[test]
    fn admins_need_the_grant() {
        let owner = Keys::generate();
        let admin = Keys::generate();
        let mut n = Roster::first(&owner.public_hex(), SpaceKind::Text).next();
        n.grant_admin(&owner, &admin.id());
        let s = n.signed_by(&owner);
        assert!(s.trusted_for(&owner.public_hex()));
        assert!(s.can_manage(&admin.id()));
        let mut forged = Roster::first(&owner.public_hex(), SpaceKind::Text).next();
        forged.assigned.insert(admin.id(), Role::ADMIN.into());
        assert!(!forged.signed_by(&owner).trusted_for(&owner.public_hex()));
    }
}
