# publicar

この plugin は API キーと `publicar-client` で HTML・ZIP を [publicar](https://github.com/u-ichi/publicar) にデプロイするための手順を提供する。公開 URL のコメント対応とローカル HTML の修正を進める skill と、意図しない skill の連鎖起動を抑止する hook を含む。

GitHub Actions から既存プロジェクトの文書を自動更新するときは `publicar-client ci-upload` を使う。

## skill

| skill | 役割と使う場面 |
| --- | --- |
| `publicar-deploy` | API キーと `publicar-client` で HTML・ZIP を publicar にデプロイして共有 URL を取得するときに使う。`renderer-manifest.json` がある directory バンドルの公開用 HTML 生成も扱う |
| `publicar-comment-loop` | 公開 URL のコメント thread を取得し、返信案・HTML 修正案の作成、承認後の返信投稿、ローカル HTML の編集、再デプロイを進めるときに使う。dialog mode と revise mode がある（詳細は `docs/ai-comment-loop.md`） |

publicar の MCP コネクタはサーバーが使い方を返すため、この plugin や skill は不要。

## 必要なもの

- セルフホストの publicar サーバー（[u-ichi/publicar](https://github.com/u-ichi/publicar)）
- `publicar-deploy`: API キー（`pub_...`）と `tools/publicar-client`（POSIX sh）
- `publicar-client ci-upload`（GitHub Actions からの自動更新）: Go 1.24 以上（標準ライブラリのみで動作し、plugin のインストールは不要）
- hook（`publicar-client hook skill-chain-guard`）: `tools/publicar-client`（POSIX sh）

利用者のマシンでは Node.js、Python、jq は不要。起動スクリプト `tools/publicar-client` は、Go ソースの hash に対応するバイナリをキャッシュ（`~/.cache/publicar-client/`）、`/mnt/project-files/publicar-client-bin/<hash>`、GitHub release `publicar-client-<hash>`（`SHA256SUMS` で照合）の順に探し、見つからなければその場で `go build` してから実行する。GitHub release は `.github/workflows/publicar-client-release.yml` が linux/amd64、linux/arm64、darwin/arm64 向けに生成する仕組みになっており、release 対象外の環境（Windows など）や release を取得できない環境では Go 1.24 以上が必要になる。

## 入れ方

Claude Code では次の順に実行する。

```
/plugin marketplace add u-ichi/agent-plugins
/plugin install publicar@u-ichi
```

claude.ai では `https://claude.ai/customize/plugins` の Add > Add marketplace で `u-ichi/agent-plugins` を追加し、`publicar` を有効にする。

## 公開先の設定（`publicar-client`）

デプロイ先 endpoint には、artifact が属する git repo の repo-local 設定 `publicar.endpoint` だけを使う。利用者ごとに endpoint URL が異なりうるため、repo の追跡ファイルには保存しない。global の current profile・環境変数・引数による別 endpoint への fallback や一時上書きは行わず、endpoint 未設定の repo では誤爆を防ぐため通信前に停止する。

```bash
HELPER=tools/publicar-client
# 未登録 origin は CLI 認証フロー（ブラウザ）で profile を ~/.publicar/profiles.json へ登録してから保存する
"$HELPER" select --artifact <デプロイ対象> --origin https://publicar.example.com
"$HELPER" resolve --artifact <デプロイ対象>
"$HELPER" change  --artifact <デプロイ対象> --origin https://other.example.com
"$HELPER" clear   --artifact <デプロイ対象>
"$HELPER" create-and-deploy --artifact <HTMLまたはZIP> [--title "タイトル"] [--profile NAME]
"$HELPER" deploy --artifact <HTMLまたはZIP> --project-id <ID> [--profile NAME]
```

- repo-local 設定に保存されるのは endpoint の canonical origin だけで、project ID・alias・API key は保存されない。
- API key は `~/.publicar/profiles.json`（または CI secret）が管理元で、`publicar-client` は保存 endpoint と同一 origin の credential だけを使う。

CI でこれらの公開コマンドを使うときは、実行前に `git config --local publicar.endpoint <origin>` を明示設定し、`PUBLICAR_URL`（保存 endpoint と同一 origin）と `PUBLICAR_API_KEY` を secret で注入する。未設定なら `publicar-client` は通信前に失敗し、`PUBLICAR_URL` が保存 endpoint と異なる場合は `env-endpoint-mismatch` で停止する。

## GitHub Actions から更新する

GitHub Actions から既存プロジェクトの文書を自動更新するときは、`publicar-client ci-upload` を使う。プロジェクト限定のアップロードキーと明示された接続先を使い、Go 1.24 の標準ライブラリだけでビルドできるため plugin のインストールは不要。

利用側リポジトリへ送信コードをコピーせず、`u-ichi/agent-plugins` の確認済みコミットを固定して取得し、その場でビルドして実行する。入力、GitHub Actions の設定、結合試験の手順は `skills/publicar-deploy/references/ci-upload.md` を参照する。

## 自動発火の抑止（hook）

`hooks/hooks.json` で登録された `"${CLAUDE_PLUGIN_ROOT}/tools/publicar-client" hook skill-chain-guard` が `Skill` ツールの呼び出し前に動く。利用者の発言に publicar・公開・デプロイなどの指示が無いまま、別の skill の直後に `publicar-deploy` または `publicar-comment-loop` を続けて呼ぼうとしたときに停止する。記録が読めないときや判定に失敗したときは止めずに通す。jq は不要。

## 開発

テストの実行には Go 1.24 以上が必要。`plugins/publicar` で vitest（`go build` したバイナリに対する hook と対話公開の試験）を、`plugins/publicar/go` で Go の単体試験（`ci-upload` を含む）を実行する。

```bash
# plugins/publicar
npm install
npm test

# plugins/publicar/go
go test ./...
```

実 API への送信は送信先と内容を承認された結合試験で行う。

## ファイル構成

```
plugins/publicar/
├── .claude-plugin/plugin.json   # Claude Code の manifest
├── plugin.json                  # Agent Plugins の manifest
├── go/                          # publicar-client の Go ソース（go/cmd/publicar-client）
├── tools/
│   └── publicar-client          # バイナリ取得・ビルドを行う起動スクリプト（POSIX sh）
├── skills/
│   ├── publicar-deploy/         # デプロイ手順と CI 送信手順を含む skill
│   └── publicar-comment-loop/   # コメント取得・返信・HTML 修正ループ skill
├── hooks/
│   └── hooks.json               # PreToolUse hook（publicar-client hook skill-chain-guard）の登録
├── docs/
│   └── ai-comment-loop.md
├── test/                        # vitest テスト
├── package.json
├── package-lock.json
├── tsconfig.json
├── vitest.config.ts
└── .gitignore
```

## ライセンス

MIT（リポジトリルートの `LICENSE` に従う）。
