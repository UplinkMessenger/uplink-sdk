package uplink

import "slices"

// refusedMost is how many are kept in all: as many packets as the relay keeps of a room, so what it hands a newcomer all
// fits.
const refusedMost = 5000

// A refusal is a deletion of message id by who had no right to it by the roster then held.
type refusal struct {
	by, id string
	signed bool
}

// refusals are the deletions of messages here refused so, kept to be judged by the next roster: a newcomer may hear a
// moderator's before the roster that names them one. Kept by who the hub says sent them. Where there are too many, the
// sender with the most here loses their oldest, so one deletion outlasts any number from a few others. (By the sender, not
// the key one is signed with: a new key costs nothing, a connection something.)
type refusals struct {
	of   map[string][]refusal // by sender, oldest first
	size int
}

// add keeps f, sent by from.
func (r *refusals) add(from string, f refusal) {
	if r.of == nil {
		r.of = map[string][]refusal{}
	}
	own := r.of[from]
	if i := slices.IndexFunc(own, func(x refusal) bool { return x.by == f.by && x.id == f.id }); i >= 0 {
		f.signed = f.signed || own[i].signed
		own = slices.Delete(own, i, i+1)
	} else {
		r.size++
	}
	r.of[from] = append(own, f)
	if r.size <= refusedMost {
		return
	}
	name := from
	for n, x := range r.of {
		if most := len(r.of[name]); len(x) > most || (len(x) == most && name != from && n < name) {
			name = n
		}
	}
	if r.of[name] = slices.Delete(r.of[name], 0, 1); len(r.of[name]) == 0 {
		delete(r.of, name)
	}
	r.size--
}

// judge asks done of each whether it is done with, and keeps the others.
func (r *refusals) judge(done func(refusal) bool) {
	r.size = 0
	for from, own := range r.of {
		own = slices.DeleteFunc(own, done)
		r.size += len(own)
		if len(own) == 0 {
			delete(r.of, from)
		} else {
			r.of[from] = own
		}
	}
}
