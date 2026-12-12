/** How many are kept in all: as many packets as the relay keeps of a room, so what it hands a newcomer all fits. */
export const REFUSED_MOST = 5000;

/**
 * Deletions of messages here by who had no right to them by the roster held, kept to be judged by the next: a newcomer
 * may hear a moderator's before the roster that names them one. Kept by who the hub says sent them. Where there are too
 * many, the sender with the most here loses their oldest, so one deletion outlasts any number from a few others. (By the
 * sender, not the key one is signed with: a new key costs nothing, a connection something.)
 */
export class Refused {
  /** By sender, oldest first: `<writer> <id>`, to whether signed. */
  #of = new Map<string, Map<string, boolean>>();
  #size = 0;

  get size(): number {
    return this.#size;
  }

  /** Keeps the deletion of `id` by `by`, sent by `from`. */
  add(from: string, by: string, id: string, signed: boolean): void {
    let own = this.#of.get(from);
    if (!own) this.#of.set(from, (own = new Map()));
    const key = `${by} ${id}`;
    const was = own.get(key);
    if (was !== undefined) own.delete(key);
    else this.#size++;
    own.set(key, signed || was === true);
    if (this.#size <= REFUSED_MOST) return;
    let [most, name] = [own, from];
    for (const [n, x] of this.#of) if (x.size > most.size || (x.size === most.size && name !== from && n < name)) [most, name] = [x, n];
    most.delete(most.keys().next().value!);
    this.#size--;
    if (most.size === 0) this.#of.delete(name);
  }

  /** Asks `done` of each whether it is done with, and keeps the others. */
  judge(done: (by: string, id: string, signed: boolean) => boolean): void {
    for (const [from, own] of this.#of) {
      for (const [key, signed] of own) {
        const at = key.indexOf(' ');
        if (!done(key.slice(0, at), key.slice(at + 1), signed)) continue;
        own.delete(key);
        this.#size--;
      }
      if (own.size === 0) this.#of.delete(from);
    }
  }
}
