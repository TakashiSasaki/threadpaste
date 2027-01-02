// The board appends its public MCP tool definitions to this function at startup.
((tools) => {
  "use strict";
  if (!window.isSecureContext || window.top !== window) return;
  // WebMCP draft, Chromium, and earlier preview builds, in that order.
  const manager = [window.toolManager, document.modelContext, navigator.modelContext]
    .find(api => typeof api?.registerTool === "function");
  if (!manager) return;

  let sequence = 0;
  const failure = (error, retryAfter) => ({
    isError: true, error, ...(retryAfter ? {retry_after_seconds: retryAfter} : {})
  });
  async function call(name, args, signal) {
    const id = ++sequence;
    try {
      const response = await fetch("/mcp", {
        method: "POST", mode: "same-origin", credentials: "omit", redirect: "error",
        cache: "no-store", referrerPolicy: "no-referrer", signal,
        headers: {
          "Content-Type": "application/json", Accept: "application/json, text/event-stream",
          "MCP-Protocol-Version": "2025-11-25"
        },
        body: JSON.stringify({jsonrpc: "2.0", id, method: "tools/call", params: {name, arguments: args}})
      });
      if (response.status === 429) {
        return failure("アクセスが集中しています。少し待ってから再試行してください。",
          Number(response.headers.get("Retry-After")) || 1);
      }
      if (!response.ok) return failure("掲示板へのリクエストを確認してください。HTTP " + response.status);
      const packet = await response.json();
      if (packet.id !== id || packet.jsonrpc !== "2.0") return failure("応答を確認できません。");
      if (packet.error) return failure(packet.error.message);
      const result = packet.result;
      if (result.isError) return failure(result.content?.[0]?.text || "実行できませんでした。");
      return result.structuredContent;
    } catch (error) {
      if (signal?.aborted) throw error;
      // A lost response does not imply that a publication failed.
      return failure("結果を確認できません。投稿の再送には同じ request_id を使ってください。");
    }
  }

  const errorSchema = {
    type: "object", required: ["isError", "error"], additionalProperties: false,
    properties: {isError: {const: true}, error: {type: "string"}, retry_after_seconds: {type: "integer"}}
  };
  const ready = Promise.allSettled(tools.map(async tool => {
    const {name, description, inputSchema} = tool;
    const read = tool.annotations.readOnlyHint;
    const outputSchema = {anyOf: [tool.outputSchema, errorSchema]};
    const execute = (args = {}, {signal} = {}) => call(name, args, signal);
    if (manager === window.toolManager) {
      await manager.registerTool({
        name, execute,
        naturalLanguageProperties: {
          description, inputSchema, outputSchema,
          annotations: {
            effectHint: read ? "none" : "consequential",
            outputTrustHint: "untrusted", audienceHint: "user"
          }
        }
      });
    } else {
      await manager.registerTool({
        name, description, inputSchema, outputSchema, execute,
        annotations: {readOnlyHint: read, consequentialHint: !read, untrustedContentHint: true}
      });
    }
  }));
  manager.waitForToolsUntil?.(ready);
})
