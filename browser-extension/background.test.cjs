const assert = require("node:assert/strict");
const fs = require("node:fs");
const test = require("node:test");
const vm = require("node:vm");

test("only the tracked SUDA callback can update the local proxy", async () => {
  const local = { settings: { local: "http://127.0.0.1:8080", key: "test-management-key" } };
  const session = {};
  const requests = [];
  let listener;
  function storage(data) {
    return {
      get: async key => ({ [key]: data[key] }),
      set: async update => Object.assign(data, update),
      remove: async key => delete data[key]
    };
  }
  const popup = "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/popup.html";
  const context = {
    URL,
    fetch: async (target, options) => {
      requests.push({ target, options });
      return { ok: true, json: async () => ({ configured: true }) };
    },
    chrome: {
      storage: { session: storage(session), local: storage(local) },
      action: { setBadgeText: async () => {} },
      tabs: { create: async () => ({ id: 17 }), update: async () => {} },
      runtime: { onMessage: { addListener: value => { listener = value; } }, getURL: () => popup }
    }
  };
  vm.runInNewContext(fs.readFileSync(new URL("./background.js", `file://${__filename}`), "utf8"), context);
  const send = (kind, sender) => new Promise(resolve => listener({ kind }, sender, resolve));
  await send("renew", { url: popup });
  assert.equal(session.pending.tabId, 17);
  await send("suda-callback", { url: "https://sdai.suda.edu.cn/?token=ignored", tab: { id: 99 }, frameId: 0 });
  await send("suda-callback", { url: "https://other.example/?token=ignored", tab: { id: 17 }, frameId: 0 });
  assert.equal(requests.length, 1);
  const callback = { url: "https://sdai.suda.edu.cn/?token=su-da-test", tab: { id: 17 }, frameId: 0 };
  await send("suda-callback", callback);
  await send("suda-callback", callback);
  assert.equal(requests.length, 2);
  assert.equal(requests[1].target, "http://127.0.0.1:8080/auth/token");
  assert.deepEqual(JSON.parse(requests[1].options.body), { token: "su-da-test" });
  assert.equal(session.pending, undefined);
});
