const SUDA_ORIGIN = "https://sdai.suda.edu.cn";
const SSO_URL = SUDA_ORIGIN + "/backend/api/user/suda_sso";
const RENEWAL_TIMEOUT = 5 * 60 * 1000;

chrome.storage.local.setAccessLevel?.({ accessLevel: "TRUSTED_CONTEXTS" });

function parseLocalURL(value) {
  const url = new URL(value);
  if (url.protocol !== "http:" || url.hostname !== "127.0.0.1" ||
      url.username || url.password || url.pathname !== "/" || url.search || url.hash) {
    throw new Error("请输入本机代理地址，例如 http://127.0.0.1:8080");
  }
  return url.origin;
}

async function sendToProxy(settings, path, token) {
  const local = parseLocalURL(settings.local);
  const response = await fetch(local + path, {
    method: token === undefined ? "GET" : "POST",
    headers: { Authorization: "Bearer " + settings.key, "Content-Type": "application/json" },
    redirect: "error",
    body: token === undefined ? undefined : JSON.stringify({ token })
  });
  const result = await response.json();
  if (!response.ok) throw new Error(result.error?.message ?? "本机代理拒绝了请求。");
  return result;
}

let handledTab;

async function handle(message, sender) {
  if (message.kind === "suda-callback") {
    const { pending } = await chrome.storage.session.get("pending");
    if (!pending || handledTab === pending.tabId || sender.tab?.id !== pending.tabId || sender.frameId !== 0 || Date.now() > pending.deadline) {
      return;
    }
    // Take the credential only from the browser's trusted navigation URL.
    const url = new URL(sender.url);
    if (url.origin !== SUDA_ORIGIN || !["/", "/chat"].includes(url.pathname)) return;
    const token = url.searchParams.get("token");
    if (!token) return;
    handledTab = pending.tabId;
    await chrome.storage.session.remove("pending");
    try {
      const { settings } = await chrome.storage.local.get("settings");
      await sendToProxy(settings, "/auth/token", token);
      await chrome.storage.session.set({note: "苏大凭证已更新。Agent 继续使用原 API Key。"});
      await chrome.action.setBadgeText({text: "OK"});
    } catch (error) {
      const note = error instanceof Error ? error.message : "凭证更新失败。";
      await chrome.storage.session.set({note});
      await chrome.action.setBadgeText({text: "!"});
    } finally {
      handledTab = undefined;
    }
    return;
  }

  if (sender.url !== chrome.runtime.getURL("popup.html")) return;
  switch (message.kind) {
    case "status": {
      const { settings } = await chrome.storage.local.get("settings");
      const { note } = await chrome.storage.session.get("note");
      return { local: settings?.local, paired: Boolean(settings), note };
    }
    case "pair": {
      const settings = { local: parseLocalURL(message.local), key: message.key.trim() };
      await sendToProxy(settings, "/auth/status");
      await chrome.storage.local.set({ settings });
      await chrome.storage.session.set({ note: "本机代理已配对。" });
      return { paired: true, note: "本机代理已配对。" };
    }
    case "renew": {
      const { settings } = await chrome.storage.local.get("settings");
      if (!settings) throw new Error("请先配对本机代理。");
      await sendToProxy(settings, "/auth/status");
      const tab = await chrome.tabs.create({ url: "about:blank" });
      await chrome.storage.session.set({
        pending: { tabId: tab.id, deadline: Date.now() + RENEWAL_TIMEOUT },
        note: "等待苏大授权回跳。"
      });
      await chrome.action.setBadgeText({ text: "" });
      await chrome.tabs.update(tab.id, { url: SSO_URL });
      return { note: "等待苏大授权回跳。" };
    }
    default:
      return;
  }
}

chrome.runtime.onMessage.addListener((message, sender, respond) => {
  handle(message, sender).then(result => respond({ result })).catch(error => {
    respond({ error: error instanceof Error ? error.message : "授权操作失败。" });
  });
  return true;
});
