"use strict";
const assert = require("node:assert/strict");
const preview = require("../popup/media-preview.js");
assert.equal(preview.canPreview({ id: "abc", tabId: 1, kind: "mp4" }), true);
assert.equal(preview.canPreview({ id: "abc", tabId: 1, kind: "hls" }), true);
assert.equal(preview.canPreview({ id: "abc", tabId: 1, kind: "dash" }), false);
assert.equal(preview.canPreview({ id: "abc", tabId: 1, kind: "media-track" }), false);
assert.equal(preview.canPreview({ id: "abc", kind: "mp4" }), false);
(async () => {
  let request;
  await preview.open({ id: "resource-1", tabId: 7, kind: "hls" }, {
    async send(action, payload) {
      request = { action, payload };
      return { ok: true };
    }
  });
  assert.deepEqual(request, {
    action: "media.preview.open",
    payload: { tabId: 7, resourceId: "resource-1" }
  });
  await assert.rejects(() => preview.open({ id: "x", tabId: 1, kind: "dash" }, {
    async send() { throw new Error("should not send"); }
  }), /暂不支持预览/);
  console.log("media preview tests passed");
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
