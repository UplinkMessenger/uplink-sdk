/** A listener list: `on` answers the function that takes the listener off. */
export class Emitter<T> {
  #listeners = new Set<(e: T) => void>();

  /** Calls `fn` with everything said from now on. Answers the function that stops it. */
  on(fn: (e: T) => void): () => void {
    this.#listeners.add(fn);
    return () => this.#listeners.delete(fn);
  }

  emit(e: T): void {
    for (const fn of [...this.#listeners]) {
      try {
        fn(e);
      } catch (err) {
        queueMicrotask(() => {
          throw err;
        });
      }
    }
  }

  /** The first thing said from now on that `pick` answers something for; rejects after `ms`. */
  next<R>(pick: (e: T) => R | undefined, ms = 10_000): Promise<R> {
    return new Promise<R>((resolve, reject) => {
      const timer = setTimeout(() => {
        off();
        reject(new Error('no answer in time'));
      }, ms);
      const off = this.on((e) => {
        let r: R | undefined;
        try {
          r = pick(e);
        } catch (err) {
          clearTimeout(timer);
          off();
          reject(err);
          return;
        }
        if (r !== undefined) {
          clearTimeout(timer);
          off();
          resolve(r);
        }
      });
    });
  }
}
