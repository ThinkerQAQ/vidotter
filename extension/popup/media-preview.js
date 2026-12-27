(function (root) {
  "use strict";
  function canPreview(resource) {
    return Boolean(resource && ["hls", "mp4"].includes(resource.kind) &&
      typeof resource.id === "string" && Number.isInteger(resource.tabId));
  }
  async function open(resource, api) {
    if (!canPreview(resource)) throw new Error("该媒体类型暂不支持预览");
    return api.send("media.preview.open", { tabId: resource.tabId, resourceId: resource.id });
  }
  root.VidOtterMediaPreview = { canPreview, open };
  if (typeof module !== "undefined" && module.exports) module.exports = { canPreview, open };
})(globalThis);
