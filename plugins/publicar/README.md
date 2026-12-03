# publicar

セルフホストの HTML・ZIP 共有サービス [publicar](https://github.com/u-ichi/publicar) に対し、MCP コネクタまたは API キーで HTML・ZIP を公開・更新し、公開 URL のコメント返信と HTML 修正を進めるための plugin。

対話での公開やコメント修正後の再公開には Node helper（`skills/publicar-deploy/scripts/publicar-deploy.mjs`）、GitHub Actions から既存プロジェクトの文書を自動更新する用途には Python CLI（`skills/publicar-deploy/scripts/upload_publicar.py`）を使う。

## skill

| skill | 役割と使う場面 |
| --- | --- |
| `publicar-mcp` | publicar の MCP コネクタのツール（`publish_file` など）で HTML などのテキストファイルを公開・更新するとき、公開済みの資料を直すとき、複数のエージェントが同じ資料を直すとき、コメントに答えるときに使う。版（`baseVersion`）の指定と `deployment_conflict` 時の出し直し、zip 1つでの複数ファイル公開、`create_upload_url` と `curl` での送信を扱う |
| `publicar-deploy` | API キーと Node helper で HTML・ZIP を publicar にデプロイして共有 URL を取得するときに使う。`renderer-manifest.json` がある directory バンドルの公開用 HTML 生成も扱う |
| `publicar-comment-loop` | 公開 URL のコメント thread を取得し、返信案・HTML 修正案の作成、承認後の返信投稿、ローカル HTML の編集、再デプロイを進めるときに使う。dialog mode と revise mode がある（詳細は `docs/ai-comment-loop.md`） |

## 必要なもの

- セルフホストの publicar サーバー（[u-ichi/publicar](https://github.com/u-ichi/publicar)）
- `publicar-mcp`: publicar サーバーの MCP コネクタ
- `publicar-deploy`: API キー（`pub_...`）と Node.js
- `upload_publicar.py`（CI 用アップロード CLI）: Python 3.12（標準ライブラリだけで動作し、plugin のインストールは不要）
- hook（`pre-skill-chain-guard.sh`）: bash と jq

## 入れ方

Claude Code では次の順に実行する。

```
/plugin marketplace add u-ichi/agent-plugins
/plugin install publicar@u-ichi
```

claude.ai では `https://claude.ai/customize/plugins` の Add > Add marketplace で `u-ichi/agent-plugins` を追加し、`publicar` を有効にする。

## 公開先の設定（Node helper）

デプロイ先 endpoint には、artifact が属する git repo の repo-local 設定 `publicar.endpoint` だけを使う。利用者ごとに endpoint URL が異なりうるため、repo の追跡ファイルには保存しない。global の current profile・環境変数・引数による別 endpoint への fallback や一時上書きは行わず、endpoint 未設定の repo では誤爆を防ぐため通信前に停止する。

```bash
HELPER=skills/publicar-deploy/scripts/publicar-deploy.mjs
# 未登録 origin は CLI 認証フロー（ブラウザ）で profile を ~/.publicar/profiles.json へ登録してから保存する
node "$HELPER" select --artifact <デプロイ対象> --origin https://publicar.example.com
node "$HELPER" resolve --artifact <デプロイ対象>
node "$HELPER" change  --artifact <デプロイ対象> --origin https://other.example.com
node "$HELPER" clear   --artifact <デプロイ対象>
node "$HELPER" create-and-deploy --artifact <HTMLまたはZIP> [--title "タイトル"] [--profile NAME]
```

- repo-local 設定に保存されるのは endpoint の canonical origin だけで、project ID・alias・API key は保存されない。
- API key は `~/.publicar/profiles.json`（または CI secret）が管理元で、helper は保存 endpoint と同一 origin の credential だけを使う。

CI で Node helper を使うときは、実行前に `git config --local publicar.endpoint <origin>` を明示設定し、`PUBLICAR_URL`（保存 endpoint と同一 origin）と `PUBLICAR_API_KEY` を secret で注入する。未設定なら helper は通信前に失敗し、`PUBLICAR_URL` が保存 endpoint と異なる場合は `env-endpoint-mismatch` で停止する。

## GitHub Actions から更新する

GitHub Actions から既存プロジェクトの文書を自動更新するときは、CI 用 Python CLI（`skills/publicar-deploy/scripts/upload_publicar.py`）を使う。プロジェクト限定のアップロードキーと明示された接続先を使い、Python 3.12 の標準ライブラリだけで動作するため plugin のインストールは不要。

利用側リポジトリへ送信コードをコピーせず、`u-ichi/agent-plugins` の確認済みコミットを固定して取得する。入力、GitHub Actions の設定、結合試験の手順は `skills/publicar-deploy/references/ci-upload.md` を参照する。

## 自動発火の抑止（hook）

`hooks/hooks.json` で登録された `hooks/pre-skill-chain-guard.sh` が `Skill` ツールの呼び出し前に動く。利用者の発言に publicar・公開・デプロイなどの指示が無いまま、別の skill の直後に `publicar-deploy` または `publicar-comment-loop` を続けて呼ぼうとしたときに停止する。jq が無いときや記録が読めないときは止めずに通す。

## 開発

`plugins/publicar` で次を実行する。

```bash
npm install
npm test
python3 -B -m unittest discover -s test/ci -p 'test_*.py' -v
```

実 API への送信は送信先と内容を承認された結合試験で行う。

## ファイル構成

```
plugins/publicar/
├── .claude-plugin/plugin.json   # Claude Code の manifest
├── plugin.json                  # Agent Plugins の manifest
├── skills/
│   ├── publicar-mcp/            # MCP コネクタ経由の公開・更新・コメント応答 skill
│   ├── publicar-deploy/         # Node helper・CI 用 Python CLI・CI 手順を含むデプロイ skill
│   └── publicar-comment-loop/   # コメント取得・返信・HTML 修正ループ skill
├── hooks/
│   ├── hooks.json
│   └── pre-skill-chain-guard.sh # 意図の無い連鎖呼び出しを抑止する PreToolUse hook
├── docs/
│   └── ai-comment-loop.md
├── test/                        # vitest と Python unittest
├── package.json
├── package-lock.json
├── tsconfig.json
├── vitest.config.ts
└── .gitignore
```

## ライセンス

MIT（リポジトリルートの `LICENSE` に従う）。
