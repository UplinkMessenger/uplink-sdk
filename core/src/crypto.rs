//! The cryptography every part of Uplink stands on, byte for byte as the app does it (`lib/net/crypto.dart`):
//! P-256 key pairs, the name an install is known by, ECDSA signatures as 64 raw bytes, keys made from keys with
//! HMAC-SHA256, and sealing with AES-256-GCM.

use aes_gcm::aead::{Aead, KeyInit, Payload};
use aes_gcm::{Aes256Gcm, Nonce};
use hmac::{Hmac, Mac};
use p256::ecdsa::signature::{Signer, Verifier};
use p256::ecdsa::{Signature, SigningKey, VerifyingKey};
use p256::elliptic_curve::sec1::ToSec1Point;
use p256::{PublicKey, SecretKey};
use rand::RngCore;
use sha2::{Digest, Sha256};

use crate::Error;

/// What every sealed packet is bound to (GCM's additional data).
const AAD: &[u8] = b"ghost-net-v1";

/// An install's key pair on P-256: who it is to everyone it talks to.
#[derive(Clone)]
pub struct Keys {
    secret: SecretKey,
    public: [u8; 33],
}

impl std::fmt::Debug for Keys {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("Keys")
            .field("id", &self.id())
            .finish_non_exhaustive()
    }
}

impl Keys {
    /// A new key pair.
    pub fn generate() -> Self {
        // 32 bytes from the system, drawn again in the one case in 2^32 that they are not a number on the curve.
        loop {
            if let Ok(keys) = Self::from_scalar(&random_bytes(32)) {
                return keys;
            }
        }
    }

    /// The pair whose private half is these 32 bytes.
    pub fn from_scalar(scalar: &[u8]) -> Result<Self, Error> {
        // All 32 bytes: a shorter run would be padded with zeros and read as another key, which the other libraries
        // refuse.
        if scalar.len() != 32 {
            return Err(Error::BadKey);
        }
        let secret = SecretKey::from_slice(scalar).map_err(|_| Error::BadKey)?;
        Ok(Self::from_secret(secret))
    }

    /// The pair whose private half is these 64 hex digits.
    pub fn from_hex(scalar: &str) -> Result<Self, Error> {
        Self::from_scalar(&hex::decode(scalar).map_err(|_| Error::BadKey)?)
    }

    fn from_secret(secret: SecretKey) -> Self {
        let point = secret.public_key().to_sec1_point(true);
        let mut public = [0u8; 33];
        public.copy_from_slice(point.as_bytes());
        Keys { secret, public }
    }

    /// The private half's 32 bytes: keep them somewhere safe.
    pub fn scalar(&self) -> [u8; 32] {
        self.secret.to_bytes().into()
    }

    /// The private half as 64 hex digits.
    pub fn scalar_hex(&self) -> String {
        hex::encode(self.scalar())
    }

    /// The public half: 33 bytes, compressed (02 or 03, then x).
    pub fn public(&self) -> &[u8; 33] {
        &self.public
    }

    /// The public half as 66 hex digits.
    pub fn public_hex(&self) -> String {
        hex::encode(self.public)
    }

    /// The name the others know this install by ([id_of]).
    pub fn id(&self) -> String {
        id_of(&self.public)
    }

    /// A signature over `message` (hashed with SHA-256): r then s, 64 bytes.
    pub fn sign(&self, message: &[u8]) -> [u8; 64] {
        let key = SigningKey::from(&self.secret);
        let sig: Signature = key.sign(message);
        let mut out = [0u8; 64];
        out.copy_from_slice(&sig.to_bytes());
        out
    }

    /// Plain ECDH: the 32-byte x of this pair's private half times `theirs` (33 bytes, compressed).
    pub fn agree(&self, theirs: &[u8]) -> Result<[u8; 32], Error> {
        // Compressed and nothing else, as the Go and Dart libraries read it: one key has one spelling.
        if !compressed(theirs) {
            return Err(Error::BadKey);
        }
        let theirs = PublicKey::from_sec1_bytes(theirs).map_err(|_| Error::BadKey)?;
        let shared =
            p256::ecdh::diffie_hellman(self.secret.to_nonzero_scalar(), theirs.as_affine());
        let mut out = [0u8; 32];
        out.copy_from_slice(shared.raw_secret_bytes());
        Ok(out)
    }
}

/// Whether `key` is spelt as a compressed point: 33 bytes, the first 02 or 03. SEC 1 has a 33-byte form starting 05
/// too, which this library's curve would read and the others don't.
fn compressed(key: &[u8]) -> bool {
    key.len() == 33 && matches!(key[0], 2 | 3)
}

/// Whether `signature` (64 bytes, r then s) is the holder of `public_key`'s (33 bytes) over `message`.
pub fn verify(public_key: &[u8], message: &[u8], signature: &[u8]) -> bool {
    if !compressed(public_key) || signature.len() != 64 {
        return false;
    }
    let Ok(key) = VerifyingKey::from_sec1_bytes(public_key) else {
        return false;
    };
    let Ok(sig) = Signature::from_slice(signature) else {
        return false;
    };
    key.verify(message, &sig).is_ok()
}

/// SHA-256.
pub fn sha256(data: &[u8]) -> [u8; 32] {
    Sha256::digest(data).into()
}

/// HMAC-SHA256 of `data` under `key`.
pub fn hmac(key: &[u8], data: &[u8]) -> [u8; 32] {
    let mut mac = <Hmac<Sha256> as Mac>::new_from_slice(key).expect("HMAC takes any key");
    mac.update(data);
    mac.finalize().into_bytes().into()
}

/// The name an install is known by: the first 16 bytes of the SHA-256 of its public key, as 32 lowercase hex digits.
pub fn id_of(public_key: &[u8]) -> String {
    hex::encode(&sha256(public_key)[..16])
}

/// HKDF-SHA256 (RFC 5869) for one 32-byte key.
pub fn hkdf(salt: &[u8], ikm: &[u8], info: &[u8]) -> [u8; 32] {
    let prk = hmac(salt, ikm);
    let mut t = info.to_vec();
    t.push(1);
    hmac(&prk, &t)
}

/// A key for one purpose made from another: HMAC-SHA256 under `key` of `ghost-net <label>` and a byte 1. The same
/// words on both ends give the same key, and none gives away another.
pub fn derive(key: &[u8], label: &str) -> [u8; 32] {
    let mut data = format!("ghost-net {label}").into_bytes();
    data.push(1);
    hmac(key, &data)
}

/// `n` random bytes from the system.
pub fn random_bytes(n: usize) -> Vec<u8> {
    let mut out = vec![0u8; n];
    rand::rngs::OsRng.fill_bytes(&mut out);
    out
}

/// `clear` sealed with `key` (32 bytes): twelve random bytes, then AES-256-GCM's output and its 16-byte tag.
/// [Error::BadKey] where the key is not 32 bytes.
pub fn seal(key: &[u8], clear: &[u8]) -> Result<Vec<u8>, Error> {
    let nonce = random_bytes(12);
    seal_with_nonce(key, &nonce, clear)
}

/// [seal] with a nonce of the caller's: for test vectors only. Never use one nonce twice under a key.
pub fn seal_with_nonce(key: &[u8], nonce: &[u8], clear: &[u8]) -> Result<Vec<u8>, Error> {
    let cipher = Aes256Gcm::new_from_slice(key).map_err(|_| Error::BadKey)?;
    let nonce: [u8; 12] = nonce
        .try_into()
        .map_err(|_| Error::Other("a nonce is 12 bytes".into()))?;
    let sealed = cipher
        .encrypt(
            &Nonce::from(nonce),
            Payload {
                msg: clear,
                aad: AAD,
            },
        )
        .map_err(|_| Error::Other("sealing failed".into()))?;
    let mut out = Vec::with_capacity(12 + sealed.len());
    out.extend_from_slice(&nonce);
    out.extend_from_slice(&sealed);
    Ok(out)
}

/// What was sealed, or `None` when `sealed` was changed, cut short or made under another key.
pub fn open(key: &[u8], sealed: &[u8]) -> Option<Vec<u8>> {
    if sealed.len() < 12 + 16 || key.len() != 32 {
        return None;
    }
    let cipher = Aes256Gcm::new_from_slice(key).ok()?;
    cipher
        .decrypt(
            &Nonce::from(<[u8; 12]>::try_from(&sealed[..12]).ok()?),
            Payload {
                msg: &sealed[12..],
                aad: AAD,
            },
        )
        .ok()
}

/// The key two installs both arrive at, as the app makes it: ECDH, then HKDF-SHA256 salted with both public keys,
/// the lower first, with info `ghost-messaging e2e v1`.
pub fn conversation_key(mine: &Keys, theirs: &[u8]) -> Result<[u8; 32], Error> {
    let shared = mine.agree(theirs)?;
    let a = mine.public();
    let salt: Vec<u8> = if a.as_slice() <= theirs {
        [a.as_slice(), theirs].concat()
    } else {
        [theirs, a.as_slice()].concat()
    };
    Ok(hkdf(&salt, &shared, b"ghost-messaging e2e v1"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn seals_and_opens() {
        let key = random_bytes(32);
        let sealed = seal(&key, b"hello").unwrap();
        assert!(matches!(seal(&key[..31], b"hello"), Err(Error::BadKey)));
        assert_eq!(open(&key, &sealed).unwrap(), b"hello");
        let mut bent = sealed.clone();
        bent[20] ^= 1;
        assert!(open(&key, &bent).is_none());
    }

    #[test]
    fn signs_and_verifies() {
        let k = Keys::generate();
        let sig = k.sign(b"words");
        assert!(verify(k.public(), b"words", &sig));
        assert!(!verify(k.public(), b"other", &sig));
        assert_eq!(k.id().len(), 32);
    }

    #[test]
    fn both_ends_agree() {
        let (a, b) = (Keys::generate(), Keys::generate());
        assert_eq!(
            conversation_key(&a, b.public()).unwrap(),
            conversation_key(&b, a.public()).unwrap()
        );
    }
}
