//! Deletions refused for want of a role, waiting for a roster.

use std::collections::{BTreeMap, VecDeque};

/// How many are kept in all: as many packets as the relay keeps of a room, so what it hands a newcomer all fits.
pub(crate) const REFUSED_MOST: usize = 5000;

/// A deletion of the message `id` by somebody who had no right to it by the roster then held.
pub(crate) struct Refusal {
    pub by: String,
    pub id: String,
    pub signed: bool,
}

/// Those, kept to be judged by the next roster: a newcomer may hear a moderator's before the roster that names them one.
/// Kept by who the hub says sent them. Where there are too many, the sender with the most here loses their oldest, so one
/// deletion outlasts any number from a few others. (By the sender, not the key one is signed with: a new key costs
/// nothing, a connection something.)
#[derive(Default)]
pub(crate) struct Refused {
    /// By sender, oldest first.
    of: BTreeMap<String, VecDeque<Refusal>>,
    size: usize,
}

impl Refused {
    /// Keeps `f`, sent by `from`.
    pub fn add(&mut self, from: &str, mut f: Refusal) {
        let own = self.of.entry(from.into()).or_default();
        let was = own.iter().position(|x| x.id == f.id && x.by == f.by);
        match was.and_then(|i| own.remove(i)) {
            Some(was) => f.signed |= was.signed,
            None => self.size += 1,
        }
        own.push_back(f);
        if self.size <= REFUSED_MOST {
            return;
        }
        let (mut name, mut most) = (from, own.len());
        for (n, x) in &self.of {
            if x.len() > most {
                (name, most) = (n, x.len());
            }
        }
        let name = name.to_string();
        if let Some(x) = self.of.get_mut(&name) {
            x.pop_front();
            if x.is_empty() {
                self.of.remove(&name);
            }
        }
        self.size -= 1;
    }

    /// All of them, with who sent each; none are kept.
    pub fn take(&mut self) -> Vec<(String, Refusal)> {
        self.size = 0;
        std::mem::take(&mut self.of)
            .into_iter()
            .flat_map(|(from, own)| own.into_iter().map(move |f| (from.clone(), f)))
            .collect()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_sender_with_the_most_waiting_loses_their_oldest() {
        let mut r = Refused::default();
        let f = |by: &str, id: String| Refusal {
            by: by.into(),
            id,
            signed: false,
        };
        r.add("mod", f("mod", "real".into()));
        // A few senders, each under as many keys as they like.
        for i in 0..REFUSED_MOST * 2 {
            r.add(["x", "y", "z"][i % 3], f(&format!("key{i}"), "post".into()));
        }
        r.add(
            "mod",
            Refusal {
                signed: true,
                ..f("mod", "real".into())
            },
        );
        r.add("mod", f("mod", "real".into()));
        assert_eq!(r.size, REFUSED_MOST);
        let all = r.take();
        assert_eq!(all.len(), REFUSED_MOST);
        let real: Vec<_> = all.iter().filter(|(from, _)| from == "mod").collect();
        assert!(
            real.len() == 1 && real[0].1.signed,
            "said again, kept once, as signed"
        );
        let last = format!("key{}", REFUSED_MOST * 2 - 1);
        assert!(
            all.iter().any(|(_, f)| f.by == last),
            "the newest of the others' stay"
        );
        assert!(!all.iter().any(|(_, f)| f.by == "key0"));
        // Everyone with one: the last to come finds no room.
        for i in 0..=REFUSED_MOST {
            r.add(&format!("s{i}"), f("k", "post".into()));
        }
        assert_eq!(r.size, REFUSED_MOST);
        assert!(!r.of.contains_key(&format!("s{REFUSED_MOST}")));
    }
}
