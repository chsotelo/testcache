// Follows which keys of a trackJson file a test reads.
const { state } = require('./worker-state.cjs');

// JSON files listed in trackJson: file -> the reads made of it. wrapper.config.mjs serves each
// of them through this function, so a test depends on the keys it saw and not on the file.
const JSON_READ_LIMIT = 1000;
const JSON_WHOLE = '*';

function noteJsonRead(file, op, keys) {
  const reads = state.active?.jsonReads.get(file);
  if (!reads || reads.has(JSON_WHOLE)) {
    return;
  }
  reads.add(op + JSON.stringify(keys));
  if (reads.size > JSON_READ_LIMIT) {
    reads.clear();
    reads.add(JSON_WHOLE);
  }
}

// Every way to look at an object goes through one of these traps. A missing key is noted
// too: the test saw that it was not there. Children are replaced by their proxies inside
// the parent, so identity is stable and a frozen object still answers with its own values.
function followJson(file, value, keys) {
  if (value === null || typeof value !== 'object') {
    return value;
  }
  for (const key of Object.keys(value)) {
    value[key] = followJson(file, value[key], [...keys, key]);
  }
  const noteKey = (key) => {
    if (typeof key === 'string') {
      noteJsonRead(file, 'g', [...keys, key]);
    }
  };
  return new Proxy(value, {
    get(target, key, receiver) {
      noteKey(key);
      return Reflect.get(target, key, receiver);
    },
    has(target, key) {
      noteKey(key);
      return Reflect.has(target, key);
    },
    getOwnPropertyDescriptor(target, key) {
      noteKey(key);
      return Reflect.getOwnPropertyDescriptor(target, key);
    },
    ownKeys(target) {
      noteJsonRead(file, 'k', keys);
      return Reflect.ownKeys(target);
    },
  });
}

globalThis[Symbol.for('testcache.followJson')] = (file, value) => {
  if (!state.active) {
    return value;
  }
  if (!state.active.jsonReads.has(file)) {
    state.active.jsonReads.set(file, new Set());
  }
  return followJson(file, value, []);
};
