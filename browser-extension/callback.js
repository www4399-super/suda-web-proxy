if (new URL(location.href).searchParams.has("token")) {
  // The service worker gets the URL from Chrome and verifies the pending tab.
  chrome.runtime.sendMessage({kind: "suda-callback"}).catch(() => {});
}
