// Mr. Code's way into the owner's own browser. Mr. Code speaks the browser's
// devtools language through the mrcode program; this worker answers the few
// browser-wide commands itself and passes the rest to the tab.
const host = "ae.cultureyes.mrcode";
let port = null;
let group = null;
const attached = new Set(); // tabs Mr. Code holds, by target id
const heard = new Set(); // of those, the ones Mr. Code listens to now

// call turns a callback API into a promise that fails with Chrome's error.
const call = (fn, ...args) => new Promise((resolve, reject) =>
  fn(...args, (result) => chrome.runtime.lastError ? reject(new Error(chrome.runtime.lastError.message)) : resolve(result)));

function connect() {
  if (port) return;
  port = chrome.runtime.connectNative(host);
  port.onMessage.addListener(async (message) => {
    const reply = await answer(message);
    if (reply && port) port.postMessage(reply);
  });
  // Without Mr. Code nothing stays attached; the alarm tries again.
  port.onDisconnect.addListener(() => { void chrome.runtime.lastError; port = null; release(); });
}
chrome.alarms.get("connect", (alarm) => { if (!alarm) chrome.alarms.create("connect", { periodInMinutes: 1 }); });
chrome.runtime.onStartup.addListener(connect);
chrome.alarms.onAlarm.addListener(connect);
connect();

async function answer(message) {
  if (message.method === "MrCode.bye") return void release();
  try {
    const result = message.sessionId ? await page(message) : await browser(message.method, message.params || {});
    return { id: message.id, result: result || {} };
  } catch (error) {
    return { id: message.id, error: { message: String(error.message || error) } };
  }
}

function page({ sessionId, method, params }) {
  if (!heard.has(sessionId)) throw new Error("Mr. Code is not attached to that tab");
  return call(chrome.debugger.sendCommand, { targetId: sessionId }, method, params || {});
}

async function browser(method, params) {
  switch (method) {
    case "Target.getTargets": {
      const pages = (await call(chrome.debugger.getTargets)).filter((t) => t.type === "page" && t.tabId);
      const byTab = new Map(pages.map((t) => [t.tabId, t.id]));
      const infos = [];
      for (const t of pages) {
        const tab = await call(chrome.tabs.get, t.tabId).catch(() => null);
        infos.push({ targetId: t.id, type: "page", title: t.title, url: t.url, openerId: (tab && byTab.get(tab.openerTabId)) || "" });
      }
      return { targetInfos: infos };
    }
    case "Target.createTarget": {
      const tab = await call(chrome.tabs.create, { url: params.url || "about:blank" });
      await gather(tab.id).catch(() => {}); // it works without its group too
      return { targetId: await targetOf(tab.id) };
    }
    case "Target.attachToTarget":
      if (!attached.has(params.targetId)) {
        await call(chrome.debugger.attach, { targetId: params.targetId }, "1.3");
        attached.add(params.targetId);
      }
      heard.add(params.targetId);
      return { sessionId: params.targetId };
    case "Target.detachFromTarget":
      // Mr. Code stops listening; the tab stays held, so Chrome's bar does not
      // come and go at every step.
      heard.delete(params.sessionId);
      return {};
    case "Target.closeTarget": {
      const t = (await call(chrome.debugger.getTargets)).find((t) => t.id === params.targetId);
      if (!t || !t.tabId) throw new Error("no such tab");
      await call(chrome.tabs.remove, t.tabId);
      return { success: true };
    }
  }
  throw new Error(method + " is not available in your own browser");
}

// gather puts a tab Mr. Code opened into his own group.
async function gather(tabId) {
  // The worker may have been stopped since it made the group.
  if (group === null) group = (await call(chrome.tabGroups.query, { title: "Mr. Code" }).catch(() => []))[0]?.id ?? null;
  if (group !== null) {
    try { return await call(chrome.tabs.group, { groupId: group, tabIds: tabId }); } catch { group = null; }
  }
  group = await call(chrome.tabs.group, { tabIds: tabId });
  await call(chrome.tabGroups.update, group, { title: "Mr. Code", color: "cyan" });
}

async function targetOf(tabId) {
  for (let i = 0; i < 50; i++) {
    const t = (await call(chrome.debugger.getTargets)).find((t) => t.tabId === tabId);
    if (t) return t.id;
    await new Promise((r) => setTimeout(r, 100));
  }
  throw new Error("the new tab did not appear");
}

chrome.debugger.onEvent.addListener((source, method, params) => {
  if (port && heard.has(source.targetId)) port.postMessage({ method, params, sessionId: source.targetId });
});

chrome.debugger.onDetach.addListener((source, reason) => {
  attached.delete(source.targetId);
  heard.delete(source.targetId);
  // Cancel on Chrome's bar is the owner's no.
  if (port && reason === "canceled_by_user") port.postMessage({ method: "MrCode.canceled", params: {} });
});

async function release() {
  heard.clear();
  for (const id of [...attached]) {
    attached.delete(id);
    await call(chrome.debugger.detach, { targetId: id }).catch(() => {});
  }
}
