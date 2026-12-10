const local = document.querySelector("#local");
const key = document.querySelector("#key");
const status = document.querySelector("#status");
const renew = document.querySelector("#renew");

async function call(kind, fields = {}) {
  try {
    const {result, error} = await chrome.runtime.sendMessage({kind, ...fields});
    if (error) throw new Error(error);
    if (result?.note) status.textContent = result.note;
    return result;
  } catch (error) {
    status.textContent = error instanceof Error ? error.message : "操作失败。";
  }
}

document.querySelector("#pair").addEventListener("submit", async (event) => {
  event.preventDefault();
  const result = await call("pair", {local: local.value, key: key.value});
  key.value = "";
  if (result?.paired) renew.disabled = false;
});

renew.addEventListener("click", async () => {
  renew.disabled = true;
  await call("renew");
  renew.disabled = false;
});

call("status").then(result => {
  if (result?.local) local.value = result.local;
  renew.disabled = !result?.paired;
});
