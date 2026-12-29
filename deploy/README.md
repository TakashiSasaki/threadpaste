# 複数板の設定と管理 MCP

サーバーの設置が済んでいる方は、[管理 MCP の接続方法とツール一覧](../MCP.md) をご覧ください。

掲示板の配置を決める設定は、アプリのリポジトリと Web の配信ディレクトリの外に置きます。ここに載せたホスト名はすべて説明用です。実際の接続元リスト、管理トークン、投稿 DB、秘密鍵を Git に追加しないでください。

1. 手元の 1 板は [ビルドと起動](../README.md#ローカルで試す) だけで試せます。
2. 新規のサーバーには [Web と管理 MCP を分離して設置する例](#web-と管理-mcp-を分離して設置する) を使えます。管理は全板共通の OAuth のみが初期設定です。板別トークンは必要ありません。
3. 通常の HTTPS と同じ板を別経路でも配信する場合は [Onion Service の例](#onion-service-で同じ板を配信する) を参照してください。
4. [結合テスト](../README.md#任意の結合テスト) の `tests/deployment.py` で、公開や DNS 設定の前に配布例を試せます。
5. MCP クライアントやトンネルからプロセスを起動する場合は [stdio と Secure MCP Tunnel](#stdio-と-secure-mcp-tunnel) を使えます。

## 板の登録

専用の非公開ディレクトリを作ります。

```sh
umask 077
mkdir -p "$HOME/.config/threadpaste"
chmod 0700 "$HOME/.config/threadpaste"
```

以下は手動起動で両プロセスに同じ設定を渡す例です。`~/.config/threadpaste/boards.json` にモード 0600 で保存します。1 つ目は 2 つのホスト名で Web を配信し管理を有効にした板、2 つ目は管理のみの板です。この例では管理プロセスを起動する前に [板別トークン](#板別接続を併用する場合) と [OAuth](#管理用-https) の準備が必要です。この例のままではローカル接続にも認証が必要です。`allow_loopback` の省略時も同じです。

```json
{
  "admin_host": "admin.example",
  "admin_all": {
    "allow_loopback": false,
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

試すときは付属の [SVG](../landing/favicon.svg) を `alpha.svg` にコピーできます。以下の変換には `rsvg-convert`（Ubuntu の `librsvg2-bin`）を使います。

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

稼働後は [テスト用の仮想環境](../README.md#任意の結合テスト) でリポジトリ直下から次の確認ができます。引数は自分が運用する PWA 有効なサイトのルートに置き換えます。実際の HTTPS サイトを読み込み、投稿はしません。Linux のデスクトップ版 Chromium の一時プロファイルにインストールし、インストール済み表示、単独起動、オフライン案内、復帰、アンインストールまで試します。画面のない Linux では `xvfb` と `xauth` を用意して先頭に `xvfb-run -a` を付けます。

```sh
python -IB tests/pwa.py https://alpha.example/
```

## 手動起動

上の共用例では、先に [alpha.token の作成](#板別接続を併用する場合) と [OAuth の設定](#全板共通の-mcp) を済ませます。全板用だけなら `alpha` の `admin` キーを除きます。Web 用の設定を別に作るときは、Web ホストのない管理専用の `beta` も除きます。以下はログインした本人の `XDG_RUNTIME_DIR` がある Linux で実行します。

```sh
# 必要なプロセスだけ起動します。以下は別々の端末で実行する例です。
: "${XDG_RUNTIME_DIR:?ログインしたユーザーのランタイムディレクトリが必要です}"
cfg="$HOME/.config/threadpaste/boards.json"
mkdir -m 0700 -p "$XDG_RUNTIME_DIR/threadpaste-web" "$XDG_RUNTIME_DIR/threadpaste-admin"
"$HOME/threadpaste" -boards "$cfg" -socket "$XDG_RUNTIME_DIR/threadpaste-web/web.sock"
# 別の端末で同じ OS ユーザーとして実行します。
: "${XDG_RUNTIME_DIR:?ログインしたユーザーのランタイムディレクトリが必要です}"
"$HOME/threadpaste" -boards "$HOME/.config/threadpaste/boards.json" -mcp-socket "$XDG_RUNTIME_DIR/threadpaste-admin/mcp.sock"
```

異常終了後に手動起動で `address already in use` が出たら、プロセスを停止し、`ss -xlpn` でその絶対パスが待受中でないことを確認します。停止を確認できた自分の古いソケットだけを取り除いてから再起動します。起動時の一括削除は稼働中の別プロセスとの二重起動を招きます。下のユニットでは一時ディレクトリの管理を systemd に任せます。

## stdio と Secure MCP Tunnel

`-mcp-stdio` は Go の実行ファイルで標準入出力を使います。TCP や Unix ソケットの待受、HTTP プロキシ、OAuth トークンは不要です。**このプロセスに接続できる人は対象の板で投稿、返信、設定変更ができます。** トンネルの利用者を管理人本人に限定し、別の権限には別プロセスを用意してください。HTTP 側の接続元制限や OAuth は stdio に適用されません。

### 一時的な板で試す

[ビルド手順](../README.md#ローカルで試す) の実行ファイルを使います。リポジトリのルートで以下を実行すると、既存の投稿に触れずに板別プロファイルの起動と正常終了を確認できます。`/dev/null` はここで標準入力をすぐに閉じるためにだけ使います。

```sh
(
  set -eu
  umask 077
  lab=$(mktemp -d /tmp/threadpaste-stdio.XXXXXXXX)
  trap 'rm -rf -- "$lab"' EXIT
  install -m 600 deploy/stdio-board.example.json "$lab/boards.json"
  XDG_STATE_HOME="$lab/state" "$HOME/threadpaste" -mcp-stdio -boards "$lab/boards.json" </dev/null
  test -s "$lab/state/threadpaste/boards/alpha/board.db"
)
```

### 継続して使う

1. Web と同じ OS ユーザーで、専用ディレクトリ（0700）に JSON（0600）を作ります。[板別の例](stdio-board.example.json) は `admin_stdio` を `"board"` にして 1 件だけ指定します。[全板用の例](stdio.example.json) は `"all"` で、`boards` に挙げた板だけを管理します。ディスク上のほかの板は自動追加されません。
2. 既存の板には Web 側と同じ `id` と `name` を使います。`web_hosts`、`admin_host`、`admin_all`、板別 HTTP の `admin: true` は指定しません。HTTP 用の設定もトークンも変更せずに併用できます。
3. 板ごとの DB は `$XDG_STATE_HOME/threadpaste/boards/<id>/board.db` です。未指定の場合の基準は `$HOME/.local/state` です。既存の板に接続するときは、[全板用の例](stdio.example.json) と同様に最上位で `"require_existing": true` を指定します。板別にも指定できます。DB が未作成、未初期化、別の板の場合は起動せず、既存の DB の初期化や移行も行いません。省略時は必要に応じて空の板を作成します。単独起動の `-db` は [移行手順](#既存の単一板を移す) を確認してください。

`mcpServers` 形式のクライアントでは次のように登録します。`/home/operator` は実際の絶対パスに置き換えます。標準出力には MCP の JSON-RPC だけを送ります。

```json
{
  "mcpServers": {
    "threadpaste": {
      "command": "/home/operator/threadpaste",
      "args": ["-mcp-stdio", "-boards", "/home/operator/.config/threadpaste-stdio/boards.json"],
      "env": {"XDG_STATE_HOME": "/home/operator/.local/state"}
    }
  }
}
```

[Secure MCP Tunnel](https://developers.openai.com/api/docs/guides/secure-mcp-tunnels) の `tunnel-client` なら、以下のような起動スクリプトを所有者専用（0700）で保存し、`--mcp-command` にその絶対パスを指定します。これは既存の `alpha` だけに接続する例です。専用の設定で `"admin_stdio": "board"` と `"require_existing": true` を指定してください。

```sh
#!/bin/sh
set -eu
umask 077
export XDG_STATE_HOME=/home/operator/.local/state
exec /home/operator/threadpaste -mcp-stdio -boards /home/operator/.config/threadpaste-stdio/boards.json
```

`tools/list` で板別なら 8 件、全板用なら 10 件を確認します。[接続時の最初の照会](../MCP.md#stdio) で板 ID、件数やお知らせを確認してから操作してください。書き込みを伴う検証には [一時 DB の結合試験](../MCP.md#本番に書き込まずに試す) が使えます。[統合チュートリアル](https://github.com/TakashiSasaki/caddy-directory/blob/main/docs/integration.ja.md) の `--check-tunnel` は登録済みのトンネルを使わず、ローカルの `tunnel-client dev proxy` 経由で両方の権限を試します。

## Web と管理 MCP を分離して設置する

Linux、systemd、ホームが `/home/bbs` の専用ユーザー `bbs` を使う例です。管理者が OS 側の作業を行い、それ以外は `bbs` でログインしてリポジトリ直下で実行します。以下は新規設置用です。既に設定や DB がある場合は [移行手順](#既存の単一板を移す) と現在のパスを確認し、サンプルで上書きしないでください。

| プロセス | 設定ファイル | 受け付ける接続 |
| --- | --- | --- |
| [Web](threadpaste-web@.service) | [Web 用](web.example.json) を `~/.config/threadpaste-web/boards.json` に配置 | `/run/threadpaste-web-bbs/web.sock`。親 0750、ソケット 0660 |
| [管理 MCP](threadpaste-admin.service) | [管理用](admin.example.json) を `~/.config/threadpaste/boards.json` に配置 | `/run/user/<UID>/threadpaste-admin/mcp.sock`。親 0700、ソケット 0600 |

同じ板の `id` と表示名を両方に登録します。Web 側には管理設定やトークンを置きません。管理側では `web_hosts` と一緒に `pwa_hosts`、`svg_icon` も省きます。両ユニットとも `XDG_STATE_HOME` をそのユーザーの `~/.local/state` に固定しています。別の保存先を使っていた場合は更新前に両方の環境変数と Web 用の `BindPaths` をそろえます。保存先の違いは空の板ができる原因になります。

### 設定と実行ファイルの配置

[ビルド済みの実行ファイル](../README.md#ローカルで試す) と同じリビジョンの設定例を使います。

```sh
(
  set -eu
  umask 077
  web="$HOME/.config/threadpaste-web"
  admin="$HOME/.config/threadpaste"
  app="$HOME/.local/share/threadpaste/current"
  test ! -e "$web" && test ! -e "$admin" && test ! -e "$app" || exit 1
  install -d -m 0700 "$web" "$admin" "$app" "$HOME/.local/state/threadpaste/boards"
  install -m 0700 "$HOME/threadpaste" "$app/threadpaste"
  install -m 0600 deploy/web.example.json "$web/boards.json"
  install -m 0600 deploy/admin.example.json "$admin/boards.json"
  install -m 0600 landing/favicon.svg "$web/alpha.svg"
)
```

1. Web 用の例でホスト名を置き換え、`~/.config/threadpaste-web` で [PNG の生成](#アイコンと-pwa) を行います。文字だけで試す場合は `svg_icon` と `pwa_hosts` を省き、PNG の生成を省略できます。
2. 管理用の例で `admin_host` と [発行元・本人の設定](#管理用-https) を置き換えます。同じホストで自分だけが利用する検証環境に限り、発行元を用意せずに `admin_all` 全体を `{"allow_loopback": true}` に置き換えて試せます。この場合はループバックに直接接続できる全プロセスが管理者になります。
3. 既存の板を移す場合はサービスを起動する前に DB を配置します。新しい板は初回起動時に作成されます。

### サービスの起動と常駐

```sh
# OS の管理者が実行
sudo install -m 0644 deploy/threadpaste-web@.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now threadpaste-web@bbs.service
sudo loginctl enable-linger bbs

# bbs のログインセッションで実行
install -d -m 0700 "$HOME/.config/systemd/user"
install -m 0644 deploy/threadpaste-admin.service "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
# ここで必要に応じて下記「署名鍵とアクセスの確認」のドロップインを適用
systemctl --user enable --now threadpaste-admin.service
systemctl is-active threadpaste-web@bbs.service
systemctl --user is-active threadpaste-admin.service
loginctl show-user bbs -p Linger
id -u
```

両方が `active`、ログイン前からユーザーサービスを起動する場合は `Linger=yes` を確認します。`id -u` が Caddy 用の UID です。設定や実行ファイルの変更後は該当するサービスを `restart` します。ユニットを変更した場合はその前に対応する `daemon-reload` も実行します。

### Web 用のリバースプロキシ

[Caddyfile の例](Caddyfile.example) は Caddy 2.8 以降向けです。通常の HTTPS 用の DNS、証明書の発行条件、Caddy の実行ユーザーとリスナーを準備してください。配布用の設定は [`log_skip`](https://caddyserver.com/docs/caddyfile/directives/log_skip) を使います。2.8 より前の名称は `skip_log` です。ディレクティブを削ってしまうとリクエストが記録される場合があります。

```sh
sudo install -d -m 0755 /opt/threadpaste/deploy
sudo install -m 0644 deploy/*.caddy /opt/threadpaste/deploy/
```

Web 用 Caddy が `bbs` と別ユーザーなら Web ユニットのドロップインで `[Service]` の `Group=` に専用グループを指定します。このグループは Web ソケットに接続するプロキシにだけ付与します。管理用ソケットの権限は変えません。

```caddyfile
alpha.example, mirror.example {
    import /opt/threadpaste/deploy/web.caddy /run/threadpaste-web-bbs/web.sock
}
```

この例は Caddy 2.8 の構文を使っています。2 つの HTTPS サイトに同じ板が表示されます。一方で投稿した内容は他方のサイトにも公開されます。配信経路が異なる場合も、同じ板の `web_hosts` にそれぞれの名前を指定できます。管理用のプロキシとソケットは Web 側では使いません。

Web のリバースプロキシからは設定済みの正しい `Host` をポートなしで渡してください。アプリは未登録ホストに 404 を返します。閲覧者が指定できる転送ヘッダーを板の識別に使いません。複数板の同一プロセスは OS ユーザーとプロセスの障害を共有します。別の運営者にホスト上の権限を渡す場合は、OS ユーザーとプロセスも分けてください。

### Onion Service で同じ板を配信する

HTTPS と Onion で同じ投稿を公開する任意の構成です。共通の投稿や看板から両者の関係が分かることがあります。サイト同士の関係を伏せたい場合は板を分けてください。

1. [Tor の Onion Service 設置手順](https://community.torproject.org/onion-services/setup/) に従い、専用のサービスディレクトリを使います。下は `torrc` に追加する例です。既存のアドレスを継続する場合は元のディレクトリを保ち、対応する転送先だけを変更します。サービスディレクトリと秘密鍵は Tor の実行ユーザーだけが読めるようにします。

```text
HiddenServiceDir /var/lib/tor/threadpaste/
HiddenServiceVersion 3
HiddenServicePort 80 unix:/run/threadpaste-onion/web.sock
```

2. Tor の実行ユーザーで対象の設定を `tor --verify-config -f /path/to/torrc` で検証し、対象インスタンスに反映します。新規なら生成された `hostname` の名前で、Web 用 JSON の `mirror.example` を置き換えます。`pwa_hosts` は HTTPS ホストだけにします。**HTTPS 用の Caddyfile からは `, mirror.example` を取り除きます**。Onion の名前は公開 DNS や証明書の申請に使いません。
3. [別プロセス用の Caddyfile](Caddyfile.onion.example) を非公開の場所へコピーし、`@board host` の `mirror.example` だけを同じ Onion 名に変更します。アドレスは完全一致で検査します。この Caddy は Unix ソケットのみで HTTP を受け、管理 API と自動 HTTPS を無効にします。通常 HTTPS 側にこのファイルをインポートしないでください。
4. ソケットの権限を設定します。例えば専用グループを 2 つ作り、Web ユニットに `Group=board-web`、Onion 用 Caddy のユニットに `Group=onion-in`、`SupplementaryGroups=board-web`、`RuntimeDirectory=threadpaste-onion`、`RuntimeDirectoryMode=0750` を指定します。Tor には `onion-in` だけを追加します。こうすると Tor は入口にだけ接続でき、通常の Caddy が `bbs` なら所有者として Web ソケットに接続できます。グループを変更したサービスは再起動が必要です。
5. 別プロセスの実行ユーザーで `caddy validate --adapter caddyfile --config /path/to/Caddyfile.onion` を実行します。Web を再起動し、専用 Caddy をこの設定で起動します。下の例で `ONION_HOST` は自分のサービス名です。入口ソケットで正しいホストの一覧が 200、HTTPS 側のホスト名やマニフェストが 404 になることを確認し、最後に Tor Browser でも開きます。ソケット直結の確認は Tor 経由の到達試験を兼ねません。

```sh
sock=/run/threadpaste-onion/web.sock
curl --unix-socket "$sock" -o /dev/null -sS -w '%{http_code}\n' -H "Host: $ONION_HOST" http://localhost/
curl --unix-socket "$sock" -o /dev/null -sS -w '%{http_code}\n' -H 'Host: alpha.example' http://localhost/
curl --unix-socket "$sock" -o /dev/null -sS -w '%{http_code}\n' -H "Host: $ONION_HOST" http://localhost/manifest.webmanifest
```

### 既存の単一板を移す

1. 書き込みを止め、旧版のプロセスを正常終了します。SQLite のオンラインバックアップ機能などで元データを保全します。稼働中の `.db` ファイルだけを複製すると WAL に残る書き込みを取りこぼします。
2. 空の保存先 `threadpaste/boards/<id>/` に、整合性の取れた旧データを `board.db` として配置します。親ディレクトリのモードは 0700、ファイルは 0600 です。状態ディレクトリや DB 自体へのリンクは避けてください。
3. 新しい構成でまず片方のプロセスを起動します。旧 DB には管理用の列と設定が追加され、初回に ID が結び付きます。古い検索索引があれば原文から再作成します。起動後にスレ数、レス数、原文と検索を確認してから残りのプロセスを起動します。

名前やホストを変更するときは ID を維持します。別の ID に結び付いた DB は開けません。設定から板を外しても DB は消えません。ID を変えるだけでは新しい空の板が作られます。移行後に旧バイナリを同じ DB で稼働させないでください。

## 管理用 HTTPS

### 全板共通の /mcp

`admin_all` で次の一方または両方を設定します。どちらも既定は無効です。

- `oauth` は [Pocket ID の API](https://pocket-id.org/docs/guides/apis) に対応します。リソースを管理 URL（例 `https://admin.example/mcp`）、権限を `threadpaste:admin`、署名方式を RS256 に設定します。利用するクライアントを正しいコールバック URL で登録して、この権限を許可します。`issuer` は発行元の HTTPS オリジン（ポート、パス、末尾のスラッシュなし）、`subject` は管理人本人の固定の `sub` を指定します。ID トークンは受け付けません。
- `allow_loopback: true` は **Caddy にループバックから直接接続できる全プロセス** に認証なしで全操作を許可します。共有ホストや、外部の通信をループバック接続に変換するプロキシが前段にある場合は無効にしてください。Caddy が `X-Threadpaste-Peer` を TCP 接続元で上書きします。管理ソケットに直接書き込めるユーザーも信頼する必要があります。接続先は HTTPS のホスト名を維持したまま `127.0.0.1` または `::1` に解決します。

OAuth を有効にすると `/.well-known/oauth-protected-resource/mcp` と `/.well-known/oauth-protected-resource` で [MCP の認可情報](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization) を公開します。ここには板の一覧や管理人の ID は含まれません。

### 署名鍵とアクセスの確認

管理プロセスは発行元の `/.well-known/jwks.json` から検証鍵を取得します。[管理用の設定例](admin.example.json) の `jwks_socket` は、同じホスト上でこのパスを HTTP で提供する、信頼できる発行元の Unix ソケットです。管理用 Caddy や MCP 自身のソケットとは別です。管理プロセスに接続権があり、他ユーザーがソケットを差し替えられないことを確認します。

HTTPS 経由で取得する場合は `jwks_socket` を削除します。管理ユニットのインストール後、起動前に `systemctl --user edit threadpaste-admin.service` で以下を追加し、DNS と発行元の HTTPS に到達できるようにします。管理用の待受には引き続き `AF_UNIX` が必要です。

```ini
[Service]
RestrictAddressFamilies=
RestrictAddressFamilies=AF_UNIX AF_INET AF_INET6
```

外部の発行元と接続する場合は [検証コード](../operator_oauth.go) の条件に合うか確認します。実トークンを外部の解析サイトに貼り付けないでください。

- 署名用 JWKS は `use=sig`、`alg=RS256`、2048 ビット以上の RSA 公開鍵と一意の `kid` を使います。アクセストークンのヘッダーは対応する `kid` と `typ=at+jwt` または `application/at+jwt` が必要です。
- `iss` と `sub` は設定と一致し、`aud` に管理 URL、空白区切りの `scope` に `threadpaste:admin` を含めます。`jti`、`client_id`、`iat`、`exp` は必須です。時刻の許容誤差は 0 秒です。両ホストの時計を同期し、未来の `iat` や `nbf`、期限切れの `exp` を確認します。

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

トークンを更新したら管理プロセスを再起動し、対応するクライアント側の秘密情報も更新します。

### 管理用の Caddy

**管理用 Caddy は管理 MCP と同じ OS ユーザーで実行します。** 管理ソケットの親ディレクトリは所有者専用の 0700、ソケットは 0600 です。パッケージ標準の別ユーザーで実行すると接続できず 502 になる場合があります。権限を広げると管理側の接続元判定を任せる相手が増え、親が 0700 以外ならアプリが起動を拒否します。専用ユーザーの Caddy が信頼できる設定だけを読み込むようにします。

例えば専用の Caddy を systemd システムサービスで動かす場合、`[Service]` に `User=bbs` を指定します。80、443 番の待受に権限が必要な OS では `AmbientCapabilities=CAP_NET_BIND_SERVICE` を使えます。Caddy が証明書を保存できる場所も確保します。既存の別サービスと同じ IP・ポートを同時に使わないでください。

[全板用](admin-all.caddy) と [板別](admin.caddy) のうち、使う経路だけを管理専用の HTTPS サイトの中から読み込みます。第 1 引数に許可する接続元の `remote_ip` 行だけを含むファイル、第 2 引数に管理ソケットを、どちらも絶対パスで指定します。下のパスと UID は例です。

```caddyfile
admin.example {
    import /opt/threadpaste/deploy/admin-all.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
    import /opt/threadpaste/deploy/admin.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
    handle {
        respond 404
    }
}
```

接続元リストを省略せず、実際に接続を許可するアドレスだけを設定します。ローカル試験用の例は `remote_ip 127.0.0.1 ::1` です。プロキシは接続元と `Origin` を検査し、管理リクエストをアクセスログから除外します。別のゲートウェイを前段に置くと接続元が変わるため、その構成で許可範囲を確認してください。クエリやパスに認証情報は含めません。

全板共通の設定だけを使う場合は [Caddyfile の例](Caddyfile.example) にあるように板別の `admin.caddy` を省きます。未定義の URL を 404 にする最後の `handle` は残します。Caddy ユーザーで `caddy validate --adapter caddyfile --config /path/to/Caddyfile` を実行し、成功した設定を対象の Caddy に反映します。許可元から OAuth のみの構成を試す例です。

```sh
curl -sS https://admin.example/.well-known/oauth-protected-resource/mcp
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://admin.example/mcp
curl -sS -o /dev/null -w '%{http_code}\n' -X POST https://admin.example/mcp/
```

認可情報の `resource`、未認証の 401、末尾スラッシュ付きの 404 の順に確認します。許可外の接続元からの `POST /mcp` は 403 です。認可後の読み取り確認には [ツール一覧と板の照合](../MCP.md#接続と確認) を使います。

## 管理 MCP の案内ページ

全板用の `/mcp` を OAuth で運用する場合は、同じ管理ホストの `/` に[案内ページ](../landing/index.html)を公開できます。公開するファイルは [landing/](../landing/) の 4 点です。掲示板の画面を配信する `web/` や管理設定とは別の場所に配置します。例は架空のデータで動き、管理 MCP を呼び出しません。

[Caddyfile の例](Caddyfile.example) は公開を明示的に選べるよう、案内用の `import` をコメントにしています。[Web 用の配置](#web-用のリバースプロキシ) で [landing.caddy](landing.caddy) もコピーした上で、同じリビジョンから公開ファイルだけを以下のように置きます。新規設置で、配布先が未使用の場合の例です。

```sh
sudo install -d -m 0755 /opt/threadpaste/landing
sudo install -m 0644 landing/index.html landing/favicon.svg landing/style.css landing/site.js /opt/threadpaste/landing/
```

管理ホストの接続元制限を維持して、最後の `handle` の前にある案内用 `import` のコメントを外します。以下は全板用だけを有効にした例です。板別の管理経路も使っている場合は、その `import` も残します。

```caddyfile
admin.example {
    import /opt/threadpaste/deploy/admin-all.caddy /etc/threadpaste/allowed.caddy /run/user/1000/threadpaste-admin/mcp.sock
    import /opt/threadpaste/deploy/landing.caddy /opt/threadpaste/landing
    handle {
        respond 404
    }
}
```

ページは表示中のホスト名から接続先を組み立てます。JavaScript が無効な場合は相対パスを表示します。案内用の GET と HEAD に限り検索エンジンへの掲載を許可します。

[Caddy Directory](https://github.com/TakashiSasaki/caddy-directory) との連携は任意です。配布例では静的ファイル用の `X-Caddy-Directory-MCP: restricted` と HTML の公開マーカーにより、案内ページと `/mcp` を「接続制限」付きで検出できます。掲載を望まない場合は配布先の HTML の `caddy-directory` を `private` に変更し、配布先の `landing.caddy` からもこの独自ヘッダーの行を除きます。これだけではページの閲覧や検索エンジンの登録を制限できません。案内自体を非公開にする場合は `landing.caddy` を読み込まないでください。

Python の Playwright と Chromium がある環境で、リポジトリ直下から `python3 -IB tests/landing.py` を実行すると、外部サイトにアクセスせずに表示とコピー操作を確認できます。Chromium の実行ファイルを指定する場合は環境変数 `CHROMIUM` を使います。

## エージェントから使う

上の例では `https://admin.example/mcp` に接続して `list_boards` で板 ID と名前を確認します。板 `alpha` 専用の `https://admin.example/bbs/alpha/mcp` も併用できます。

[管理 MCP の使い方](../MCP.md) に、クライアントの認証設定、全板用 10 ツールと板別 8 ツールの引数と結果、通信が途切れた場合の再送方法、接続エラーの確認手順をまとめています。
