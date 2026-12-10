const form = document.querySelector("#authorization");
const status = document.querySelector("#status");
const token = document.querySelector("#token");
const key = document.querySelector("#key");

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  const button = form.querySelector("button");
  button.disabled = true;
  status.textContent = "正在向苏大验证凭证…";
  try {
    const response = await fetch("/auth/token", {
      method: "POST",
      headers: { Authorization: "Bearer " + key.value.trim(), "Content-Type": "application/json" },
      body: JSON.stringify({ token: token.value.trim() }),
      redirect: "error"
    });
    const result = await response.json();
    status.textContent = response.ok ? "凭证已更新，Agent 可继续使用原 API Key。" : (result.error?.message ?? "凭证更新失败");
  } catch {
    status.textContent = "无法连接本机反代。";
  } finally {
    token.value = "";
    key.value = "";
    button.disabled = false;
  }
});
