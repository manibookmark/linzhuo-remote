import test from "node:test";
import assert from "node:assert/strict";
import { NearbyResume } from "../web/nearby-resume.js";

function fixture() {
  const calls = [], jobs = new Map(), values = new Map();
  let next = 0;
  const storage = {
    getItem: key => values.get(key), setItem: (key,value) => values.set(key,value),
    removeItem: key => values.delete(key),
  };
  const clock = {
    setTimeout(fn, delay) { jobs.set(++next, {fn,delay}); return next; },
    clearTimeout(id) { jobs.delete(id); },
  };
  const make = () => new NearbyResume(storage, id => { calls.push(id); return true; }, () => true, clock);
  const resume = make();
  const run = () => {
    assert.equal(jobs.size, 1);
    const [id, job] = jobs.entries().next().value;
    jobs.delete(id); job.fn(); return job.delay;
  };
  return {resume,make,run,calls,jobs,values};
}

const id = "a".repeat(64);
test("restores only a verified certificate and stops after bounded backoff", () => {
  const f = fixture();
  f.resume.connected(id);
  const restored = f.make();
  restored.seen([{id:"b".repeat(64),name:"same computer"}]);
  assert.equal(f.jobs.size,0);
  restored.seen([{id}]);
  assert.equal(f.run(),1200);
  restored.lost(id,409);
  assert.equal(f.run(),4000);
  restored.lost(id);
  assert.equal(f.run(),12000);
  restored.lost(id);
  restored.seen([{id}]);
  assert.deepEqual(f.calls,[id,id,id]);
  assert.equal(f.jobs.size,0);
  assert.equal(f.values.size,0);
});
test("disconnect, cancel and denial forget the peer; success resets retry count", () => {
  const f = fixture(), r = f.resume;
  r.connected(id);
  r.seen([{id}]);
  assert.equal(f.jobs.size,0);
  r.lost(id); f.run();
  r.connected(id); r.lost(id);
  assert.equal(f.run(),1200);
  r.lost(id,403);
  assert.equal(f.values.size,0);
  r.connected(id); r.lost(id,499);
  assert.equal(f.jobs.size,0);
  r.connected(id); r.lost(id); r.forget();
  assert.equal(f.jobs.size,0);
});
