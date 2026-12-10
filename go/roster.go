package uplink

import (
	"encoding/hex"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// A space's roles, signed by its owner or an admin (lib/voice/roles.dart, core/src/roster.rs): who may write,
// moderate, remove and ban. Every device enforces what the roster says of what it hears, since the relay checks none
// of it; a roster is believed only where its signature checks out and its signer may manage the space.

// Perm is what a role lets someone do. Its string is its word on the wire.
type Perm string

const (
	PermSpeak          Perm = "speak"
	PermVideo          Perm = "video"
	PermChat           Perm = "chat"
	PermInvite         Perm = "invite"
	PermMuteOthers     Perm = "muteOthers"
	PermRemoveMembers  Perm = "removeMembers"
	PermBan            Perm = "ban"
	PermManageMessages Perm = "manageMessages"
	PermUploadFiles    Perm = "uploadFiles"
	PermManageFiles    Perm = "manageFiles"
	// PermComment writes under a post, in its thread, without starting one: a feed where leaders post and everyone
	// comments. Send messages (PermChat) covers it, so a role with chat need not name it; new permissions go at the end.
	PermComment Perm = "comment"
)

// Perms are every permission, in the app's order: the order a role's list is written in.
var Perms = []Perm{PermSpeak, PermVideo, PermChat, PermInvite, PermMuteOthers, PermRemoveMembers, PermBan,
	PermManageMessages, PermUploadFiles, PermManageFiles, PermComment}

func isPerm(s string) bool { return slices.Contains(Perms, Perm(s)) }

// PermsOf answers the permissions a space of kind has.
func PermsOf(kind SpaceKind) []Perm {
	var out []Perm
	for _, p := range Perms {
		if kind == KindFiles || (p != PermUploadFiles && p != PermManageFiles) {
			out = append(out, p)
		}
	}
	return out
}

// The built-in roles' ids.
const (
	RoleAdmin     = "admin"
	RoleModerator = "moderator"
	RoleMember    = "member"
)

// Role is a role.
type Role struct {
	ID    string
	Name  string
	Perms map[Perm]bool
	// Extra holds permissions from a newer build, kept as they came.
	Extra []string
	// Rank: higher outranks lower.
	Rank int64
	// Color is "#rrggbb", or "".
	Color string
	// Rest is anything else a newer build wrote, kept so its signature still checks out.
	Rest Obj
}

func newRole(id, name string, rank int64, perms ...Perm) Role {
	r := Role{ID: id, Name: name, Rank: rank, Perms: map[Perm]bool{}}
	for _, p := range perms {
		r.Perms[p] = true
	}
	return r
}

// DefaultRoles answers Admin, Moderator and Member, as a new space of kind has them.
func DefaultRoles(kind SpaceKind) []Role {
	moderator := []Perm{PermSpeak, PermVideo, PermChat, PermInvite, PermMuteOthers, PermRemoveMembers, PermManageMessages}
	member := []Perm{PermSpeak, PermVideo, PermChat, PermInvite}
	if kind == KindFiles {
		moderator = append(moderator, PermUploadFiles, PermManageFiles)
		member = append(member, PermUploadFiles)
	}
	return []Role{
		// Send messages covers comment, so the admins' role doesn't name it: a new space's roster reads as it did.
		newRole(RoleAdmin, "Admin", 30, slices.DeleteFunc(PermsOf(kind), func(p Perm) bool { return p == PermComment })...),
		newRole(RoleModerator, "Moderator", 20, moderator...),
		newRole(RoleMember, "Member", 10, member...),
	}
}

// Can answers whether the role lets one do p.
func (r Role) Can(p Perm) bool { return r.Perms[p] }

// JSON answers the role as written into a roster: unknown fields first, then id, name, permissions in the app's
// order, rank, colour.
func (r Role) JSON() Obj {
	var o Obj
	for _, f := range r.Rest {
		switch f.Key {
		case "id", "n", "p", "r", "c":
			continue
		}
		if f.Value != nil {
			o = append(o, f)
		}
	}
	p := []string{}
	for _, x := range Perms {
		if r.Perms[x] {
			p = append(p, string(x))
		}
	}
	p = append(p, r.Extra...)
	o = append(o, Field{"id", r.ID}, Field{"n", r.Name}, Field{"p", p}, Field{"r", r.Rank})
	if r.Color != "" {
		o = append(o, Field{"c", r.Color})
	}
	return o
}

var colorPattern = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// RoleFromJSON reads a role from a roster's JSON ([ParseJSON]); false where a field it needs is missing.
func RoleFromJSON(j any) (Role, bool) {
	o, ok := j.(Obj)
	if !ok {
		return Role{}, false
	}
	id, ok1 := o.Str("id")
	name, ok2 := o.Str("n")
	rank, ok3 := o.Int("r")
	ps, ok4 := o.Get("p").([]any)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return Role{}, false
	}
	r := Role{ID: id, Name: name, Rank: rank, Perms: map[Perm]bool{}}
	for _, p := range ps {
		s, isStr := p.(string)
		if !isStr {
			s = string(JSON(p))
		}
		if isPerm(s) {
			r.Perms[Perm(s)] = true
		} else {
			r.Extra = append(r.Extra, s)
		}
	}
	if c, ok := o.Str("c"); ok && colorPattern.MatchString(c) {
		r.Color = strings.ToLower(c)
	}
	for _, f := range o {
		switch f.Key {
		case "id", "n", "p", "r", "c":
		default:
			r.Rest = append(r.Rest, f)
		}
	}
	return r, true
}

func (r Role) clone() Role {
	c := r
	c.Perms = map[Perm]bool{}
	for k, v := range r.Perms {
		c.Perms[k] = v
	}
	c.Extra = slices.Clone(r.Extra)
	c.Rest = slices.Clone(r.Rest)
	return c
}

// Roster is a space's roster: its roles, who holds which, who is banned or muted, and the signature that makes it
// believed.
type Roster struct {
	// Owner is the owner's public key (33 bytes as hex); empty for a space with no owner.
	Owner string
	// Version: only a higher one replaces one held.
	Version int64
	Roles   []Role
	// Assigned maps a name to its role's id.
	Assigned map[string]string
	// AdminGrants maps a name to the owner's signature naming them admin (128 hex).
	AdminGrants map[string]string
	Banned      map[string]bool
	Muted       map[string]bool
	// Newcomer is the role of anyone not assigned one.
	Newcomer string
	// By, ByKey and Sig are who signed it, their public key and the signature; "" where unsigned.
	By, ByKey, Sig string
}

// FirstRoster answers a new space's roster: the default roles, nobody assigned.
func FirstRoster(owner string, kind SpaceKind) *Roster {
	return &Roster{Owner: owner, Roles: DefaultRoles(kind), Assigned: map[string]string{},
		AdminGrants: map[string]string{}, Banned: map[string]bool{}, Muted: map[string]bool{}, Newcomer: RoleMember}
}

func (r *Roster) ownerID() string {
	k, err := hex.DecodeString(r.Owner)
	if err != nil {
		return ""
	}
	return IDOf(k)
}

// HasOwner answers whether the space has an owner.
func (r *Roster) HasOwner() bool { return r.Owner != "" }

// IsOwner answers whether id is the space's owner.
func (r *Roster) IsOwner(id string) bool { return r.HasOwner() && id == r.ownerID() }

func (r *Roster) roles() []Role {
	if len(r.Roles) == 0 {
		return DefaultRoles(KindVoice)
	}
	return r.Roles
}

// RoleByID answers the role with id, and whether there is one.
func (r *Roster) RoleByID(id string) (Role, bool) {
	for _, x := range r.roles() {
		if x.ID == id {
			return x, true
		}
	}
	return Role{}, false
}

// GrantMessage answers the message an owner signs to name id an admin.
func GrantMessage(owner, id string) []byte { return []byte("ghost-hangout admin|" + owner + "|" + id) }

func (r *Roster) granted(id string) bool {
	g, ok := r.AdminGrants[id]
	if !ok || !r.HasOwner() {
		return false
	}
	owner, err1 := hex.DecodeString(r.Owner)
	sig, err2 := hex.DecodeString(g)
	return err1 == nil && err2 == nil && Verify(owner, GrantMessage(r.Owner, id), sig)
}

// RoleOf answers the role id holds.
func (r *Roster) RoleOf(id string) Role {
	defaults := DefaultRoles(KindVoice)
	if r.IsOwner(id) {
		if a, ok := r.RoleByID(RoleAdmin); ok {
			return a
		}
		return defaults[0]
	}
	named, ok := r.Assigned[id]
	if !ok {
		named = r.Newcomer
	}
	if named == RoleAdmin && !r.granted(id) {
		if r.Newcomer == RoleAdmin {
			named = RoleMember
		} else {
			named = r.Newcomer
		}
	}
	if x, ok := r.RoleByID(named); ok {
		return x
	}
	if x, ok := r.RoleByID(RoleMember); ok {
		return x
	}
	return defaults[2]
}

// Can answers whether id may do p.
func (r *Roster) Can(id string, p Perm) bool {
	if r.IsOwner(id) {
		return true
	}
	if r.Banned[id] {
		return false
	}
	if p == PermSpeak && r.Muted[id] {
		return false
	}
	perms := DefaultRoles(KindVoice)[2].Perms
	if r.HasOwner() {
		perms = r.RoleOf(id).Perms
	}
	// Whoever may send messages may comment.
	return perms[p] || (p == PermComment && perms[PermChat])
}

// PermToWrite answers what writing takes: PermComment in a thread, PermChat anywhere else.
func PermToWrite(inThread bool) Perm {
	if inThread {
		return PermComment
	}
	return PermChat
}

// CanManage answers whether id may change the roster.
func (r *Roster) CanManage(id string) bool {
	return r.IsOwner(id) || (r.HasOwner() && r.RoleOf(id).ID == RoleAdmin)
}

// Outranks answers whether actor is above target.
func (r *Roster) Outranks(actor, target string) bool {
	if actor == target || r.IsOwner(target) {
		return false
	}
	if r.IsOwner(actor) {
		return true
	}
	return r.RoleOf(actor).Rank > r.RoleOf(target).Rank
}

func sortedKeys(m map[string]bool) []string {
	out := []string{}
	for k, v := range m {
		if v {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (r *Roster) body() Obj {
	roles := []Obj{}
	for _, x := range r.Roles {
		roles = append(roles, x.JSON())
	}
	nz := func(m map[string]string) map[string]string {
		if m == nil {
			return map[string]string{}
		}
		return m
	}
	return Obj{{"o", r.Owner}, {"v", r.Version}, {"roles", roles}, {"a", nz(r.Assigned)}, {"g", nz(r.AdminGrants)},
		{"b", sortedKeys(r.Banned)}, {"m", sortedKeys(r.Muted)}, {"n", r.Newcomer}}
}

// SignedBytes answers what is signed: "ghost-hangout roster|" and the roster as JSON, its signer in it.
func (r *Roster) SignedBytes() []byte {
	b := append(r.body(), Field{"by", orNil(r.By)}, Field{"k", orNil(r.ByKey)})
	return append([]byte("ghost-hangout roster|"), JSON(b)...)
}

// JSON answers the roster as said in a space's chat.
func (r *Roster) JSON() Obj {
	return append(r.body(), Field{"by", orNil(r.By)}, Field{"k", orNil(r.ByKey)}, Field{"s", orNil(r.Sig)})
}

// RosterFromJSON reads a roster ([ParseJSON]); nil where it isn't one.
func RosterFromJSON(j any) *Roster {
	o, ok := j.(Obj)
	if !ok {
		return nil
	}
	owner, ok1 := o.Str("o")
	version, ok2 := o.Int("v")
	if !ok1 || !ok2 {
		return nil
	}
	str := func(v any) string {
		if s, ok := v.(string); ok {
			return s
		}
		return string(JSON(v))
	}
	strs := func(v any) map[string]string {
		m := map[string]string{}
		if x, ok := v.(Obj); ok {
			for _, f := range x {
				m[f.Key] = str(f.Value)
			}
		}
		return m
	}
	set := func(v any) map[string]bool {
		m := map[string]bool{}
		if a, ok := v.([]any); ok {
			for _, x := range a {
				m[str(x)] = true
			}
		}
		return m
	}
	opt := func(k string) string { s, _ := o.Str(k); return s }
	r := &Roster{Owner: owner, Version: version, Assigned: strs(o.Get("a")), AdminGrants: strs(o.Get("g")),
		Banned: set(o.Get("b")), Muted: set(o.Get("m")), Newcomer: RoleMember, By: opt("by"), ByKey: opt("k"), Sig: opt("s")}
	if n, ok := o.Str("n"); ok {
		r.Newcomer = n
	}
	if roles, ok := o.Get("roles").([]any); ok {
		for _, x := range roles {
			if role, ok := RoleFromJSON(x); ok {
				r.Roles = append(r.Roles, role)
			}
		}
	}
	return r
}

// TrustedFor answers whether this roster is to be believed for a space owned by owner.
func (r *Roster) TrustedFor(owner string) bool {
	if owner == "" || r.Owner != owner || r.By == "" || r.ByKey == "" || r.Sig == "" {
		return false
	}
	k, err1 := hex.DecodeString(r.ByKey)
	s, err2 := hex.DecodeString(r.Sig)
	if err1 != nil || err2 != nil || IDOf(k) != r.By || !Verify(k, r.SignedBytes(), s) || !r.CanManage(r.By) {
		return false
	}
	for id, role := range r.Assigned {
		if role == RoleAdmin && !r.granted(id) {
			return false
		}
	}
	oid := r.ownerID()
	if r.Banned[oid] || r.Muted[oid] {
		return false
	}
	_, hasAdmin := r.RoleByID(RoleAdmin)
	_, hasNewcomer := r.RoleByID(r.Newcomer)
	return hasAdmin && hasNewcomer && r.Newcomer != RoleAdmin
}

// Clone answers a copy that shares nothing with r.
func (r *Roster) Clone() *Roster {
	c := *r
	c.Roles = nil
	for _, x := range r.Roles {
		c.Roles = append(c.Roles, x.clone())
	}
	c.Assigned, c.AdminGrants = cloneMap(r.Assigned), cloneMap(r.AdminGrants)
	c.Banned, c.Muted = cloneMap(r.Banned), cloneMap(r.Muted)
	return &c
}

func cloneMap[V any](m map[string]V) map[string]V {
	out := make(map[string]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Next answers the next version, unsigned: change what you like, then [Roster.SignedBy].
func (r *Roster) Next() *Roster {
	n := r.Clone()
	n.Version++
	n.By, n.ByKey, n.Sig = "", "", ""
	return n
}

// SignedBy answers this roster signed by keys.
func (r *Roster) SignedBy(keys *Keys) *Roster {
	s := r.Clone()
	s.By, s.ByKey, s.Sig = keys.ID(), keys.PublicHex(), ""
	s.Sig = hex.EncodeToString(keys.Sign(s.SignedBytes()))
	return s
}

// GrantAdmin names id an admin: only the owner can.
func (r *Roster) GrantAdmin(owner *Keys, id string) {
	if r.AdminGrants == nil {
		r.AdminGrants = map[string]string{}
	}
	if r.Assigned == nil {
		r.Assigned = map[string]string{}
	}
	r.AdminGrants[id] = hex.EncodeToString(owner.Sign(GrantMessage(r.Owner, id)))
	r.Assigned[id] = RoleAdmin
}
