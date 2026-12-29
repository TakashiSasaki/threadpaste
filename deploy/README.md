# 複数板の設定と管理 MCP

サーバーの設置が済んでいる方は、[管理 MCP の接続方法とツール一覧](../MCP.md) をご覧ください。

掲示板の配置を決める設定は、アプリのリポジトリと Web の配信ディレクトリの外に置きます。ここに載せたホスト名はすべて説明用です。実際の接続元リスト、管理トークン、投稿 DB、秘密鍵を Git に追加しないでください。

## 板の登録

専用の非公開ディレクトリを作ります。

```sh
umask 077
mkdir -p "$HOME/.config/threadpaste"
chmod 0700 "$HOME/.config/threadpaste"
```

次の例を `~/.config/threadpaste/boards.json` にモード 0600 で保存します。1 つ目は 2 つのホスト名で Web を配信し管理を有効にした板、2 つ目は管理のみの板です。

```json
{
  "admin_host": "admin.example",
  "admin_all": {
    "allow_loopback": true,
    "oauth": {
      "issuer": "https://auth.example",
      "subject": "replace-with-owner-sub",
      "jwks_socket": "/run/pocket-id.sock"
    }
  },
  "boards": [
    {
      "id": "alpha",
      "name": "一行掲示板",
      "subtitle": "きょうのメモ",
      "tagline": "ROM 歓迎",
      "mark": "一",
      "web_hosts": ["alpha.example", "mirror.example"],
      "admin": true
    },
    {
      "id": "beta",
      "name": "別館"
    }
  ]
}
```

- `id` は永続的な内部 ID です。半角小文字の英数字で始め、2 文字目からはハイフンも使えます。全体で 1～32 文字です。管理 URL に現れるため秘密の文字列やドメインは使わないでください。
- `name` は必須で 48 文字までです。`subtitle` は 48 文字、`tagline` は 100 文字、左上の `mark` は 2 文字までで、それぞれ省略できます。公開されるのは表示用の文字列です。
- `web_hosts` は同じ板を配信するホスト名の配列です。従来の文字列 `web_host` も引き続き使えます。両方あれば合わせて登録します。どちらにもホスト名がなければ、その板は Web では配信されません。
- ホスト名はポート番号・スキーム・末尾のドットなしの小文字 ASCII で指定します。ワイルドカード、同じ名前の重複、他の板または管理ホストとの重複は許可しません。
- 同一の板に複数のホスト名を割り当てても、DB、検索索引、管理状態、同時検索数の上限は共通です。リンクや投稿後の移動先は相対パスなので、別のホスト名に転送されません。各画面からのフォーム送信は同じオリジンを使います。
- 管理専用の `admin_host` に `admin_all` を設定すると、管理設定に登録した**全板**が `/mcp` の対象になります。新しい板は管理設定にも同じ ID で追加してください。DB ディレクトリを自動的に探索することはありません。
- `admin: true` は板別の `/bbs/<id>/mcp` を追加します。板別接続を有効にした板にだけ専用トークンが必要です。上の例では全板用からは両方の板を、板別接続からは `alpha` だけを操作できます。従来どおり板別接続だけを使う場合は `admin_all` を省略します。各板は Web と管理の少なくとも一方を有効にします。
- 設定は起動時に読みます。ID やホスト名の重複、管理トークンの使い回し、指定した役割で使える板がない場合は起動に失敗します。Web プロセスはトークンを読み込みません。
- ID ごとの保存先は `$XDG_STATE_HOME/threadpaste/boards/<id>/board.db` です。環境変数の既定値は `~/.local/state` です。両プロセスで実行ユーザーと保存先をそろえます。データの保存先はアプリが作成します。管理トークンを DB と一緒にコピーしないよう、設定とデータの実体が別ディレクトリにあることを確認してください。DB ごとに採番、本文、レス、画像 URL、全文検索、管理状態、再送判定が独立します。板の一覧と横断検索は全板管理 MCP からだけ使えます。

## アイコンと PWA

文字の看板を使う場合は `mark` だけで動作します。長いキャッチコピーは `tagline`、板名の下の短い表示は `subtitle` で指定します。

Web 用の板の設定で `"svg_icon": true` を指定すると、`mark` より優先して `<id>.svg` を看板とタブのアイコンに使います。Web 用の `boards.json` と同じディレクトリに、運営者が用意した正方形の SVG（64 KiB まで）を置きます。ファイルの内容はその板の各ホストの `/icon.svg` で公開されます。個人情報や外部参照を含めないでください。

さらに `"pwa_hosts": ["alpha.example"]` を設定すると、その HTTPS サイトでアプリのインストールを案内します。ここに指定できるのは同じ板の Web ホストだけです。省略したホストではマニフェストやサービスワーカーを配信しません。PWA を有効にする場合、同じ場所に次の 3 つの PNG（各 1 MiB まで）も用意します。最後の 1 枚は端末側の切り抜きに備えて余白と不透明な背景を付けます。

```sh
# 板 alpha の例。Web 設定のディレクトリで実行します。
umask 077
chmod 0600 alpha.svg
rsvg-convert -w 192 -h 192 -o alpha-192.png alpha.svg
rsvg-convert -w 512 -h 512 -o alpha-512.png alpha.svg
rsvg-convert -w 412 -h 412 --top 50 --left 50 --page-width 512 --page-height 512 \
  -b '#004c3a' -o alpha-maskable.png alpha.svg
chmod 0600 alpha-192.png alpha-512.png alpha-maskable.png
```

ファイルは Web プロセスの実行ユーザーが所有するモード 0600 の通常ファイルにします。設定・画像の変更後は Web プロセスを再起動します。管理 MCP 用のディレクトリには画像は不要です。

## 起動

```sh
# 必要なプロセスだけ起動します。以下は別々の端末で実行する例です。
cfg="$HOME/.config/threadpaste/boards.json"
mkdir -m 0700 -p "$XDG_RUNTIME_DIR/threadpaste-web" "$XDG_RUNTIME_DIR/threadpaste-admin"
"$HOME/threadpaste" -boards "$cfg" -socket "$XDG_RUNTIME_DIR/threadpaste-web/web.sock"
# 別の端末で、トークンを準備してから実行します。
"$HOME/threadpaste" -boards "$HOME/.config/threadpaste/boards.json" -mcp-socket "$XDG_RUNTIME_DIR/threadpaste-admin/mcp.sock"
```

### Web 用のリバースプロキシ

[Web 用の systemd システムユニット](threadpaste-web@.service) は `/home/<ユーザー名>` を使う Linux 向けの例です。Web と管理プロセスで別々の設定ファイルを使い、同じ板の ID と保存先を指定します。Web プロセスから管理用のトークンを読み取れないように、参照できるディレクトリを限定しています。

- 例としてユーザー `bbs` で動かす場合、実行ファイルを `/home/bbs/.local/share/threadpaste/current/threadpaste` に置きます。DB の親ディレクトリ `/home/bbs/.local/state/threadpaste/boards` と `/home/bbs/.config/threadpaste-web` をユーザー `bbs` が所有するモード 0700 のディレクトリとして用意します。
- `/home/bbs/.config/threadpaste-web/boards.json` はモード 0600 にし、公開する板の `id`、表示名等と `web_hosts` を設定します。管理側と ID をそろえます。Web 用の設定に `admin_host`、`admin_all`、`admin`、トークンファイルは不要です。管理側の設定は `~/.config/threadpaste/boards.json` のままで、こちらでは `web_hosts` を省略できます。
- ユニットを `/etc/systemd/system/` に設置し、`systemctl daemon-reload` と `systemctl enable --now threadpaste-web@bbs.service` を実行します。プロキシが別ユーザーの場合は Web ユニットのドロップインで `[Service]` の `Group=` にプロキシ用グループを指定します。ソケットはモード 0660、親ディレクトリは 0750 です。
- 設定やリリースを変更したら対象プロセスを再起動します。各ドメインの DNS を設定してから [Caddy の設定](web.caddy) を以下のように読み込みます。実際のホスト名やユーザー名はローカルの設定だけに書きます。

```caddyfile
alpha.example, mirror.example {
    import /opt/threadpaste/deploy/web.caddy /run/threadpaste-web-bbs/web.sock
}
```

この例は Caddy 2.8 の構文を使っています。2 つの HTTPS サイトに同じ板が表示されます。一方で投稿した内容は他方のサイトにも公開されます。配信経路が異なる場合も、同じ板の `web_hosts` にそれぞれの名前を指定できます。管理用のプロキシとソケットは Web 側では使いません。

Web のリバースプロキシからは設定済みの正しい `Host` をポートなしで渡してください。未登録ホストは 404 になります。Tor で使う場合も各 Onion Service と転送先の対応を別途設定します。前段で受け付けるホストを検証し、対応する値に固定してください。閲覧者が任意に指定する転送ヘッダーを板の識別に使いません。

管理用 Unix ソケットの親は 0700、ソケット自体は 0600 です。Web と管理の待受を同時に指定できません。複数板の同一プロセスは OS ユーザーとプロセスの障害を共有します。別の運営者にホスト上の権限を渡す場合は、OS ユーザーとプロセスも分けてください。

### 既存の単一板を移す

1. 書き込みを止め、旧版のプロセスを正常終了します。SQLite のオンラインバックアップ機能などで元データを保全します。稼働中の `.db` ファイルだけを複製すると WAL に残る書き込みを取りこぼします。
2. 空の保存先 `threadpaste/boards/<id>/` に、整合性の取れた旧データを `board.db` として配置します。親ディレクトリのモードは 0700、ファイルは 0600 です。状態ディレクトリや DB 自体へのリンクは避けてください。
3. 新しい構成でまず片方のプロセスを起動します。旧 DB には管理用の列と設定が追加され、初回に ID が結び付きます。古い検索索引があれば原文から再作成します。起動後にスレ数、レス数、原文と検索を確認してから残りのプロセスを起動します。

名前やホストを変更するときは ID を維持します。別の ID に結び付いた DB は開けません。設定から板を外しても DB は消えません。ID を変えるだけでは新しい空の板が作られます。移行後に旧バイナリを同じ DB で稼働させないでください。

## 管理用 HTTPS

### 全板共通の /mcp

`admin_all` で次の一方または両方を設定します。どちらも既定は無効です。

- `oauth` は [Pocket ID の API](https://pocket-id.org/docs/guides/apis) に対応します。リソースを管理 URL（例 `https://admin.example/mcp`）、権限を `threadpaste:admin`、署名方式を RS256 に設定し、利用するクライアントのみにこの権限を許可します。`issuer` は発行元の HTTPS オリジン、`subject` は管理人本人の固定の `sub` を指定します。いずれもトークンと完全一致する必要があります。署名、発行元、対象、時刻、管理人、権限を検証し、ID トークンは受け付けません。
  - `jwks_socket` は同じホストで動く信頼できる発行元の Unix ソケットです。公開鍵の取得先は発行元の `/.well-known/jwks.json` に固定しています。付属ユニットの通信は Unix ソケットに限定されます。外部の発行元を使う場合は `jwks_socket` を省略し、発行元への HTTPS 接続と名前解決ができるようユニットの `RestrictAddressFamilies` を調整します。
- `allow_loopback: true` は **Caddy にループバックから直接接続できる全プロセス** に認証なしで全操作を許可します。共有ホストや、外部の通信をループバック接続に変換するプロキシが前段にある場合は無効にしてください。Caddy が `X-Threadpaste-Peer` を TCP 接続元で上書きします。管理ソケットに直接書き込めるユーザーも信頼する必要があります。接続先は HTTPS のホスト名を維持したまま `127.0.0.1` または `::1` に解決します。

OAuth を有効にすると `/.well-known/oauth-protected-resource/mcp` と `/.well-known/oauth-protected-resource` で [MCP の認可情報](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) を公開します。ここには板の一覧や管理人の ID は含まれません。

### 板別接続を併用する場合

`admin: true` の各板に 32 バイトの独立した乱数を用意し、小文字の 16 進数 64 文字で `boards.json` と同じ場所に `<id>.token` として保存します。以下の例は既存のファイルを上書きせず、値を端末に表示しません。

```sh
python3 - <<'PY'
import os, secrets
from pathlib import Path
for board in ("alpha",):
    path = Path.home() / ".config/threadpaste" / (board + ".token")
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
    with os.fdopen(fd, "w") as f:
        f.write(secrets.token_hex(32) + "\n")
PY
```

[systemd ユーザーユニット](threadpaste-admin.service) は `~/.local/share/threadpaste/current/threadpaste` を実行します。Web 用サービスは起動しません。トークンを更新したら管理プロセスを再起動し、対応するクライアント側の秘密情報も更新します。

[全板用](admin-all.caddy) と [板別](admin.caddy) のうち、使う経路だけを管理専用の HTTPS サイトの中から読み込みます。第 1 引数に許可する接続元の `remote_ip` 行だけを含むファイル、第 2 引数に管理ソケットを、どちらも絶対パスで指定します。下のパスと UID は例です。

```caddyfile
admin.example {
    import /opt/threadpaste/deploy/admin-all.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
    import /opt/threadpaste/deploy/admin.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
}
```

接続元リストを省略せず、実際に接続を許可するアドレスだけを設定します。ローカル試験用の例は `remote_ip 127.0.0.1 ::1` です。プロキシは接続元と `Origin` を検査し、管理リクエストをアクセスログから除外します。別のゲートウェイを前段に置くと接続元が変わるため、その構成で許可範囲を確認してください。クエリやパスに認証情報は含めません。

## 管理 MCP の案内ページ

全板用の `/mcp` を OAuth で運用する場合は、同じ管理ホストの `/` に[案内ページ](../landing/index.html)を公開できます。公開するファイルは [landing/](../landing/) の 4 点です。掲示板の画面を配信する `web/` や管理設定とは別の場所に配置します。例は架空のデータで動き、管理 MCP を呼び出しません。

検証済みのコミットから `landing/` と [landing.caddy](landing.caddy) を取り出し、管理ホストの既存の制限を保ったまま、最後の `handle` の前に案内ページ用の `import` を追加してください。以下は全板用だけを有効にした例です。板別の管理経路も使っている場合は、その `import` も残します。

```caddyfile
admin.example {
    import /opt/threadpaste/deploy/admin-all.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
    import /opt/threadpaste-site/current/deploy/landing.caddy /opt/threadpaste-site/current/landing
    handle {
        respond 404
    }
}
```

ページは表示中のホスト名から接続先を組み立てます。JavaScript が無効な場合は相対パスを表示します。案内用の GET と HEAD に限り検索エンジンへの掲載を許可します。自動照合方式の [Caddy Directory](https://github.com/TakashiSasaki/caddy-directory) では、静的ファイル用の `X-Caddy-Directory-MCP: restricted` と HTML の公開マーカーにより、案内ページと `/mcp` を「接続制限」付きで検出できます。掲載を望まない場合は HTML の `caddy-directory` を `private` に変更してから配布してください。

Python の Playwright と Chromium がある環境で、リポジトリ直下から `python3 -IB tests/landing.py` を実行すると、外部サイトにアクセスせずに表示とコピー操作を確認できます。Chromium の実行ファイルを指定する場合は環境変数 `CHROMIUM` を使います。

## エージェントから使う

上の例では `https://admin.example/mcp` に接続して `list_boards` で板 ID と名前を確認します。板 `alpha` 専用の `https://admin.example/bbs/alpha/mcp` も併用できます。

[管理 MCP の使い方](../MCP.md) に、クライアントの認証設定、全板用 10 ツールと板別 8 ツールの引数と結果、通信が途切れた場合の再送方法、接続エラーの確認手順をまとめています。
