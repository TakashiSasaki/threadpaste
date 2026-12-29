"use strict";
// Never cache posts or searches. Leave all submissions and image loads alone.
self.addEventListener("fetch", event => {
  const request = event.request;
  if (request.mode !== "navigate" || request.method !== "GET" ||
      new URL(request.url).origin !== self.location.origin) return;
  event.respondWith(fetch(request).catch(() => new Response(
    '<!doctype html><html lang="ja"><meta charset="utf-8">' +
    '<meta name="viewport" content="width=device-width,initial-scale=1">' +
    '<title>オフライン</title><h1>オフラインです</h1>' +
    '<p>掲示板を読むにはネット接続が必要です。接続後に再読み込みしてください。</p>' +
    '<a href="/">投稿一覧に戻る</a></html>',
    {status: 503, headers: {"Content-Type":"text/html; charset=utf-8",
      "Cache-Control":"no-store", "Content-Security-Policy":"default-src \'none\'; base-uri \'none\'; frame-ancestors \'none\'"}})));
});
