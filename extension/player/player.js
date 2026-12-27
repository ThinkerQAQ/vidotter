import "./videojs.bundle.js";

const params = new URLSearchParams(location.search);
const tabId = Number(params.get("tabId"));
const resourceId = params.get("resourceId") || "";
const mount = document.getElementById("playerMount");
const status = document.getElementById("playerStatus");
const error = document.getElementById("playerError");
const name = document.getElementById("mediaName");
const type = document.getElementById("mediaType");
let activeSessionId = "";

window.addEventListener("pagehide", () => {
  if (activeSessionId) {
    chrome.runtime.sendMessage({ action: "media.preview.close", sessionId: activeSessionId }, () => {
      void chrome.runtime.lastError;
    });
  }
});

function setStatus(message) {
  status.textContent = message || "";
  status.hidden = !message;
}
function showError(message) {
  setStatus("");
  error.textContent = message;
  error.hidden = false;
}
function requestMedia() {
  return new Promise((resolve, reject) => {
    chrome.runtime.sendMessage({ action: "media.preview.get", tabId, resourceId }, response => {
      const lastError = chrome.runtime.lastError;
      if (lastError) return reject(new Error(lastError.message));
      if (!response || !response.ok) {
        return reject(new Error(response && response.error || "读取媒体资源失败"));
      }
      resolve(response);
    });
  });
}
function createMedia(resource) {
  const player = document.createElement("video-player");
  player.setAttribute("default-playback-rates", "0.5 0.75 1 1.25 1.5 1.75 2");
  const skin = document.createElement("video-skin");
  const media = document.createElement(resource.kind === "hls" ? "hlsjs-video" : "video");
  media.setAttribute("playsinline", "");
  media.setAttribute("preload", "metadata");
  // All media is served by the local Bridge. Upstream cookies stay inside
  // the Bridge and must never be sent by the browser to the preview endpoint.
  media.setAttribute("crossorigin", "anonymous");
  media.addEventListener("loadedmetadata", () => setStatus(""));
  media.addEventListener("canplay", () => setStatus(""));
  media.addEventListener("waiting", () => setStatus("正在缓冲…"));
  media.addEventListener("playing", () => setStatus(""));
  media.addEventListener("error", () => {
    const code = media.error && media.error.code;
    const detail = code === 2 ? "网络请求失败。" :
      code === 3 ? "视频解码失败。" :
        code === 4 ? "浏览器不支持此媒体格式或媒体地址。" : "媒体播放失败。";
    const nativeMessage = media.error && media.error.message;
    showError(detail + (nativeMessage ? "（" + nativeMessage + "）" : "") +
      " 如果原网页仍能播放，请返回原网页重新播放后再试。");
  });
  skin.appendChild(media);
  player.appendChild(skin);
  mount.replaceChildren(player);
  if (resource.kind === "hls") {
    media.source = {
      src: resource.url,
      preferPlayback: "mse",
      engine: { hlsJs: { enableWorker: false } }
    };
  } else {
    media.src = resource.url;
    media.load();
  }

  const playback = media.play();
  if (playback && typeof playback.catch === "function") {
    playback.catch(() => setStatus("点击播放器中的播放按钮开始播放"));
  }
}
async function init() {
  document.getElementById("closePlayer").addEventListener("click", event => {
    event.preventDefault();
    chrome.tabs.getCurrent(tab => {
      if (tab && Number.isInteger(tab.id)) chrome.tabs.remove(tab.id);
      else window.history.back();
    });
  });
  if (!Number.isInteger(tabId) || tabId < 0 || !resourceId) {
    showError("预览参数无效，请返回检测结果重新打开。");
    return;
  }
  try {
    const resource = await requestMedia();
    activeSessionId = resource.sessionId || "";
    name.textContent = resource.name || "媒体资源";
    type.textContent = resource.kind === "hls" ? "HLS" : "MP4";
    createMedia(resource);
    setStatus("");
  } catch (cause) {
    showError(cause.message || "读取媒体资源失败。请返回原网页重新播放后再试。");
  }
}
init();
