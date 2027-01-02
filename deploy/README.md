# Threadpaste の設置

各板の Web プロセスが `/mcp` と WebMCP を標準で提供します。公開前に [操作の例とレート制限](../MCP.md) と [結合テスト](../README.md#任意の結合テスト) を確認してください。管理には別のプロセスを使います。どちらもログイン、OAuth、API キーは不要です。

## 板の登録

単独の板は [ローカル起動](../README.md#ローカルで試す) だけで試せます。複数の板を配信したり、管理ツールを併用したりする場合は `-boards` で設定ファイルの絶対パスを渡します。既存の単独板を移す場合は、空の板を起動する前に [移行手順](#既存の単一板を移す) を確認してください。

Web 用 `boards.json` の例です。一行掲示板を 2 つの通常ドメインで配信し、読書会はその片方と読書会自身の一覧に掲載します。

```json
{
  "public_board_list": true,
  "boards": [
    {
      "id": "alpha",
      "name": "一行掲示板",
      "web_hosts": ["alpha.example", "mirror.example"]
    },
    {
      "id": "beta",
      "name": "読書会",
      "web_hosts": ["books.example"],
      "list_on": {
        "alpha.example": "books.example",
        "books.example": "books.example"
      }
    }
  ]
}
```

- `id` は小文字の英数字で始まる 1～32 文字の内部 ID です。2 文字目からハイフンも使えます。変更すると別の板になります。`name` は 48 文字までで、`subtitle` は 48 文字、`tagline` は 100 文字、`mark` は 2 文字までの任意項目です。
- `web_hosts` には 1 つ以上の公開名を指定します。以前の `web_host` も使えます。すべてポート番号・スキーム・末尾のドットなしの小文字 ASCII で指定します。ワイルドカードと重複は許可しません。同じ板では全ホストでデータ、検索索引、管理状態、レート制限を共有します。
- 任意の `mcp_hosts` は **公開用の** `/mcp` だけに応答する別名です。既存の案内用ドメインから 1 つの板を提供するときに使います。不要な場合は省略します。公開する板を意図せず関連付けないように、ホスト名と配信内容を確認してください。
- 個別の配置は [Web 設定例](web.example.json) にあります。アイコンを使わない場合は `svg_icon` と `pwa_hosts` を取り除きます。
- 設定と投稿データは Git と公開ディレクトリの外に置きます。設定とデータのディレクトリは所有者専用の 0700、通常ファイルは 0600 にします。Web が初回起動時に `$XDG_STATE_HOME/threadpaste/boards/<id>/board.db` を作ります。既定の状態ディレクトリは `~/.local/state` です。

## 板一覧の共有

Web 設定の最上位で `"public_board_list": true` を有効にし、板ごとに `list_on` を指定します。**キーはその板を掲載する一覧のドメイン、値は一覧から開くその板のドメイン**です。上の設定では次のように表示されます。

| 開いたドメイン | 表示される板 |
| --- | --- |
| `alpha.example` | 一行掲示板、読書会 |
| `mirror.example` | 一行掲示板 |
| `books.example` | 読書会 |

- `list_on` 省略時は、その板の各 `web_hosts` に自分自身を掲載します。明示した場合は指定したドメインだけに掲載します。自分のドメインにも載せるならそのドメインも指定します。`"list_on": {}` で全公開一覧から外せます。掲載の有無は URL からの直接の閲覧や投稿に影響しません。
- 一覧は登録済みのホスト名ごとに独立しています。同じサーバーや同じ板の別名でも、片方への掲載が他方に及ぶことはありません。相互掲載する場合は両方の板に指定します。設定内の `boards` 順に掲載し、同じ板は 1 つの一覧に 1 回だけ出ます。
- キーは任意の板の `web_hosts` または `mcp_hosts` に登録した名前です。MCP 専用の別名にも一覧を返す場合は、その別名をキーに指定します。値は掲載する板自身の `web_hosts` から選びます。設定の値から板の URL と公開 `/mcp` の URL が決まります。現在の板の画面上のリンクは同じホストの `/` です。
- Onion の各アドレスも個別に指定します。例えば同じ板を配信する 2 つの Onion アドレスのうち片方に別の板を載せる場合、その別の板の `list_on` に、掲載したい方のアドレスだけをキーとして加えます。通常用は HTTPS、Onion 用は HTTP を使います。経路をまたぐ組み合わせ、未登録の名前、別の板のリンク先は起動時に拒否します。
- トップページの 1 ページ目には 1 板でも一覧を表示します。公開 MCP と WebMCP の [`list_boards`](../MCP.md#公開板を探す) は同じ一覧です。掲載が 0 件なら画面の一覧欄を省略し、ツールは `{"boards":[]}` を返します。
- `public_board_list` を省略または `false` にすると各板は独立し、現在の板だけを表示します。この場合と管理用設定では `list_on` を指定できません。

**以前の設定からの移行**　同じ経路の板を自動掲載する動作は廃止しました。以前の一覧を維持する場合は、掲示板ごとに掲載する全ドメインとリンク先を `list_on` に列挙してください。Web 設定の反映には Web プロセスを再起動します。新しい板を全板管理の対象にする場合は、管理用設定にも ID と名前を追加し、Web 側の DB 作成後に管理プロセスを再起動します。

## ローカル管理

任意の別プロセスです。[専用の設定ファイル](admin.example.json) に管理対象の既存の板を列挙します。ローカル管理の設定では Web のホスト名、PWA、アイコンを指定できません。未作成の DB や別の ID に結び付いた DB は開きません。

```json
{
  "admin_local": "all",
  "boards": [
    {"id": "alpha", "name": "一行掲示板"},
    {"id": "beta", "name": "読書会"}
  ]
}
```

`admin_local` は `all` で指定した全板、`board` なら 1 板だけを扱います。1 板専用の場合は `boards` も 1 件にしてください。stdio とループバック HTTP は同じファイルから同じ管理ツールを構成します。以前の `admin_stdio` 設定も stdio 限定で読み込めます。従来設定では `"require_existing": true` を指定すると既存 DB に限定できます。

**接続できるプロセスは管理者として扱われます。** ローカルプロセスを全て信頼できない場合は、信頼する親プロセスから stdio だけを起動します。HTTP は実際の両端がループバックで、待ち受けと一致する Host または同じポートの localhost を要求します。Origin や転送ヘッダーを伴う接続を拒否します。管理用ポートのリバースプロキシ、SSH 転送、トンネル、外部エージェントへの仲介は行わないでください。

```sh
# どちらも掲示板の所有者として実行します。stdio はクライアントのコマンドに設定します。
"$HOME/threadpaste" -mcp-stdio -boards "$HOME/.config/threadpaste-local/boards.json"

# 必要なホストだけで、別プロセスとして起動します。
"$HOME/threadpaste" -admin-listen 127.0.0.1:18788 -boards "$HOME/.config/threadpaste-local/boards.json"
```

接続先は `http://127.0.0.1:18788/mcp` です。`-admin-listen` は数値のループバック IP とポートを指定し、`-listen`、`-socket`、`-db`、`-mcp-stdio` と併用できません。

### 旧版からの切り替え

1. 整合性を確認した SQLite バックアップと設定を保全します。掲示板名と ID、Web ホスト、保存先を維持します。
2. 従来の管理用 `/mcp`、`/bbs/*`、`/oauth/mcp`、`/ip/mcp`、OAuth メタデータ、外部ゲートウェイの経路を停止します。旧管理ソケットを公開プロキシの転送先に残さないでください。
3. Web 専用設定と `admin_local` 専用設定を分けます。`admin_host`、`admin_all`、各板の `admin`、`-mcp-socket` は廃止しました。旧設定はそのままでは起動できません。旧認証情報は新しいサービスに渡しません。
4. Web を起動し、公開 `/mcp` のツールが 7 つで、管理操作や ID による対象板の指定がないことを確認します。監視は公開 `board_status` を使います。管理は必要なときだけローカルで起動し、クライアントのツール一覧を更新します。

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

## Web と管理 MCP を分離して設置する

Linux、systemd、Caddy 2.8 以降の例です。以下では `bbs` が実行ユーザー、`/home/bbs` がホームです。[ビルド](../README.md#ローカルで試す) に使ったリビジョンの設定例を使います。新規の場合、リポジトリのルートで `bbs` として次を実行します。

```sh
(
  set -eu
  umask 077
  web="$HOME/.config/threadpaste-web"
  admin="$HOME/.config/threadpaste-local"
  app="$HOME/.local/share/threadpaste/current"
  test ! -e "$web" && test ! -e "$admin" && test ! -e "$app" || exit 1
  install -d -m 0700 "$web" "$admin" "$app" "$HOME/.local/state/threadpaste/boards"
  install -m 0700 "$HOME/threadpaste" "$app/threadpaste"
  install -m 0600 deploy/web.example.json "$web/boards.json"
  install -m 0600 deploy/admin.example.json "$admin/boards.json"
  install -m 0600 landing/favicon.svg "$web/alpha.svg"
)
```

Web のホスト名を置き換え、[アイコンと PWA](#アイコンと-pwa) の PNG を用意してください。設定の板名と内部 ID は管理用ファイルと揃えます。

```sh
sudo install -m 0644 deploy/threadpaste-web@.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now threadpaste-web@bbs.service
systemctl is-active threadpaste-web@bbs.service
```

Web は外部ネットワークを持たず、`/run/threadpaste-web-bbs/web.sock` で待ち受けます。板と設定、配布物だけをホームから見せます。Web の起動が完了して DB ができると stdio を使えます。**任意のループバック管理サービス**を有効にする場合だけ、次の手順を実行します。

```sh
sudo loginctl enable-linger bbs
install -d -m 0700 "$HOME/.config/systemd/user"
install -m 0644 deploy/threadpaste-admin.service "$HOME/.config/systemd/user/"
systemctl --user daemon-reload
systemctl --user enable --now threadpaste-admin.service
systemctl --user is-active threadpaste-admin.service
```

### 公開用 Caddy

[Caddyfile.example](Caddyfile.example) の `/opt/threadpaste` は、Caddy が読める配布物のパスに置き換えます。Caddy のユーザーが Web ソケットを利用できるようにしてください。主サイトは [web.caddy](web.caddy) を取り込むだけで掲示板、公開 MCP、WebMCP、`/mcp/guide/` を配信できます。管理用のプロキシ設定はありません。

- 公開プロキシは資格情報を除き、ポートなしの Host を渡します。レート制限のため、Unix ソケットに渡す `X-Real-IP` は接続元の実アドレスで上書きするか必ず削除してください。利用者の申告値を流用しません。TCP 直結時は転送ヘッダーを無視します。IP を残すアクセスログを無効にしています。
- アプリは接続元をプロセス中のランダムな種でハッシュ化し、最大 4,096 件の枠で管理します。5 分以上使われない枠は次回以降の定期的なアクセス時に解放します。満杯時の新しい接続元は予備の枠を共有します。IP やハッシュ値を DB に保存しません。複数プロセス間でレート制限は共有されません。
- 任意の別名サイトでは [mcp.caddy](mcp.caddy) から同じ Web ソケットへ接続し、`mcp_hosts` でこの別名を登録します。`/p/*` の閲覧リンクはその板の公開 URL に送ります。ここに管理用の接続先を指定しないでください。
- 案内用ドメインのトップページを公開するには、`landing` の 4 ファイルだけを配布し、[landing.caddy](landing.caddy) の import を有効にします。説明や例に実際の投稿は使いません。専用ドメインが不要なら Caddyfile の 2 番目のブロックと `mcp_hosts` を省略します。
- 設定を検証してから Caddy を再読込します。公開ホストで `/mcp` に POST し、`board_status`、`tools/list`、`list_boards` を確認してください。通常と Onion の両方を使う場合は、各経路から一覧のリンク先を確認します。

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
3. 新しい構成でまず Web を起動します。旧 DB には管理用の列と設定が追加され、初回に ID が結び付きます。古い検索索引があれば原文から再作成します。起動後にスレ数、レス数、原文と検索を確認してから残りのプロセスを起動します。

名前やホストを変更するときは ID を維持します。別の ID に結び付いた DB は開けません。設定から板を外しても DB は消えません。ID を変えるだけでは新しい空の板が作られます。移行後に旧バイナリを同じ DB で稼働させないでください。
