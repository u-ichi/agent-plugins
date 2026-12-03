---
name: publicar-mcp
description: publicar の MCP コネクタのツール（`publish_file` など）で HTML などのテキストファイルを公開・更新するとき、公開済みの資料を直すとき、複数のエージェントが同じ資料を直すとき、コメントに答えるときに使う。API キーと Node helper で送るときは `publicar-deploy` を使う。
---

# publicar MCP コネクタで公開・更新する

publicar の MCP コネクタを使って HTML などのテキストファイルを公開・更新し、複数エージェントでの同時編集やコメントへの返信を行う。公開するかどうかは、依頼者の依頼か呼び出し側の指示に従う。

## ツールと制約

- **使うツール**：ツール名は `mcp__<コネクタ名>__<ツール>`。見当たらないときは先に ToolSearch で探す。サーバーが今受け付ける引数はこの skill に書いたとおりなので、引数はそのとおりに渡す。ただし、ツール定義はセッション開始時に固定されて後から変わらず、Claude Code のクラウドセッションではクライアントがその定義で引数を検査するため、定義に無い引数を渡した呼び出しや必須と表示された引数を省いた呼び出しは「Invalid tool arguments」で止まりサーバーに届かない。`publish_file` の定義がこの skill と違うとき（`archive` が無い、`content` が必須と表示される）、そのセッションはサーバー変更前に始まったものなので、ToolSearch でコネクタ名を含めて探し直す。それでも定義が古いままなら、定義に無い引数は試さず、`publish_file` の `content` にも本文を書き出さない。代わりに `create_upload_url` を使い、`publish_file` を `content` 無しで呼んだときと同じアップロード URL を発行して `curl` で送る。`create_upload_url` の定義に `archive` があれば zip 1つで送り、無ければ `path` と `contentType` を渡して1ファイルずつ送る。
  - プロジェクト：`list_projects`、`get_project`、`create_project`（`title`、`alias`、`description`、`visibility`、`entryPath`。作れるのは共有ドライブのメンバー）、`update_project`（owner のみ）
  - 公開と参照：`publish_file`（`projectId`（必須）、`path`、`contentType`、`archive`、`content`、`capabilities`、`baseVersion`、`contentSha256`。`content` を渡すと、その UTF-8 テキスト1ファイルを1回で公開する。`content` を渡さず `contentSha256` を渡すと、1回限り・10分有効のアップロード URL を発行し、`{"uploadUrl": "https://<ホスト>/mcp-upload/<token>", "method": "PUT", "expiresAt": "<ISO 時刻>"}` を返す。`path` と `contentType` の代わりに `archive: "zip"` を渡すと、zip 1つを送るアップロード URL を発行する。`content` も `contentSha256` も無いと `content_or_sha256_required` で断られ、何も公開されない。公開のたびに `version` が残り、`path` ごとに置き換わってほかのファイルは残る）、`list_versions`、`read_content`（HTML・XHTML・`text/plain` を読む）、`list_documents`、`get_document`
  - コメント：`list_threads`、`add_comment`、`reply_comment`、`set_comment_status`
- **バイナリと削除**：受け取れるのは UTF-8 のテキスト（アップロード URL 経由の上限は 5MiB）のみで、画像などのバイナリは出せず、ファイルの削除もできない。図は HTML の中にインライン SVG で描く。

## プロジェクト作成と URL

- **プロジェクトの作成**：資料ごとに `create_project` で1つ作る。`alias` は英小文字・数字・`-` で付ける。`visibility` は `private`、`invite`、`domain`、`group`、`link`、`public` から選べ、`domain` はそのドメインの Google アカウントだけが開ける。
- **`entryPath` と URL**：`entryPath` は公開する `path` と同じにする（既定は `index.html`。異なるとプロジェクトの URL `https://<ホスト>/<alias>/` が開けず、`list_threads` と `read_content` は `path` を省くと `entryPath` のファイルを読むため）。公開した URL は `https://<ホスト>/<alias>/<path>` になる。
- **`capabilities`**：ページの script が `window.claude` の機能（`db`、`user`、`artifact`、`comments`）を使うときは、`publish_file` の `capabilities` に JSON のオブジェクトで宣言する（`publicar.use()` と `claude.use()` のどちらでも呼べる）。形式は `db` が `{"rules": [...]}`、`user` が `{"scopes": ["profile", "email"]}`、`artifact` が `{"publish": true}`、`comments` が `{"composer_only": true}` とする（ほかは `invalid_capabilities` で断られる）。公開し直すたびに同じ `capabilities` を渡す（省くと機能が切れるため）。

## 公開と更新

- **同じ URL に出し直す**：一度公開した資料は同じプロジェクトの同じ `path` に出し直し、URL を変えない。
- **ファイルの公開と更新（`publish_file` + `curl`）**：ファイルを公開・更新するときは `publish_file` の `content` にファイルの本文を書き出さず、次の手順で送る（長い本文をモデルの出力で書き出すと、途中で safety classifier などに止められることがあるため）。`content` を渡すのは、本文を書き写す必要の無い短い内容（例：数行の `text/plain`）に限る。
  1. 既存の資料を直すときは、編集を始めるときに `list_versions` で今の版の `id` を読み、その版の内容（`read_content`）を元に直す（プロジェクトに版が1つも無い初回は不要）。
  2. 編集を終えたら、`sha256sum <ファイル>` でファイルの SHA-256 を計算する。
  3. `publish_file` に `content` を渡さず、`projectId`、`path`、`contentType`、`capabilities`（必要なとき）、手順1で読んだ編集元の版の `id`（`baseVersion`、初回は省く）、`contentSha256` を渡してアップロード URL を発行する（公開直前に版を読み直して付け替えない。URL は1回だけ使え、10分で切れる）。
  4. `curl --fail-with-body -X PUT --data-binary @<ファイル> '<uploadUrl>'` でファイルを送る。応答は `content` を渡した `publish_file` と同じ JSON（成功なら `revision_id` など）。API キーは要らないが、送る側から publicar のホストへ HTTPS で直接届く必要がある（Claude のクラウド環境では、そのホストを環境のネットワーク許可に入れておく）。使い済み・期限切れ・不明な URL は 404 `invalid_upload_url` で断られる。
  5. `deployment_conflict`（409）で断られたら、最新の版の `id`（`list_versions`）と内容（`read_content`）を読み直し、そこに自分の変更を入れ直してから、その新しい `id` を `baseVersion` に渡して手順2から出し直す。
- **版の指定（必須）**：`publish_file` には、編集を始めるときに `list_versions` で読んだ編集元の版の `id` を `baseVersion` に渡す。公開直前に版を読み直して付け替えない（編集の間にほかの人が公開した更新を `deployment_conflict` 無しで消してしまうため）。プロジェクトに版が1つも無い初回だけ省ける。省くと `base_version_required`（409）で断られる。版はプロジェクト全体で1つなので、ほかの人が別のファイルを公開した後でも `deployment_conflict`（409）で断られ、何も公開されない。断られたら最新の版の `id` と内容を読み直し、そこに自分の変更を入れ直してから、その新しい `id` で出し直す。
- **複数ファイルの公開**：1つのプロジェクトに2つ以上のファイルを出すときは、1ファイルずつ送らず zip 1つで1回だけ送る。1ファイルずつ送るとファイルごとにバージョンが1つ進み、publicar のデータベース（Cloudflare D1）への書き込みがファイル数に比例して増える。公開するファイルを置いたディレクトリで `zip -r -X ../upload.zip .` とするなど、パスがディレクトリからの相対になるように zip を作る。`publish_file` には `content` を渡さず `archive: "zip"`（値は `"zip"` だけ）を渡し、`path` と `contentType` は渡さない。`projectId`、`contentSha256`（zip ファイルのバイト列の SHA-256、`sha256sum <zip>` の16進小文字）、`baseVersion`、`capabilities` は1ファイルのときと同じように渡す。発行された URL へ `curl --fail-with-body -X PUT --data-binary @<zip> '<uploadUrl>'` で送ると、成功なら `{"ok": true, "files": <zip の中のファイル数>, "entry_path": ..., "revision_id": ..., "url": ...}` が返る（応答は1ファイルのときと形が違う）。公開は1つのバージョンで行われ、zip の中のパスがプロジェクトの `path` になる。zip にあるファイルは置き換え・追加され、zip に無い既存のファイルは残り、`entryPath` は変わらない。エラー時の扱いも1ファイルのときと同じで、`deployment_conflict`（409）ならバージョンを読み直して入れ直し、`content_hash_mismatch`（400）なら URL を発行し直して送り直す。1つのファイルだけを直すときは今までどおり `path` と `contentType` を渡して1ファイルを送る。
- **`contentType` の指定**：`text/html` などの MIME タイプを渡す。`; charset=utf-8` を付けてもよいが、ほかの charset は断られる。HTML は charset 無しでも UTF-8 として配信される。
- **ハッシュの指定**：送るファイルの SHA-256 をシェルで計算し（`sha256sum <ファイル>` の16進小文字64文字。`get_project` の `contentHash`（base64url）とは形が違う）、`contentSha256` に渡す（`content` を渡さないときは必須）。`curl` で送るときも送信が途中で切れればハッシュが合わず 400 `content_hash_mismatch` で断られ、何も公開されない。そのときは新しい URL を発行し直して同じ手順でもう一度送る。

## 複数のエージェントが同じ資料を直すとき

- **各自で公開する**：各自が自分の直したファイル（1ファイルの資料なら自分のページ）を自分で公開する。ほかのエージェントに断片を渡して公開を待ったり、公開の担当や順番を決めたりしない（待ちが生まれるため）。既にある資料に入る中身を別 URL にしない。
- **競合時の出し直し**：`deployment_conflict`（409）で断られたら、`list_versions` と `read_content` で最新の版の `id` と内容を読み直し、自分が直したファイルだけ（1ファイルの資料なら自分のページだけ）を最新に入れ直して、その新しい `id` を `baseVersion` に渡して `sha256sum` の計算から `publish_file` と `curl` で出し直す。
- **判断が必要な衝突**：同じ箇所が相反する内容で変わっていて決められないときだけ、ぶつからない部分を先に公開して依頼者に聞く。

## コメントへの返信

- 依頼者がコメントしたと言ったときや資料を見せた後の返事を受けたときは、`list_threads` で開いているコメントを読み、直した内容と合わせて `reply_comment` で答え、済んだら `set_comment_status` で `resolved` にする。
